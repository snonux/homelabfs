package closurestore

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// An archive artifact holds one sealed instance of one stream: a 120-byte
// header (magic, version, reserved, stream), the instance's exact 80-byte seal
// and its exact frames. The seal bounds the frames and binds them by digest.
var archiveMagic = [8]byte{'H', 'F', 'S', 'N', 'A', 'R', 'C', 'H'}

const (
	archiveHeader = 8 + 4 + 4 + 4*16 + 8 + 2*16
	archivePrefix = archiveHeader + segment.OriginSealSize
)

func archiveHead(s record.OriginStream) []byte {
	b := append(make([]byte, 0, archivePrefix), archiveMagic[:]...)
	b = binary.BigEndian.AppendUint32(b, 1)
	b = binary.BigEndian.AppendUint32(b, 0)
	for _, id := range []record.UUID{s.Cluster, s.Volume, s.Generation, s.Configuration} {
		b = append(b, id[:]...)
	}
	b = binary.BigEndian.AppendUint64(b, s.Epoch)
	return append(append(b, s.Origin[:]...), s.Journal[:]...)
}

// DecodeArchive verifies an archive artifact of stream: every byte, and every
// frame's identity and position. It returns the frame references.
func DecodeArchive(stream record.OriginStream, data []byte) (segment.OriginInstance, []record.NormalRef, error) {
	if len(data) < archivePrefix || !bytes.Equal(data[:archiveHeader], archiveHead(stream)) {
		return segment.OriginInstance{}, nil, fmt.Errorf("%w: archive of another stream or of an unknown version", ErrCorrupt)
	}
	in, refs, err := segment.VerifySealedInstance(stream, data[archiveHeader:archivePrefix], data[archivePrefix:])
	if err != nil {
		return segment.OriginInstance{}, nil, fmt.Errorf("%w: archive: %w", ErrCorrupt, err)
	}
	return in, refs, nil
}

// IsArchive reports whether data begins like an archive artifact.
func IsArchive(data []byte) bool { return bytes.HasPrefix(data, archiveMagic[:]) }

// ArchiveFrames verifies an archive artifact of whatever stream its header names and
// hands every frame to visit, in order.
func ArchiveFrames(data []byte, visit func(record.NormalRef, []byte) error) (record.OriginStream, segment.OriginInstance, error) {
	var s record.OriginStream
	if len(data) < archivePrefix {
		return s, segment.OriginInstance{}, fmt.Errorf("%w: archive: too short", ErrCorrupt)
	}
	at := data[len(archiveMagic)+4+4:]
	for _, id := range []*record.UUID{&s.Cluster, &s.Volume, &s.Generation, &s.Configuration} {
		at = at[copy(id[:], at):]
	}
	s.Epoch, at = binary.BigEndian.Uint64(at), at[8:]
	copy(s.Journal[:], at[copy(s.Origin[:], at):])
	in, refs, err := DecodeArchive(s, data)
	if err != nil {
		return s, in, err
	}
	const lengthAt = 16 // of the normal frame envelope; DecodeArchive checked it
	frames := data[archivePrefix:]
	for _, ref := range refs {
		size := binary.BigEndian.Uint32(frames[lengthAt:])
		if err := visit(ref, frames[:size]); err != nil {
			return s, in, err
		}
		frames = frames[size:]
	}
	return s, in, nil
}

// Instances is the part of segment.OriginSource an archive reads.
type Instances interface {
	SealedInstance(ctx context.Context, index int) (segment.SealedInstance, error)
	Instances() []segment.OriginInstance
	LowerInstances() []segment.OriginInstance
}

// Archive makes every sealed instance src still holds durable as an artifact
// and returns their references in stream order. An instance that the current
// checkpoint names, or that this lifetime archived, is not read again: a
// sealed instance never changes. The caller excludes a trim of src.
func (s *Store) Archive(ctx context.Context, stream record.OriginStream, src Instances) ([]record.ArchiveRef, error) {
	var out []record.ArchiveRef
	for _, in := range append(src.LowerInstances(), src.Instances()...) {
		if !in.Sealed {
			continue
		}
		ref, ok, err := s.known(archiveKey{stream, uint64(in.Index)})
		if err == nil && !ok {
			ref, err = s.archiveOne(ctx, stream, src, in)
		}
		if err != nil {
			return nil, err
		}
		if ref.LastIndex != uint64(in.Index) || ref.First != in.First || ref.Last != in.Last {
			return nil, fmt.Errorf("%w: instance %d is archived with other bounds", ErrCorrupt, in.Index)
		}
		out = append(out, ref)
	}
	return out, nil
}

