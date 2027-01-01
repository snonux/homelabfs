package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Anchor bases (OriginAnchor.Basis), docs/spec/Normal-format.md "Anchor file".
const (
	AnchorRelease uint8 = 1
	AnchorResync  uint8 = 2
)

// originAnchorSize is the exact byte size of one stream anchor file.
const originAnchorSize = 346

// maxOriginAnchors bounds the anchor files one stream may hold; a stream past
// it fails closed with ErrLimit. CompactAnchors keeps a trimmed stream below
// it. Decided 2026-12-12 under the owner's delegation; the owner may override.
const maxOriginAnchors = 4096

var originAnchorMagic = [8]byte{'H', 'F', 'S', 'N', 'A', 'N', 'C', 'H'}

// OriginAnchor is the storage-level manifest that lets a v3 stream or copy
// open from an anchored base after a prefix release (RELEASE) or a resync
// install (RESYNC): Index and First are the first retained instance and
// sequence, PreviousSeal the SHA-256 of the last released instance's seal
// file (zero for RESYNC), LastHash the SHA-256 of the frame at First-1, Ref
// the SourceRelease (RELEASE) or ReplicaPolicy (RESYNC) frame that justifies
// it and Checkpoint the closure checkpoint digest. It is not a normal record.
type OriginAnchor struct {
	Index, First           uint64
	PreviousSeal, LastHash [sha256.Size]byte
	Basis                  uint8
	Ref                    record.NormalRef
	Checkpoint             [sha256.Size]byte
}

// OriginAnchorName is the anchor file name for instance index.
func OriginAnchorName(index uint64) string { return fmt.Sprintf("a%020d.anchor", index) }

// EncodeOriginAnchor returns the exact 346 anchor bytes after validating a.
func EncodeOriginAnchor(a OriginAnchor) ([]byte, error) {
	ref, err := record.EncodeNormalRef(a.Ref)
	if err != nil {
		return nil, err
	}
	b := make([]byte, 0, originAnchorSize)
	b = append(b, originAnchorMagic[:]...)
	b = binary.BigEndian.AppendUint32(b, 1)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = binary.BigEndian.AppendUint64(b, a.Index)
	b = binary.BigEndian.AppendUint64(b, a.First)
	b = append(b, a.PreviousSeal[:]...)
	b = append(b, a.LastHash[:]...)
	b = append(b, a.Basis, 0, 0, 0, 0, 0, 0, 0)
	b = append(b, ref...)
	b = append(b, a.Checkpoint[:]...)
	sum := sha256.Sum256(b)
	b = append(b, sum[:]...)
	if _, err := DecodeOriginAnchor(b); err != nil {
		return nil, err
	}
	return b, nil
}

// DecodeOriginAnchor checks every fixed field, the trailing digest and the
// basis ref (kind 32 for RELEASE, 33 for RESYNC) of one anchor file.
func DecodeOriginAnchor(b []byte) (OriginAnchor, error) {
	var a OriginAnchor
	if len(b) != originAnchorSize || !bytes.Equal(b[:8], originAnchorMagic[:]) || binary.BigEndian.Uint32(b[8:]) != 1 || binary.BigEndian.Uint32(b[12:]) != 0 {
		return a, fmt.Errorf("origin anchor header: %w", ErrCorrupt)
	}
	if sum := sha256.Sum256(b[:originAnchorSize-sha256.Size]); !bytes.Equal(sum[:], b[originAnchorSize-sha256.Size:]) {
		return a, fmt.Errorf("origin anchor digest: %w", ErrCorrupt)
	}
	a.Index, a.First = binary.BigEndian.Uint64(b[16:]), binary.BigEndian.Uint64(b[24:])
	copy(a.PreviousSeal[:], b[32:64])
	copy(a.LastHash[:], b[64:96])
	a.Basis = b[96]
	copy(a.Checkpoint[:], b[282:314])
	ref, err := record.DecodeNormalRef(b[104:282])
	if err != nil {
		return OriginAnchor{}, fmt.Errorf("origin anchor basis ref: %v: %w", err, ErrCorrupt)
	}
	a.Ref = ref
	release := a.Basis == AnchorRelease && ref.Kind == record.NormalSourceReleaseKind && a.Index >= 1
	resync := a.Basis == AnchorResync && ref.Kind == record.NormalReplicaPolicyKind && a.PreviousSeal == [sha256.Size]byte{}
	if a.First < 2 || !bytes.Equal(b[97:104], make([]byte, 7)) || !release && !resync {
		return OriginAnchor{}, fmt.Errorf("origin anchor fields: %w", ErrCorrupt)
	}
	return a, nil
}

