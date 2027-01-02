package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/workstats"
)

// OriginSource is a bounded immutable v3 source-fragment store. Each complete
// frame has a separate exclusive file. Frames are grouped into instances; a
// full instance is sealed by a storage-level manifest before the next frame
// rolls into a new instance. It preserves uncertain failed files; restart
// verifies every byte of every instance behind closed external gates. The
// caller must exclude concurrent other instances for this directory's complete
// lifetime. It provides local sync only, never selection, serving, retention,
// deletion or GC rights. Once a prefix was released or a copy resynced, the
// stream opens from its authoritative anchor (RC05): the suffix starts at
// instance base and sequence first, and sealed lower runs stay outside it.
type OriginSource struct {
	mu         sync.Mutex
	backend    Backend
	stream     record.OriginStream
	next       uint64
	first      uint64
	base       uint64
	limit      Limits
	instances  int
	maxAnchors int
	roll       int64 // OriginLimits.Roll
	anchors    []OriginAnchor
	ghosts     int // anchors unlinked but not durably; see CompactAnchors
	lower      []originSeal
	partial    bool // see Remnant
	reserve    bool // see ReserveRelease
	slots      map[record.NormalRef]openSlot
	sets       map[record.UUID]openSet
	run        *runRoom                              // see KeepRun
	expected   int                                   // see ExpectGrants
	foreign    map[record.OriginStream]foreignStream // see checkpointRoom
	copies     map[record.OriginStream]bool          // see ExpectCopies
	spareUsed  map[record.UUID]int                   // per peer, since the last trim
	peers      map[record.UUID]bool                  // nil: unknown; see ExpectPeers
	sealed     []originSeal
	openFirst  uint64
	openBytes  int64
	openHash   hash.Hash
	worked     bool            // see EndWork
	progress   *originProgress // of a look that goes on later (OriginLooks), else nil
	held       *heldFrames     // see OriginLooks.Hold; nil holds none
	released   uint64          // see Releases; zero for none
	err        error
}

// OriginDirectory keeps all v3 bytes outside immutable v1/E2 segment paths.
func OriginDirectory(s record.OriginStream) string {
	return fmt.Sprintf("origin-v3/%s/%s/%s/%s/e%020d/%s/%s", s.Cluster, s.Volume, s.Generation, s.Configuration, s.Epoch, s.Origin, s.Journal)
}

// OpenOriginSource verifies an existing single-instance source directory in
// full. Callers create and sync private parents explicitly; opening never
// formats or repairs history. Zero limits select 4096 frames / 64 MiB, also the
// hard maximum for one instance. It never rolls over. A directory that a
// rolling source has already rolled holds at least one seal and fails to open
// here with ErrLimit (still fail-closed); open it with OpenRollingOriginSource.
func OpenOriginSource(ctx context.Context, backend Backend, stream record.OriginStream, limit Limits) (*OriginSource, error) {
	return OpenRollingOriginSource(ctx, backend, stream, OriginLimits{Instance: limit, Instances: 1})
}

// OpenRollingOriginSource verifies every sealed instance and the open instance
// of a source directory in full, then permits sealed rollover up to the
// instance bound. It never formats, repairs, deletes or truncates history.
// With anchor files it applies the anchored-suffix rule: lower runs are
// verified against their seals and anchors, the suffix starts at the
// authoritative anchor, and any unanchored gap still fails closed.
func OpenRollingOriginSource(ctx context.Context, backend Backend, stream record.OriginStream, limit OriginLimits) (*OriginSource, error) {
	s, err := openVerified(ctx, backend, stream, limit, true)
	if err != nil {
		return nil, err
	}
	if err := syncOriginDirectories(ctx, backend, stream); err != nil {
		return nil, err
	}
	return s, nil
}

// openVerified verifies every byte of the directory. Without sync it only reads.
func openVerified(ctx context.Context, backend Backend, stream record.OriginStream, limit OriginLimits, sync bool) (*OriginSource, error) {
	return openVerifiedFrom(ctx, backend, stream, limit, sync, nil)
}