// ToArchive is how many bytes Archive would write for src: every sealed instance that neither
// the current checkpoint names nor this lifetime archived or found (FindArchived).
func (s *Store) ToArchive(stream record.OriginStream, src Instances) (uint64, error) {
	head := uint64(len(archiveHead(stream)) + segment.OriginSealBytes)
	var need uint64
	for _, in := range append(src.LowerInstances(), src.Instances()...) {
		if !in.Sealed {
			continue
		}
		if _, ok, err := s.known(archiveKey{stream, uint64(in.Index)}); err != nil {
			return 0, err
		} else if !ok {
			need += head + uint64(in.Bytes)
		}
	}
	return need, nil
}

// FindArchived looks for the artifacts that an attempt before a restart left behind: Archive
// would write nothing for them, so ToArchive no longer counts what is found. It writes nothing.
// It has to read each instance to know the name of its artifact, but does so once in a
// lifetime: nobody else makes files in this directory. A damaged artifact counts as absent.
func (s *Store) FindArchived(ctx context.Context, stream record.OriginStream, src Instances) error {
	for _, in := range append(src.LowerInstances(), src.Instances()...) {
		key := archiveKey{stream, uint64(in.Index)}
		if !in.Sealed || s.absent[key] {
			continue
		}
		if _, ok, err := s.known(key); err != nil {
			return err
		} else if ok {
			continue
		}
		data, ref, err := archiveOf(ctx, stream, src, in)
		if err != nil {
			return err
		}
		ref.Artifact = Reference(data)
		switch _, err := s.Get(ctx, ref.Artifact); {
		case err == nil:
			s.keepArchived(key, ref)
		case errors.Is(err, ErrCorrupt): // Get's answer for a missing one too
			s.absent[key] = true
		default:
			return err
		}
	}
	return nil
}

// LimitRoom makes Archive ask room before each artifact that it has to write, with its size. An
// error ends the archive before that one.
func (s *Store) LimitRoom(room func(ctx context.Context, need uint64) error) { s.room = room }

// archiveKey names one instance of one stream.
type archiveKey struct {
	stream record.OriginStream
	index  uint64
}

func (s *Store) known(k archiveKey) (record.ArchiveRef, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.archived[k]
	return a, ok, s.err
}

// archiveOf reads one sealed instance and makes the bytes of its artifact. The reference lacks
// the artifact itself.
func archiveOf(ctx context.Context, stream record.OriginStream, src Instances, in segment.OriginInstance) ([]byte, record.ArchiveRef, error) {
	sealed, err := src.SealedInstance(ctx, in.Index)
	if err != nil {
		return nil, record.ArchiveRef{}, err
	}
	data := slices.Concat(archiveHead(stream), sealed.Seal, sealed.Frames)
	got, _, err := DecodeArchive(stream, data)
	return data, record.ArchiveRef{Stream: stream, FirstIndex: uint64(got.Index), LastIndex: uint64(got.Index), First: got.First, Last: got.Last}, err
}

func (s *Store) archiveOne(ctx context.Context, stream record.OriginStream, src Instances, in segment.OriginInstance) (record.ArchiveRef, error) {
	data, ref, err := archiveOf(ctx, stream, src, in)
	if err != nil {
		return record.ArchiveRef{}, err
	}
	if s.room != nil {
		if err := s.room(ctx, uint64(len(data))); err != nil {
			return record.ArchiveRef{}, err
		}
	}
	if ref.Artifact, err = s.Put(ctx, data); err != nil {
		return record.ArchiveRef{}, err
	}
	s.keepArchived(archiveKey{stream, ref.FirstIndex}, ref)
	return ref, nil
}

func (s *Store) keepArchived(k archiveKey, ref record.ArchiveRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.archived[k] = ref
}

// Archived reports whether the published chain names archives for all of
// stream's frames from its anchor through through. It reads manifests only:
// VerifyArchive proves the bytes.
func (s *Store) Archived(ctx context.Context, stream record.OriginStream, through uint64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil || s.current == nil {
		return false, err
	}
	cut, ok := sourceCut(s.current.Manifest, stream)
	if !ok {
		return false, nil
	}
	refs, _, err := s.chain(ctx, stream, cut.Anchor, through)
	return err == nil && contiguous(refs, cut.Anchor, through), err
}