// VerifyOriginAnchorBasis checks that basis (exact frame bytes named by a.Ref)
// justifies anchor a of stream. RELEASE: a SourceRelease of stream through
// First-1, naming instance Index-1, its seal hash, the hash of the frame at
// First-1 and the anchor's checkpoint. RESYNC: a BASELINE_REQUIRED
// ReplicaPolicy naming the anchor's checkpoint and First as stream's suffix
// start. The opener checks a same-stream RELEASE basis itself; a foreign basis
// (copy release, resync) is the caller's to check with this function.
func VerifyOriginAnchorBasis(a OriginAnchor, stream record.OriginStream, basis []byte) error {
	ref, err := record.NormalReference(basis)
	if err != nil {
		return err
	}
	r, err := record.DecodeNormal(basis)
	if err != nil {
		return err
	}
	valid := ref == a.Ref
	switch p := r.Payload.(type) {
	case record.SourceRelease:
		valid = valid && a.Basis == AnchorRelease && p.Stream == stream && p.Through == a.First-1 && p.Index == a.Index-1
		valid = valid && p.Seal == a.PreviousSeal && p.Last.SHA256 == a.LastHash && p.Checkpoint == a.Checkpoint
	case record.ReplicaPolicy:
		valid = valid && a.Basis == AnchorResync && p.Policy == record.PolicyBaselineRequired && p.Checkpoint != nil && *p.Checkpoint == a.Checkpoint
		valid = valid && slices.Contains(p.Suffix, record.StreamStart{Stream: stream, Start: a.First})
	default:
		valid = false
	}
	if !valid {
		return fmt.Errorf("origin anchor basis mismatch: %w", ErrCorrupt)
	}
	return nil
}

// originLayout is what discover found: the frame file count and highest
// frame, every seal index and every anchor index, each sorted.
type originLayout struct {
	frames, highFrame uint64
	seals, anchors    []uint64
	marks             uint64 // of every name with its size and its file (markOf)
}

// originPlan is a verified file layout: the top segment starts at instance
// base and sequence first with seals top, lower holds every sealed instance
// below the authoritative anchor and anchors the decoded anchor files.
type originPlan struct {
	base, first uint64
	top, lower  []originSeal
	remnants    []originRemnant
	sealBytes   map[uint64][]byte
	anchors     []OriginAnchor
	sync        bool
}

// originRemnant is the lowest instance of a lower run caught part way through
// the decided per-instance unlink order: its seal is still present and some or
// all of its frames are already gone. Its digest can no longer be checked;
// its present frames are identity-checked and it is not a retained instance.
type originRemnant struct {
	seal    originSeal
	present []uint64
}

// plan applies the anchored-suffix rule (docs/spec/Checkpoints.md E2) to a
// discovered layout. Without anchors it is the original rule: seals 0..K-1
// and frames 1..N exactly. Frame bytes are verified by the caller; plan
// checks seal files, anchors and that the file count matches exactly. With
// sync it resyncs each seal and anchor file; without, it is read-only.
func (s *OriginSource) plan(ctx context.Context, l originLayout, sync bool) (originPlan, error) {
	p := originPlan{base: 0, first: 1, sealBytes: map[uint64][]byte{}, sync: sync}
	if err := s.readAnchors(ctx, l.anchors, &p); err != nil {
		return p, err
	}
	seals, err := s.readSealSet(ctx, l.seals, &p)
	if err != nil {
		return p, err
	}
	expected, err := s.planLower(ctx, seals, &p)
	if err != nil {
		return p, err
	}
	if n := len(p.anchors); n > 0 {
		p.base, p.first = p.anchors[n-1].Index, p.anchors[n-1].First
	}
	if p.top, err = topRun(seals, p.base, p.first, l.highFrame); err != nil {
		return p, err
	}
	if l.highFrame >= p.first {
		expected += l.highFrame - p.first + 1
	}
	if expected != l.frames {
		return p, fmt.Errorf("origin source gap/foreign filename: %w", ErrCorrupt)
	}
	return p, nil
}

