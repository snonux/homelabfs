package normalnode

// Where a pass begins to read a stream (task 8r3; docs/spec/Checkpoints-W3-producer.md, "What
// a pass reads"). It read every stream from its first frame, so on a long journal it took
// longer than the view had room for, and A refused writes meanwhile.
//
// A frame that a disk has never changes. So the producer remembers, of each stream that it
// read whole once in its lifetime, a few places to go on from. A pass begins at the newest one
// that lies before every frame that it can need. What it needs, it still reads in this very
// pass: the frames behind the claims that leave the view, and those that A's memory forgets.
//
// Of the older frames each pass reads a bounded part again, one part after the other, so that
// a disk that damages one is still found out. That fails the pass, and those after it, as it
// always did; only the time until then grows with the history.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"hash"
	"io"
	"slices"
	"time"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

const (
	// marksKept places, markFrames apart, reach back about 4,000 frames. The slots that can
	// still be needed, those of a full view and of one checkpoint, have a few hundred.
	marksKept  = 32
	markFrames = 128
	// again* is how much of the older frames of a stream one pass reads at least. It is twice
	// what the pass before took, if that is more: so the reading gets through under any load.
	againFrames = 512
	againBytes  = 4 << 20
)

// streamsSeen is what the passes of one lifetime read. The authority lease guards it. The zero
// value is ready.
type streamsSeen struct {
	streams map[record.OriginStream]*streamSeen
	// every and again are markFrames and againFrames, unless a test sets others.
	every, again uint64
}

type streamSeen struct {
	first, anchor uint64 // firstOf then, and the first frame that was read
	marks         []streamMark
	reports       map[record.NormalRef]bool // the reports of returns among the frames
	missed        map[record.NormalRef]bool // frames of A's memory that the disk does not have
	// The reading of the older frames is behind at, or at the start if that is zero, and began
	// then. sums are of what it read. whole is when the last one began that ended well, and
	// differs says that the last one found other frames than there were.
	at           record.NormalRef
	sums         hash.Hash
	began, whole time.Time
	differs      bool
	// took and tookBytes are what the last pass read behind its mark.
	took      uint64
	tookBytes int
}

// streamMark is a place behind the frame last, and all that the frames up to there say.
type streamMark struct {
	last  record.NormalRef
	bytes int
	phase *record.NormalRef
	sums  hash.Hash // over the SHA-256 of each frame, as recovery.PrefixDigest
}

// streamWalk is one reading of a stream.
type streamWalk struct {
	r      *streamReader
	s      CheckpointStream
	out    *ckpt.Stream
	seen   *streamSeen
	every  uint64
	from   uint64 // the frame before the first one of this reading, 0 if it is a whole one
	cursor *segment.OriginCursor
	bytes  int // of all frames up to here, also of those up to from
	before int // of those alone
	sums   hash.Hash
	marks  []streamMark
}

// walk begins to read s into out: behind a mark if there is one before all that r needs, else
// at the first frame.
func (r *streamReader) walk(ctx context.Context, s CheckpointStream, out *ckpt.Stream) (*streamWalk, error) {
	w := &streamWalk{r: r, s: s, out: out, sums: sha256.New(), every: markFrames}
	if r.seen != nil && r.seen.every > 0 {
		w.every = r.seen.every
	}
	if ok, err := w.behindMark(ctx); ok || err != nil {
		return w, err
	}
	w.seen = &streamSeen{first: firstOf(s), reports: map[record.NormalRef]bool{}, whole: time.Now()}
	var err error
	w.cursor, err = s.Source.Cursor(ctx, nil)
	return w, err
}

// behindMark goes on from the newest mark before all that is needed. A stream that begins
// elsewhere than it did, or whose frame at the mark cannot be read, is read whole.
func (w *streamWalk) behindMark(ctx context.Context) (bool, error) {
	if w.r.seen == nil {
		return false, nil
	}
	seen, ok := w.r.seen.streams[w.s.Stream]
	if !ok || seen.first != firstOf(w.s) {
		return false, nil
	}
	needed := w.r.firstNeeded(w.s.Stream, seen)
	i := len(seen.marks) - 1
	for i >= 0 && seen.marks[i].last.Sequence >= needed {
		i--
	}
	if i < 0 {
		return false, nil
	}
	m := seen.marks[i]
	cursor, err := w.s.Source.Cursor(ctx, &m.last)
	if err != nil {
		return false, ctx.Err()
	}
	if err := seen.readAgain(ctx, w.s.Source, m, w.r.seen.again); err != nil {
		return false, err
	}
	sums, err := m.sums.(hash.Cloner).Clone()
	if err != nil {
		return false, err
	}
	w.seen, w.cursor, w.from, w.bytes, w.sums, w.marks = seen, cursor, m.last.Sequence, m.bytes, sums, slices.Clone(seen.marks[:i+1])
	w.before = m.bytes
	w.out.Anchor, w.out.Read = seen.anchor, ckpt.Before(seen.anchor, m.last, m.phase)
	w.r.floor.behind(m.last, w)
	return true, nil
}

