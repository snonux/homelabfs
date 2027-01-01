package segment

import (
	"bytes"
	"context"
	"hash"
	"hash/maphash"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// OriginLooks makes looks of LookAtOriginSource that go on where the one before ran out of time. It keeps no frame,
// and of a stream no more than an open one has. What a look verified counts as long as the directory has the same
// files, each with its size and its identity, and is not older than Age: a file that changes in its place, by a fault of the
// disk, is found only by another read. One look at a time, and the caller drops all of it when somebody may have
// written to the streams.
type OriginLooks struct {
	Age time.Duration
	Now func() time.Time // nil is time.Now
	// Hold is how many bytes of the frames that a look verifies stay in memory, for the one who reads them right behind it
	// (OriginSource.EachBack and its like). Each is given once, and the next read of it is one of the disk. Zero holds none.
	Hold    int64
	left    int64 // of it
	holds   []*heldFrames
	streams map[record.OriginStream]*originLook
}

// heldFrames are those of one stream that one look verified. The source of the look can outlive it, so they have a lock.
type heldFrames struct {
	mu     sync.Mutex
	left   *int64 // OriginLooks.left, nil once nothing more is held
	frames map[uint64][]byte
}

func (h *heldFrames) put(n uint64, data []byte) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.left != nil && *h.left >= int64(len(data)) {
		*h.left -= int64(len(data))
		h.frames[n] = data
	}
}

// take gives frame n and holds it no more. Nil: it is not held.
func (h *heldFrames) take(n uint64) []byte {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	data := h.frames[n]
	delete(h.frames, n)
	return data
}

// hold is for the frames of one stream that are verified now.
func (l *OriginLooks) hold() *heldFrames {
	if l.Hold <= 0 {
		return nil
	}
	if len(l.holds) == 0 {
		l.left = l.Hold
	}
	h := &heldFrames{left: &l.left, frames: map[uint64][]byte{}}
	l.holds = append(l.holds, h)
	return h
}

// LetGo drops what is held. Whoever sets Hold calls it once a look has read what it wants: what is read behind it comes from the disk.
func (l *OriginLooks) LetGo() {
	for _, h := range l.holds {
		h.mu.Lock()
		h.frames, h.left = nil, nil
		h.mu.Unlock()
	}
	l.holds = nil
}

type originLook struct {
	began    time.Time
	layout   originLayout
	progress originProgress
	source   *OriginSource // nil until all of it is verified
	end      *OwnCutEnd
}

// Look is LookAtOriginSource. The source of a stream that was verified before is the same one again.
func (l *OriginLooks) Look(ctx context.Context, backend Backend, stream record.OriginStream, limits OriginLimits) (*OriginSource, *OwnCutEnd, error) {
	l.expire()
	backend = ReadOnly(backend)
	probe, err := newOriginSource(backend, stream, limits)
	if err != nil {
		return nil, nil, err
	}
	layout, err := probe.discover(ctx)
	if err != nil {
		if ctx.Err() == nil {
			delete(l.streams, stream)
		}
		return nil, nil, err
	}
	k := l.streams[stream]
	if k == nil || !k.layout.equal(layout) {
		if l.streams == nil {
			l.streams = map[record.OriginStream]*originLook{}
		}
		k = &originLook{began: l.now(), layout: layout}
		l.streams[stream] = k
	}
	if k.source != nil {
		return k.source, k.end, nil
	}
	k.progress.held = l.hold()
	s, end, err := lookFrom(ctx, backend, stream, limits, &k.progress)
	if err != nil {
		return nil, nil, err // what was verified before the damage stays, and the damage is read again
	}
	k.source, k.end, k.progress = s, end, originProgress{}
	return s, end, nil
}

// StillSealed is whether every stream is verified, and its seals and its cut end are on the disk with the same bytes as then. With that and
// the same bytes in every frame from its first one on (OriginSource.Raw) another look would say what this one said. It reads only the frames below an
// anchor, and those that the anchors name, as a look does.
func (l *OriginLooks) StillSealed(ctx context.Context) bool {
	for _, k := range l.streams {
		if k.source == nil {
			return false
		}
		if !k.source.planStands(ctx) {
			return false
		}
		if k.end == nil {
			continue
		}
		w, ok := k.source.backend.(withoutFile)
		if !ok {
			return false
		}
		raw, err := (&OriginSource{backend: w.Backend, stream: k.source.stream}).readFile(ctx, k.end.Name, 0, record.MaxFrame)
		if err != nil || !bytes.Equal(raw, k.end.Bytes) {
			return false
		}
	}
	return true
}