// openVerifiedFrom goes on behind the frames of progress, and notes there how far it came.
func openVerifiedFrom(ctx context.Context, backend Backend, stream record.OriginStream, limit OriginLimits, sync bool, progress *originProgress) (*OriginSource, error) {
	s, err := newOriginSource(backend, stream, limit)
	if err != nil {
		return nil, err
	}
	if s.progress = progress; progress != nil {
		s.held = progress.held
	}
	layout, err := s.discover(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.plan(ctx, layout, sync)
	if err != nil {
		return nil, err
	}
	if err := s.adopt(ctx, p, layout.highFrame, sync); err != nil {
		return nil, err
	}
	return s, nil
}

func newOriginSource(backend Backend, stream record.OriginStream, limit OriginLimits) (*OriginSource, error) {
	limit, err := limit.normalize()
	if err != nil {
		return nil, err
	}
	s := &OriginSource{backend: backend, stream: stream, next: 1, first: 1, limit: limit.Instance, instances: limit.Instances, maxAnchors: limit.Anchors, roll: limit.Roll}
	if _, err := record.EncodeNormal(s.probe()); err != nil {
		return nil, err
	}
	return s, nil
}

// probe is a first frame of the stream. It encodes only if the stream is a valid one.
func (s *OriginSource) probe() record.NormalRecord {
	return record.NormalRecord{Stream: s.stream, Sequence: 1, Operation: s.stream.Journal, Creator: record.Launch{Node: s.stream.Origin, Incarnation: s.stream.Journal}, Payload: record.OriginOpen{Segment: s.stream.Journal, MaximumBytes: 1024}}
}

// adopt verifies a planned layout's frames through last (lower runs, the
// suffix and same-stream anchor bases) and installs it as this source's state.
func (s *OriginSource) adopt(ctx context.Context, p originPlan, last uint64, resync bool) error {
	if err := s.verifyLower(ctx, p); err != nil {
		return err
	}
	s.base, s.first, s.anchors, s.lower = p.base, p.first, p.anchors, p.lower
	s.partial = len(p.remnants) > 0
	if err := s.verify(ctx, last, p.top, resync); err != nil {
		return err
	}
	return s.verifyBases(ctx, p, last)
}

func (l OriginLimits) normalize() (OriginLimits, error) {
	if l.Instance.Segments == 0 {
		l.Instance.Segments = 4096
	}
	if l.Instance.Bytes == 0 {
		l.Instance.Bytes = 64 << 20
	}
	if l.Instances == 0 {
		l.Instances = MaxOriginInstances
	}
	if l.Anchors == 0 {
		l.Anchors = maxOriginAnchors
	}
	if l.Instance.Segments < 1 || l.Instance.Segments > 4096 || l.Instance.Bytes < 1 || l.Instance.Bytes > 64<<20 || l.Instances < 1 || l.Instances > MaxOriginInstances || l.Anchors < 1 || l.Anchors > maxOriginAnchors || l.Roll < 0 {
		return l, ErrLimit
	}
	return l, nil
}

// verify reads suffix frames first..last in order, checks exact identity,
// instance bounds and every seal digest. With resync it also resyncs
// open-instance frames; without, it is strictly read-only (torn-tail
// inspection).
func (s *OriginSource) verify(ctx context.Context, last uint64, seals []originSeal, resync bool) error {
	s.resetOpen(s.first)
	s.next = s.first
	s.progress.resume(s, last, seals)
	defer s.progress.keep(s, seals)
	for n := s.next; n <= last; n++ {
		data, err := s.readFrame(ctx, n)
		if err != nil {
			return err
		}
		inSealed := len(s.sealed) < len(seals)
		// A prior uncertain attempt may have left complete but unsynced bytes.
		// Establish fresh local durability before exposing this verified prefix.
		if !inSealed && resync {
			if err := syncExisting(ctx, s.backend, OriginDirectory(s.stream)+"/"+originName(n), nil); err != nil {
				return err
			}
		}
		if n-s.openFirst >= uint64(s.limit.Segments) || int64(len(data)) > s.limit.Bytes-s.openBytes || n == math.MaxUint64 {
			return s.overInstance(n)
		}
		s.openBytes += int64(len(data))
		s.openHash.Write(data)
		s.held.put(n, data)
		s.next = n + 1
		if inSealed && n == seals[len(s.sealed)].last {
			if err := s.matchSeal(seals[len(s.sealed)]); err != nil {
				return err
			}
		}
	}
	if len(s.sealed) != len(seals) {
		return fmt.Errorf("origin source seal beyond last frame: %w", ErrCorrupt)
	}
	return nil
}

// overInstance is the error for a frame that does not fit into the open instance. A source
// of one instance is over its limit. A rolling one seals a full instance before the next
// frame, under the same limits, so there a synced seal is gone: damage, which once passed
// for a limit (REVIEW-cl5-9.md, W1).
func (s *OriginSource) overInstance(n uint64) error {
	if s.instances > 1 && n != math.MaxUint64 {
		return fmt.Errorf("origin source: an instance is full and has no seal before the next frame: %w", ErrCorrupt)
	}
	return ErrLimit
}

func (s *OriginSource) matchSeal(seal originSeal) error {
	if seal.first != s.openFirst || seal.bytes != uint64(s.openBytes) || !bytes.Equal(seal.sha256[:], s.openHash.Sum(nil)) {
		return fmt.Errorf("origin source sealed instance digest: %w", ErrCorrupt)
	}
	s.sealed = append(s.sealed, seal)
	s.resetOpen(s.next)
	return nil
}

func (s *OriginSource) resetOpen(first uint64) {
	s.openFirst, s.openBytes, s.openHash = first, 0, sha256.New()
}

// Append syncs exact creator bytes before returning local durable coverage.
// Identical duplicate positions are idempotent; conflicting bytes fail closed.
// A full open instance is sealed first and the frame rolls into a new instance.
// ErrNoRoom refuses a frame before anything is written. Cancellation or any
// uncertain I/O poisons this instance until full reopen.
// The caller must not mutate data while Append is executing.
func (s *OriginSource) Append(ctx context.Context, data []byte) (record.NormalRef, error) {
	return s.append(ctx, data, s.write, false)
}

// originWriter makes one new complete file of the stream directory durable.
type originWriter func(ctx context.Context, name string, data []byte) error

// poison records an uncertain write; one that did not create its name is not.
func (s *OriginSource) poison(err error) error {
	if !errors.Is(err, ErrNotPublished) {
		s.err = err
	}
	return err
}

func (s *OriginSource) append(ctx context.Context, data []byte, write originWriter, spooled bool) (record.NormalRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return record.NormalRef{}, s.err
	}
	ref, err := record.NormalReference(data)
	if err != nil {
		return record.NormalRef{}, err
	}
	if ref.Stream != s.stream || ref.Sequence > s.next || ref.Sequence < s.first {
		return record.NormalRef{}, fmt.Errorf("origin source identity/gap/below anchored base")
	}
	if ref.Sequence < s.next {
		old, err := s.readFile(ctx, originName(ref.Sequence), 200, record.MaxFrame)
		if err != nil {
			return record.NormalRef{}, err
		}
		if !bytes.Equal(old, data) {
			return record.NormalRef{}, fmt.Errorf("origin source duplicate conflict: %w", ErrCorrupt)
		}
		return ref, nil
	}
	if err := s.afterWork(ref); err != nil {
		return record.NormalRef{}, err
	}
	f, err := s.admit(data, spooled)
	if err != nil {
		return record.NormalRef{}, err
	}
	if err := s.rollIfFull(ctx, f, int64(len(data)), write); err != nil {
		return record.NormalRef{}, err
	}
	if err := write(ctx, originName(s.next), data); err != nil {
		return record.NormalRef{}, s.poison(err)
	}
	s.next++
	s.openBytes += int64(len(data))
	s.openHash.Write(data)
	s.wrote(f, ref)
	return ref, nil
}