// firstNeeded is the first frame of stream that this pass must read: the manifest's own, which
// lie after what the checkpoint before covers but for a grant that it lists as unresolved, and
// those that leave the view or A's memory. Without such a checkpoint it is the first of all.
func (r *streamReader) firstNeeded(stream record.OriginStream, seen *streamSeen) uint64 {
	covered, ok := r.covered[stream]
	if !ok {
		return 0
	}
	first := covered + 1
	need := func(ref record.NormalRef) {
		if ref.Stream == stream {
			first = min(first, ref.Sequence)
		}
	}
	for _, ref := range r.open {
		need(ref)
	}
	for ref := range r.wanted {
		need(ref)
	}
	for ref := range r.old {
		if !seen.missed[ref] {
			need(ref)
		}
	}
	return first
}

// each hands the frames to do, until it says false or they end. do calls took for each one
// that belongs to the stream as this pass sees it.
func (w *streamWalk) each(ctx context.Context, do func(raw []byte, ref record.NormalRef) (more bool, err error)) error {
	return eachFrameFrom(ctx, w.cursor, do)
}

// took notes the next frame.
func (w *streamWalk) took(raw []byte, ref record.NormalRef, keep bool) error {
	if err := w.out.Take(ref, raw, keep); err != nil {
		return err
	}
	w.bytes += len(raw)
	_, _ = w.sums.Write(ref.SHA256[:])
	if ref.Kind == record.NormalLifetimeReportKind {
		w.seen.reports[ref] = true
	}
	w.r.took(ref)
	w.r.floor.took(ref, w)
	last := w.out.Anchor - 1
	if n := len(w.marks); n > 0 {
		last = w.marks[n-1].last.Sequence
	}
	if ref.Sequence-last < w.every {
		return nil
	}
	sums, err := w.sums.(hash.Cloner).Clone()
	if err != nil {
		return err
	}
	w.marks = append(w.marks, streamMark{last: ref, bytes: w.bytes, phase: w.out.Read.Phase(), sums: sums})
	if len(w.marks) > marksKept {
		oldest := 0
		if w.marks[0].last.Sequence == w.from {
			oldest = 1 // what this pass needed first, the next one can need
		}
		w.marks = slices.Delete(w.marks, oldest, oldest+1)
	}
	return nil
}

// end keeps what this reading found for later passes, once it was a good one.
func (w *streamWalk) end() {
	all := w.r.seen
	if all == nil {
		return
	}
	if w.from == 0 {
		w.seen.anchor = w.out.Anchor
	} else {
		w.seen.took, w.seen.tookBytes = w.out.Through()-w.from, w.bytes-w.before
	}
	w.seen.marks = slices.Clone(w.marks)
	if w.r.old != nil {
		missed := map[record.NormalRef]bool{}
		for ref, read := range w.r.old {
			if !read && ref.Stream == w.s.Stream && (w.seen.missed[ref] || ref.Sequence > w.from && ref.Sequence <= w.out.Through()) {
				missed[ref] = true
			}
		}
		w.seen.missed = missed
	}
	if all.streams == nil {
		all.streams = map[record.OriginStream]*streamSeen{}
	}
	all.streams[w.s.Stream] = w.seen
}

// readAgain reads the next part of the frames up to m, which earlier passes read: at least so
// many frames, or 0 for the usual number. Once it is through they must be the same as then. If
// not, each pass reads all of them, and fails until they are.
func (s *streamSeen) readAgain(ctx context.Context, src CheckpointSource, m streamMark, frames uint64) error {
	if frames == 0 {
		frames = againFrames
	}
	frames, most, until := max(frames, 2*s.took), max(againBytes, 2*s.tookBytes), m.last.Sequence
	if s.differs {
		s.at = record.NormalRef{}
	}
	var after *record.NormalRef
	if s.at.Sequence == 0 {
		s.began, s.sums = time.Now(), sha256.New()
	} else {
		at := s.at
		after = &at
	}
	if s.at.Sequence < until {
		cursor, err := src.Cursor(ctx, after)
		if err != nil {
			return err
		}
		size := 0
		for n := uint64(0); (s.differs || n < frames && size < most) && s.at.Sequence < until; n++ {
			raw, ref, err := cursor.Next(ctx)
			if err == io.EOF {
				err = fmt.Errorf("it ends at %d, and had frame %d", s.at.Sequence, until)
			}
			if err != nil {
				return err
			}
			size += len(raw)
			s.at = ref
			_, _ = s.sums.Write(ref.SHA256[:])
		}
	}
	if s.at.Sequence < until {
		return nil
	}
	// The mark can lie before the end of the last part: then nothing is there to compare with.
	same := s.at.Sequence > until || bytes.Equal(s.sums.Sum(nil), m.sums.Sum(nil))
	s.at, s.differs = record.NormalRef{}, !same
	if !same {
		return fmt.Errorf("its frames up to %d are others than those read before", until)
	}
	s.whole = s.began
	return nil
}

// whole is a time since when every frame of the streams of all was read, or zero.
func (s *streamsSeen) whole(all []CheckpointStream, now time.Time) time.Time {
	for _, x := range all {
		if seen := s.streams[x.Stream]; seen == nil {
			return time.Time{}
		} else if seen.whole.Before(now) {
			now = seen.whole
		}
	}
	return now
}

// only forgets the streams that all does not have.
func (s *streamsSeen) only(all []CheckpointStream) {
	for stream := range s.streams {
		if !slices.ContainsFunc(all, func(x CheckpointStream) bool { return x.Stream == stream }) {
			delete(s.streams, stream)
		}
	}
}