// planStands is whether the seals and anchors make the plan that s was verified by, with the same frames below its first one.
func (s *OriginSource) planStands(ctx context.Context) bool {
	again := &OriginSource{backend: s.backend, stream: s.stream, limit: s.limit, instances: s.instances, maxAnchors: s.maxAnchors, roll: s.roll}
	layout, err := again.discover(ctx)
	if err != nil {
		return false
	}
	p, err := again.plan(ctx, layout, false)
	if err != nil || p.base != s.base || p.first != s.first || !slices.Equal(p.top, s.sealed) || !slices.Equal(p.lower, s.lower) || !slices.Equal(p.anchors, s.anchors) {
		return false
	}
	return again.verifyLower(ctx, p) == nil && again.verifyBases(ctx, p, layout.highFrame) == nil
}

// Verified are the sources of the streams that are verified to their end.
func (l *OriginLooks) Verified() map[record.OriginStream]*OriginSource {
	out := map[record.OriginStream]*OriginSource{}
	for stream, k := range l.streams {
		if k.source != nil {
			out[stream] = k.source
		}
	}
	return out
}

// Raw reads the file of frame n, and does not look at what it says: for a caller that knows which bytes it has to have.
func (s *OriginSource) Raw(ctx context.Context, n uint64) ([]byte, error) {
	return s.readFile(ctx, originName(n), 200, record.MaxFrame)
}

func (l *OriginLooks) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *OriginLooks) expire() {
	now := l.now()
	for stream, k := range l.streams {
		if now.Sub(k.began) >= l.Age {
			delete(l.streams, stream)
		}
	}
}

// Left is how many frames a stream that is not verified yet has left to read: those that are not verified, and all of them
// once more for whoever wants what they say.
func (l *OriginLooks) Left(stream record.OriginStream) uint64 {
	k := l.streams[stream]
	if k == nil || k.source != nil {
		return 0
	}
	return 2*k.layout.frames - min(k.progress.frames(), k.layout.frames)
}

func (l originLayout) equal(o originLayout) bool {
	return l.frames == o.frames && l.highFrame == o.highFrame && l.marks == o.marks && slices.Equal(l.seals, o.seals) && slices.Equal(l.anchors, o.anchors)
}

var markSeed = maphash.MakeSeed()

// markOf is for a sum over a directory, whose order says nothing. It tells a file from another one in its place.
func markOf(e vfs.Entry) uint64 {
	type mark struct {
		name string
		size int64
		file vfs.Identity
	}
	return maphash.Comparable(markSeed, mark{e.Name, e.Info.Size, e.Info.Identity})
}

// originProgress is how far the frames of a stream are verified. The zero value has none.
type originProgress struct {
	lower       []originSeal // whole instances below the anchor
	base, first uint64
	next        uint64 // zero: no frame of the suffix
	openFirst   uint64
	openBytes   int64
	openHash    hash.Hash
	sealed      []originSeal
	held        *heldFrames // of the look that goes on now
}

func (p *originProgress) frames() (n uint64) {
	for _, s := range p.lower {
		n += s.last - s.first + 1
	}
	return n + p.next - p.first
}

func (p *originProgress) hasLower(i int, seal originSeal) bool {
	return p != nil && i < len(p.lower) && p.lower[i] == seal
}

func (p *originProgress) addLower(seal originSeal) {
	if p != nil {
		p.lower = append(p.lower, seal)
	}
}

// settled is whether every instance that ends before next has met its seal.
func settled(next uint64, sealed, seals []originSeal) bool {
	return len(sealed) <= len(seals) && slices.Equal(sealed, seals[:len(sealed)]) && (len(sealed) == len(seals) || next <= seals[len(sealed)].last)
}

// resume puts s, which is at its first frame, behind the last one that is verified.
func (p *originProgress) resume(s *OriginSource, last uint64, seals []originSeal) {
	if p == nil || p.next == 0 || p.base != s.base || p.first != s.first || p.next > last+1 || !settled(p.next, p.sealed, seals) {
		return
	}
	h, ok := cloneHash(p.openHash)
	if !ok {
		return
	}
	s.next, s.openFirst, s.openBytes, s.openHash, s.sealed = p.next, p.openFirst, p.openBytes, h, slices.Clone(p.sealed)
}

// keep notes where s is, unless p is further.
func (p *originProgress) keep(s *OriginSource, seals []originSeal) {
	if p == nil || !settled(s.next, s.sealed, seals) || p.base == s.base && p.first == s.first && p.next >= s.next {
		return
	}
	if h, ok := cloneHash(s.openHash); ok {
		p.base, p.first, p.next, p.openFirst, p.openBytes, p.openHash, p.sealed = s.base, s.first, s.next, s.openFirst, s.openBytes, h, slices.Clone(s.sealed)
	}
}

// cloneHash is false for a hash that cannot be copied: then every look begins at the first frame.
func cloneHash(h hash.Hash) (hash.Hash, bool) {
	c, ok := h.(hash.Cloner)
	if !ok {
		return nil, false
	}
	out, err := c.Clone()
	return out, err == nil
}