// planLower applies rules 2-4 to every lower segment below the authoritative
// anchor, splits off a remnant at the start of the first non-empty run, and
// returns how many frame files the lower runs account for.
func (s *OriginSource) planLower(ctx context.Context, seals map[uint64]originSeal, p *originPlan) (uint64, error) {
	expected := uint64(0)
	for j := range p.anchors {
		lo, start := uint64(0), uint64(1)
		if j > 0 {
			lo, start = p.anchors[j-1].Index, p.anchors[j-1].First
		}
		run, err := lowerRun(seals, lo, p.anchors[j].Index, start)
		if err != nil {
			return 0, err
		}
		if err := p.boundary(run, p.anchors[j]); err != nil {
			return 0, err
		}
		// A superseding resync install before any frame was ingested above
		// the earlier anchor leaves one empty index directly below the new
		// RESYNC anchor (Checkpoints.md E5, RC21); that segment never held an
		// instance, so the ascending reclaim rule does not apply to it.
		emptyResync := len(run) == 0 && j > 0 && p.anchors[j].Basis == AnchorResync && p.anchors[j].Index == lo+1
		if err := laterRunComplete(run, lo, start, !emptyResync && (len(p.lower) > 0 || len(p.remnants) > 0)); err != nil {
			return 0, err
		}
		// Instances are reclaimed ascending across all anchors, so only the
		// first non-empty run (no lower instance below it) may start with a
		// remnant, and there is at most one. A missing frame in any later run
		// leaves the exact file count short and fails closed.
		if len(run) > 0 && len(p.lower) == 0 && len(p.remnants) == 0 {
			remnant, err := s.remnant(ctx, run[0])
			if err != nil {
				return 0, err
			}
			if remnant != nil {
				p.remnants = append(p.remnants, *remnant)
				expected += uint64(len(remnant.present))
				run = run[1:]
			}
		}
		for _, seal := range run {
			expected += seal.last - seal.first + 1
		}
		p.lower = append(p.lower, run...)
	}
	return expected, nil
}

// readAnchors decodes every anchor file; index and first sequence must
// strictly increase.
func (s *OriginSource) readAnchors(ctx context.Context, indexes []uint64, p *originPlan) error {
	for _, index := range indexes {
		data, err := s.readFile(ctx, OriginAnchorName(index), originAnchorSize, originAnchorSize)
		if err != nil {
			return err
		}
		a, err := DecodeOriginAnchor(data)
		if err != nil {
			return err
		}
		if n := len(p.anchors); a.Index != index || n > 0 && a.First <= p.anchors[n-1].First {
			return fmt.Errorf("origin anchor order: %w", ErrCorrupt)
		}
		if p.sync {
			if err := syncExisting(ctx, s.backend, OriginDirectory(s.stream)+"/"+OriginAnchorName(index), nil); err != nil {
				return err
			}
		}
		p.anchors = append(p.anchors, a)
	}
	return nil
}

// readSealSet decodes every present seal and resyncs the seal file itself.
func (s *OriginSource) readSealSet(ctx context.Context, indexes []uint64, p *originPlan) (map[uint64]originSeal, error) {
	out := make(map[uint64]originSeal, len(indexes))
	for _, index := range indexes {
		name := originSealName(int(index))
		data, err := s.readFile(ctx, name, originSealSize, originSealSize)
		if err != nil {
			return nil, err
		}
		seal, err := decodeOriginSeal(data)
		if err != nil {
			return nil, err
		}
		if seal.index != index {
			return nil, fmt.Errorf("origin source seal contiguity: %w", ErrCorrupt)
		}
		// The seal was written after its frames were synced; resync only the
		// seal itself, which an uncertain earlier attempt may have left unsynced.
		if p.sync {
			if err := syncExisting(ctx, s.backend, OriginDirectory(s.stream)+"/"+name, nil); err != nil {
				return nil, err
			}
		}
		out[index], p.sealBytes[index] = seal, data
	}
	return out, nil
}