// rollIfFull seals a nonempty open instance that cannot take size more bytes, or need not (OriginLimits.Roll).
func (s *OriginSource) rollIfFull(ctx context.Context, f slotFrame, size int64, write originWriter) error {
	if s.next == math.MaxUint64 {
		return ErrNoRoom
	}
	if s.fitsOpen(size) && !s.rollsEarly(f, size) {
		return nil
	}
	if !s.canRoll(size) {
		return ErrNoRoom
	}
	if err := s.sealOpen(ctx, write); err != nil {
		return s.poison(err)
	}
	return nil
}

// Read returns owned exact bytes after complete identity and hash verification.
// Like every read of a verified frame it holds no lock over the file: the frame
// never changes, so a slow or hung disk read holds back no append. A trim may
// unlink it meanwhile; the read then returns its exact bytes or fails.
func (s *OriginSource) Read(ctx context.Context, ref record.NormalRef) ([]byte, error) {
	return s.readRef(ctx, ref)
}

// bounds returns the verified suffix [first, next).
func (s *OriginSource) bounds() (first, next uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.first, s.next
}

// Next returns the sequence the next new frame must have. It is a position to
// append at only while the caller excludes every other append.
func (s *OriginSource) Next() uint64 {
	_, next := s.bounds()
	return next
}

// NextWithin is Next for a caller that waits for a running append no longer than ctx.
func (s *OriginSource) NextWithin(ctx context.Context) (uint64, error) {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return 0, err
	}
	defer s.mu.Unlock()
	return s.next, nil
}

// LastFrame returns the last frame of the verified suffix, read back from the disk, or nil
// if the suffix has none: nothing was ever written, or all of it was trimmed (Next tells).
// It waits for a running append no longer than ctx.
func (s *OriginSource) LastFrame(ctx context.Context) (*record.NormalRef, error) {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return nil, err
	}
	first, next := s.first, s.next
	s.mu.Unlock()
	if first == next {
		return nil, nil
	}
	_, f, err := s.readNamed(ctx, next-1)
	if err != nil {
		return nil, err
	}
	return &f.Ref, nil
}