// VerifyArchive proves that the published checkpoint chain holds stream's
// frames from through through, both included: it reads every archive artifact
// of that range again and verifies each byte. It refuses a from below the
// chain's anchor, of which no archive says anything. Where a checkpoint of the
// chain names the frame at its cut, the archived one must be that frame.
func (s *Store) VerifyArchive(ctx context.Context, stream record.OriginStream, from, through uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil {
		return err
	}
	if s.current == nil {
		return fmt.Errorf("%w: no published checkpoint", ErrRefused)
	}
	cut, ok := sourceCut(s.current.Manifest, stream)
	if !ok || from < cut.Anchor || through < from || through > cut.Through {
		return fmt.Errorf("%w: the current checkpoint does not cover frames %d to %d of the stream", ErrRefused, from, through)
	}
	refs, ends, err := s.chain(ctx, stream, from, through)
	if err != nil {
		return err
	}
	next := from
	for i, a := range refs {
		if next > through || !follows(i, a, next) {
			break // a gap is reported below
		}
		if err := s.verifyOne(ctx, a, ends); err != nil {
			return err
		}
		next = a.Last + 1
	}
	if next <= through {
		return fmt.Errorf("%w: no archive of the chain holds frame %d", ErrRefused, next)
	}
	return nil
}

func (s *Store) verifyOne(ctx context.Context, a record.ArchiveRef, ends map[uint64]record.NormalRef) error {
	data, err := s.get(ctx, a.Artifact)
	if err != nil {
		return err
	}
	in, refs, err := DecodeArchive(a.Stream, data)
	if err != nil {
		return err
	}
	if uint64(in.Index) != a.FirstIndex || a.LastIndex != a.FirstIndex || in.First != a.First || in.Last != a.Last {
		return fmt.Errorf("%w: archive %s is of another instance", ErrCorrupt, a.Artifact.Name)
	}
	for _, r := range refs {
		if want, ok := ends[r.Sequence]; ok && want != r {
			return fmt.Errorf("%w: a checkpoint names another frame at %d", ErrCorrupt, r.Sequence)
		}
	}
	return nil
}

// chain collects stream's archives from the current checkpoint back until
// they reach from, and the frame each checkpoint names at its cut.
func (s *Store) chain(ctx context.Context, stream record.OriginStream, from, through uint64) ([]record.ArchiveRef, map[uint64]record.NormalRef, error) {
	found, ends := map[uint64]record.ArchiveRef{}, map[uint64]record.NormalRef{}
	for c := *s.current; ; {
		if cut, ok := sourceCut(c.Manifest, stream); ok && cut.Last != nil {
			if old, ok := ends[cut.Through]; ok && old != *cut.Last {
				return nil, nil, fmt.Errorf("%w: two checkpoints name different frames at %d", ErrCorrupt, cut.Through)
			}
			ends[cut.Through] = *cut.Last
		}
		for _, a := range c.Manifest.Archive {
			if a.Stream != stream || a.Last < from {
				continue
			}
			if old, ok := found[a.FirstIndex]; ok && old != a {
				return nil, nil, fmt.Errorf("%w: two archives of instance %d", ErrCorrupt, a.FirstIndex)
			}
			found[a.FirstIndex] = a
		}
		refs := make([]record.ArchiveRef, 0, len(found))
		for _, a := range found {
			refs = append(refs, a)
		}
		slices.SortFunc(refs, func(a, b record.ArchiveRef) int { return cmp.Compare(a.FirstIndex, b.FirstIndex) })
		if c.Manifest.Predecessor == nil || contiguous(refs, from, through) {
			return refs, ends, nil
		}
		var err error
		if c, err = s.load(ctx, *c.Manifest.Predecessor); err != nil {
			return nil, nil, err
		}
	}
}

// follows reports whether refs[i] = a holds the frame next. Only the first may
// begin below it: a proof may start inside an instance.
func follows(i int, a record.ArchiveRef, next uint64) bool {
	return a.First == next || i == 0 && a.First < next
}

func contiguous(refs []record.ArchiveRef, next, through uint64) bool {
	for i, a := range refs {
		if next > through || !follows(i, a, next) {
			break
		}
		next = a.Last + 1
	}
	return next > through
}

func sourceCut(m record.ClosureCheckpoint, stream record.OriginStream) (record.SourceCut, bool) {
	i := slices.IndexFunc(m.Sources, func(c record.SourceCut) bool { return c.Stream == stream })
	if i < 0 {
		return record.SourceCut{}, false
	}
	return m.Sources[i], true
}