// laterRunComplete enforces the ascending reclaim order across anchors
// (Checkpoints.md, decided unlink order): once an earlier lower run still holds
// an instance, the trim cannot have reached this run, so it must be present
// and complete from its first instance lo and first sequence start. Missing
// instances at a run's start are allowed only while every earlier run is
// empty.
func laterRunComplete(run []originSeal, lo, start uint64, earlierPresent bool) error {
	if !earlierPresent {
		return nil
	}
	if len(run) == 0 || run[0].index != lo || run[0].first != start {
		return fmt.Errorf("origin source out-of-order reclaim below instance %d: %w", lo, ErrCorrupt)
	}
	return nil
}

// lowerRun returns the present seals of lower segment [lo, hi): one run that
// ends at hi-1 and may miss instances only at the segment start; its frames
// are contiguous and start at start when nothing is missing.
func lowerRun(seals map[uint64]originSeal, lo, hi, start uint64) ([]originSeal, error) {
	run := []originSeal{}
	for i := lo; i < hi; i++ {
		seal, ok := seals[i]
		if !ok {
			if len(run) > 0 {
				return nil, fmt.Errorf("origin source lower segment gap at instance %d: %w", i, ErrCorrupt)
			}
			continue
		}
		valid := len(run) == 0 && (i == lo && seal.first == start || i > lo && seal.first > start)
		valid = valid || len(run) > 0 && seal.first == run[len(run)-1].last+1
		if !valid {
			return nil, fmt.Errorf("origin source lower segment contiguity: %w", ErrCorrupt)
		}
		run = append(run, seal)
	}
	return run, nil
}

// remnant probes the frames of the lowest instance of a lower run. All present
// means an ordinary sealed instance (nil); otherwise it is a remnant of the
// decided unlink order (frames first, in any order before the directory sync,
// then the seal), and only its present frames remain.
func (s *OriginSource) remnant(ctx context.Context, seal originSeal) (*originRemnant, error) {
	r := &originRemnant{seal: seal}
	for n := seal.first; n <= seal.last; n++ {
		f, err := s.backend.Open(ctx, OriginDirectory(s.stream)+"/"+originName(n), os.O_RDONLY, 0)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := f.Close(); err != nil {
			return nil, err
		}
		r.present = append(r.present, n)
	}
	if uint64(len(r.present)) == seal.last-seal.first+1 {
		return nil, nil
	}
	return r, nil
}

// boundary checks a lower run against the anchor above it. RELEASE: the run's
// last seal hashes to PreviousSeal and ends at First-1 (the frame hash is
// checked when frames are read). RESYNC: the run ends below First.
func (p *originPlan) boundary(run []originSeal, a OriginAnchor) error {
	if len(run) == 0 {
		return nil
	}
	last := run[len(run)-1]
	if a.Basis == AnchorResync {
		if last.last >= a.First {
			return fmt.Errorf("origin source lower run overlaps resync suffix: %w", ErrCorrupt)
		}
		return nil
	}
	if sum := sha256.Sum256(p.sealBytes[last.index]); sum != a.PreviousSeal || last.last != a.First-1 {
		return fmt.Errorf("origin source release anchor boundary: %w", ErrCorrupt)
	}
	return nil
}

// topRun returns the top segment's seals: exactly base..K-1, contiguous from
// first, within the discovered frames.
func topRun(seals map[uint64]originSeal, base, first, highFrame uint64) ([]originSeal, error) {
	run := []originSeal{}
	next := first
	for i := base; ; i++ {
		seal, ok := seals[i]
		if !ok {
			break
		}
		if seal.first != next || seal.last > highFrame {
			return nil, fmt.Errorf("origin source seal contiguity: %w", ErrCorrupt)
		}
		run = append(run, seal)
		next = seal.last + 1
	}
	for i := range seals {
		if i >= base+uint64(len(run)) {
			return nil, fmt.Errorf("origin source seal beyond last frame: %w", ErrCorrupt)
		}
	}
	return run, nil
}

