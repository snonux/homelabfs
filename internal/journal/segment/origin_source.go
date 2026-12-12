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
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// OriginSource is a bounded immutable v3 source-fragment store. Each complete
// frame has a separate exclusive file. Frames are grouped into instances; a
// full instance is sealed by a storage-level manifest before the next frame
// rolls into a new instance. It preserves uncertain failed files; restart
// verifies every byte of every instance behind closed external gates. The
// caller must exclude concurrent other instances for this directory's complete
// lifetime. It provides local sync only, never selection, serving, retention,
// deletion or GC rights.
type OriginSource struct {
	mu        sync.Mutex
	backend   Backend
	stream    record.OriginStream
	next      uint64
	limit     Limits
	instances int
	sealed    []originSeal
	openFirst uint64
	openBytes int64
	openHash  hash.Hash
	err       error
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
func OpenRollingOriginSource(ctx context.Context, backend Backend, stream record.OriginStream, limit OriginLimits) (*OriginSource, error) {
	probe := record.NormalRecord{Stream: stream, Sequence: 1, Operation: stream.Journal, Creator: record.Launch{Node: stream.Origin, Incarnation: stream.Journal}, Payload: record.OriginOpen{Segment: stream.Journal, MaximumBytes: 1024}}
	if _, err := record.EncodeNormal(probe); err != nil {
		return nil, err
	}
	limit, err := limit.normalize()
	if err != nil {
		return nil, err
	}
	s := &OriginSource{backend: backend, stream: stream, next: 1, limit: limit.Instance, instances: limit.Instances}
	frames, seals, err := s.discover(ctx)
	if err != nil {
		return nil, err
	}
	sealList, err := s.readSeals(ctx, seals, frames)
	if err != nil {
		return nil, err
	}
	if err := s.verify(ctx, frames, sealList, true); err != nil {
		return nil, err
	}
	if err := backend.SyncDir(ctx, OriginDirectory(stream)); err != nil {
		return nil, err
	}
	return s, nil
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
	if l.Instance.Segments < 1 || l.Instance.Segments > 4096 || l.Instance.Bytes < 1 || l.Instance.Bytes > 64<<20 || l.Instances < 1 || l.Instances > MaxOriginInstances {
		return l, ErrLimit
	}
	return l, nil
}

// verify reads frames 1..frames in order, checks exact identity, instance
// bounds and every seal digest. With resync it also resyncs open-instance
// frames; without, it is strictly read-only (torn-tail inspection).
func (s *OriginSource) verify(ctx context.Context, frames uint64, seals []originSeal, resync bool) error {
	s.resetOpen(1)
	for n := uint64(1); n <= frames; n++ {
		data, err := s.readFile(ctx, originName(n), 200, record.MaxFrame)
		if err != nil {
			return err
		}
		r, err := record.DecodeNormal(data)
		if err != nil {
			return err
		}
		if r.Stream != s.stream || r.Sequence != n {
			return fmt.Errorf("origin source identity: %w", ErrCorrupt)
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
			return ErrLimit
		}
		s.openBytes += int64(len(data))
		s.openHash.Write(data)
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
// Cancellation or any uncertain I/O poisons this instance until full reopen.
// The caller must not mutate data while Append is executing.
func (s *OriginSource) Append(ctx context.Context, data []byte) (record.NormalRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return record.NormalRef{}, s.err
	}
	ref, err := record.NormalReference(data)
	if err != nil {
		return record.NormalRef{}, err
	}
	if ref.Stream != s.stream || ref.Sequence > s.next {
		return record.NormalRef{}, fmt.Errorf("origin source identity/gap")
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
	if err := s.rollIfFull(ctx, int64(len(data))); err != nil {
		return record.NormalRef{}, err
	}
	if err := s.write(ctx, originName(s.next), data); err != nil {
		s.err = err
		return record.NormalRef{}, err
	}
	s.next++
	s.openBytes += int64(len(data))
	s.openHash.Write(data)
	return ref, nil
}

// rollIfFull seals a nonempty open instance that cannot take size more bytes.
func (s *OriginSource) rollIfFull(ctx context.Context, size int64) error {
	if s.next == math.MaxUint64 {
		return ErrLimit
	}
	count := s.next - s.openFirst
	if count < uint64(s.limit.Segments) && size <= s.limit.Bytes-s.openBytes {
		return nil
	}
	if count == 0 || len(s.sealed)+1 >= s.instances || size > s.limit.Bytes {
		return ErrLimit
	}
	if err := s.sealOpen(ctx); err != nil {
		s.err = err
		return err
	}
	return nil
}

// Read returns owned exact bytes after complete identity and hash verification.
func (s *OriginSource) Read(ctx context.Context, ref record.NormalRef) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readRef(ctx, ref)
}

func (s *OriginSource) readRef(ctx context.Context, ref record.NormalRef) ([]byte, error) {
	if ref.Stream != s.stream || ref.Sequence == 0 || ref.Sequence >= s.next {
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
		return nil, fmt.Errorf("origin source exact reference mismatch: %w", ErrCorrupt)
	}
	return data, nil
}

// Instances returns every verified instance in order; an empty open instance
// is omitted.
func (s *OriginSource) Instances() []OriginInstance {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]OriginInstance, 0, len(s.sealed)+1)
	for i, seal := range s.sealed {
		out = append(out, OriginInstance{Index: i, First: seal.first, Last: seal.last, Bytes: int64(seal.bytes), Sealed: true})
	}
	if s.next > s.openFirst {
		out = append(out, OriginInstance{Index: len(s.sealed), First: s.openFirst, Last: s.next - 1, Bytes: s.openBytes})
	}
	return out
}

// discover counts frame and seal files under the complete scan bound and checks
// that they name exactly frames 1..N and seals 0..K-1.
func (s *OriginSource) discover(ctx context.Context) (frames uint64, seals int, retErr error) {
	d, err := s.backend.OpenDir(ctx, OriginDirectory(s.stream))
	if err != nil {
		return 0, 0, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	maxFrames, maxBytes := uint64(s.instances)*uint64(s.limit.Segments), int64(s.instances)*s.limit.Bytes
	var size int64
	var highFrame, highSeal uint64
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, entry := range entries {
			frame, n, perr := parseOriginName(entry.Name)
			if perr != nil || entry.Info.Mode != 0o600 || entry.Info.Links != 1 {
				return 0, 0, fmt.Errorf("origin source file metadata: %w", ErrCorrupt)
			}
			if !frame {
				seals++
				highSeal = max(highSeal, n+1)
				if seals >= s.instances {
					return 0, 0, ErrLimit
				}
				continue
			}
			frames++
			highFrame = max(highFrame, n)
			size += entry.Info.Size
			if frames > maxFrames || size > maxBytes {
				return 0, 0, ErrLimit
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, 0, err
		}
	}
	if highFrame != frames || highSeal != uint64(seals) {
		return 0, 0, fmt.Errorf("origin source gap/foreign filename: %w", ErrCorrupt)
	}
	return frames, seals, nil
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