// Err returns the failure after which this source refuses every append, or
// nil. Only a new open of the directory gets past it.
func (s *OriginSource) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// ErrWithin is Err for a caller that waits for a running append no longer than ctx: broken is
// the failure of the source, and err that nobody could look.
func (s *OriginSource) ErrWithin(ctx context.Context) (broken, err error) {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	return s.err, nil
}

// readRef must not be called with s.mu held.
func (s *OriginSource) readRef(ctx context.Context, ref record.NormalRef) ([]byte, error) {
	first, next := s.bounds()
	if ref.Stream != s.stream || ref.Sequence < first || ref.Sequence >= next {
		return nil, fmt.Errorf("origin source reference outside verified prefix")
	}
	data, err := s.readFile(ctx, originName(ref.Sequence), 200, record.MaxFrame)
	if err != nil {
		return nil, err
	}
	actual, err := record.NormalReference(data)
	if err != nil {
		return nil, err
	}
	if actual != ref {
		return nil, fmt.Errorf("origin source exact reference mismatch: %w", errOtherFrame)
	}
	return data, nil
}

// Instances returns every verified suffix instance in order, with absolute
// indexes from the anchored base; an empty open instance is omitted. Lower
// runs below the authoritative anchor are in LowerInstances.
func (s *OriginSource) Instances() []OriginInstance {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]OriginInstance, 0, len(s.sealed)+1)
	for i, seal := range s.sealed {
		out = append(out, OriginInstance{Index: int(s.base) + i, First: seal.first, Last: seal.last, Bytes: int64(seal.bytes), Sealed: true})
	}
	if s.next > s.openFirst {
		out = append(out, OriginInstance{Index: int(s.base) + len(s.sealed), First: s.openFirst, Last: s.next - 1, Bytes: s.openBytes})
	}
	return out
}

// discover counts frame, seal and anchor files under the complete scan bound.
// The exact layout rule (frames 1..N and seals 0..K-1 without anchors, the
// anchored-suffix rule with them) is applied by plan.
func (s *OriginSource) discover(ctx context.Context) (l originLayout, retErr error) {
	d, err := s.backend.OpenDir(ctx, OriginDirectory(s.stream))
	if err != nil {
		return l, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	maxFrames, maxBytes := uint64(s.instances)*uint64(s.limit.Segments), int64(s.instances)*s.limit.Bytes
	var size int64
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, entry := range entries {
			kind, n, perr := parseOriginName(entry.Name)
			if perr != nil || entry.Info.Mode != 0o600 || entry.Info.Links != 1 {
				return l, fmt.Errorf("origin source file metadata: %w", ErrCorrupt)
			}
			l.marks += markOf(entry)
			switch kind {
			case originSealFile:
				if l.seals = append(l.seals, n); len(l.seals) >= s.instances {
					return l, ErrLimit
				}
			case originAnchorFile:
				if l.anchors = append(l.anchors, n); len(l.anchors) > s.maxAnchors {
					return l, ErrLimit
				}
			default:
				l.frames++
				l.highFrame = max(l.highFrame, n)
				size += entry.Info.Size
				if l.frames > maxFrames || size > maxBytes {
					return l, ErrLimit
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return l, err
		}
	}
	slices.Sort(l.seals)
	slices.Sort(l.anchors)
	return l, nil
}

// readFile reads one exclusive private file whose size lies within [lo, hi].
func (s *OriginSource) readFile(ctx context.Context, name string, lo, hi int64) (_ []byte, retErr error) {
	f, err := s.backend.Open(ctx, OriginDirectory(s.stream)+"/"+name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	statter, ok := f.(vfs.Statter)
	if !ok {
		return nil, fmt.Errorf("origin source requires descriptor metadata")
	}
	st, err := statter.Stat(ctx)
	if err != nil {
		return nil, err
	}
	if st.Mode != 0o600 || st.Links != 1 || st.Size < lo || st.Size > hi {
		return nil, ErrCorrupt
	}
	b := make([]byte, int(st.Size))
	if len(b) == 0 {
		return b, nil
	}
	n, err := f.ReadAt(ctx, b, 0)
	if err != nil || n != len(b) {
		return nil, errors.Join(io.ErrUnexpectedEOF, err)
	}
	if hi == record.MaxFrame {
		workstats.FrameRead()
	}
	return b, nil
}

func (s *OriginSource) write(ctx context.Context, name string, data []byte) (retErr error) {
	dir := OriginDirectory(s.stream)
	f, err := s.backend.Open(ctx, dir+"/"+name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	n, err := f.WriteAt(ctx, data, 0)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	if err := f.Sync(ctx); err != nil {
		return err
	}
	return s.backend.SyncDir(ctx, dir)
}

func originName(sequence uint64) string { return fmt.Sprintf("s%020d.hfsn", sequence) }