// verifyLower re-reads every frame of every lower sealed instance, checks its
// identity and seal digest, identity-checks every present remnant frame, and
// checks the frame at each RELEASE anchor's First-1 against LastHash when it
// is present. Lower frames are sealed and never resynced.
func (s *OriginSource) verifyLower(ctx context.Context, p originPlan) error {
	lastHash := map[uint64][sha256.Size]byte{}
	for _, a := range p.anchors {
		if a.Basis == AnchorRelease {
			lastHash[a.First-1] = a.LastHash
		}
	}
	for _, r := range p.remnants {
		for _, n := range r.present {
			data, err := s.readFrame(ctx, n)
			if err != nil {
				return err
			}
			if want, ok := lastHash[n]; ok && sha256.Sum256(data) != want {
				return fmt.Errorf("origin source release anchor last hash: %w", ErrCorrupt)
			}
		}
	}
	for i, seal := range p.lower {
		if s.progress.hasLower(i, seal) {
			continue
		}
		h := sha256.New()
		size := uint64(0)
		for n := seal.first; n <= seal.last; n++ {
			data, err := s.readFrame(ctx, n)
			if err != nil {
				return err
			}
			if want, ok := lastHash[n]; ok && sha256.Sum256(data) != want {
				return fmt.Errorf("origin source release anchor last hash: %w", ErrCorrupt)
			}
			h.Write(data)
			size += uint64(len(data))
		}
		if size != seal.bytes || !bytes.Equal(h.Sum(nil), seal.sha256[:]) {
			return fmt.Errorf("origin source sealed instance digest: %w", ErrCorrupt)
		}
		s.progress.addLower(seal)
	}
	return nil
}

// verifyBases checks every RELEASE anchor whose basis lies in this stream:
// a retained basis frame must match exactly; an absent one must lie below a
// later anchor's first sequence (released since). Foreign bases are left to
// the caller (VerifyOriginAnchorBasis).
func (s *OriginSource) verifyBases(ctx context.Context, p originPlan, highFrame uint64) error {
	for j, a := range p.anchors {
		if a.Basis != AnchorRelease || a.Ref.Stream != s.stream {
			continue
		}
		seq := a.Ref.Sequence
		retained := seq >= p.first && seq <= highFrame
		for _, seal := range p.lower {
			retained = retained || seq >= seal.first && seq <= seal.last
		}
		for _, r := range p.remnants {
			retained = retained || slices.Contains(r.present, seq)
		}
		if !retained {
			if j+1 < len(p.anchors) && seq < p.anchors[len(p.anchors)-1].First {
				continue
			}
			return fmt.Errorf("origin anchor basis outside retained frames: %w", ErrCorrupt)
		}
		data, err := s.readFrame(ctx, seq)
		if err != nil {
			return err
		}
		if err := VerifyOriginAnchorBasis(a, s.stream, data); err != nil {
			return err
		}
	}
	return nil
}

// readFrame reads one complete frame and checks its stream and sequence.
func (s *OriginSource) readFrame(ctx context.Context, n uint64) ([]byte, error) {
	data, err := s.readFile(ctx, originName(n), 200, record.MaxFrame)
	if err != nil {
		return nil, err
	}
	r, err := record.DecodeNormal(data)
	if err != nil {
		return nil, err
	}
	return data, s.isFrame(r, n)
}

// readNamed is readFrame for a caller that wants the name of the frame too, or what it says.
func (s *OriginSource) readNamed(ctx context.Context, n uint64) ([]byte, record.NamedFrame, error) {
	data := s.held.take(n)
	if data == nil {
		var err error
		if data, err = s.readFile(ctx, originName(n), 200, record.MaxFrame); err != nil {
			return nil, record.NamedFrame{}, err
		}
	}
	f, err := record.DecodeNamed(data)
	if err != nil {
		return nil, record.NamedFrame{}, err
	}
	return data, f, s.isFrame(f.NormalRecord, n)
}

func (s *OriginSource) isFrame(r record.NormalRecord, n uint64) error {
	if r.Stream != s.stream || r.Sequence != n {
		return fmt.Errorf("origin source identity: %w", ErrCorrupt)
	}
	return nil
}

// Anchors returns the verified anchors in index order; the last is
// authoritative. Callers check foreign bases with VerifyOriginAnchorBasis.
func (s *OriginSource) Anchors() []OriginAnchor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.anchors)
}

// LowerInstances returns the verified sealed instances below the
// authoritative anchor. They are retained bytes, never part of the suffix:
// Read, Cursor and Append refuse them.
func (s *OriginSource) LowerInstances() []OriginInstance {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]OriginInstance, 0, len(s.lower))
	for _, seal := range s.lower {
		out = append(out, OriginInstance{Index: int(seal.index), First: seal.first, Last: seal.last, Bytes: int64(seal.bytes), Sealed: true})
	}
	return out
}
