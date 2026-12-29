package closurestore

// ReadCurrent for a reader that needs no byte of the baseline but its header (task ad5, T9c).
// A baseline can have 1 GiB, and a look at a node's disk that reads it whole takes that much
// memory from a node of 2 GiB, in the middle of a takeover.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// CheckCurrent is ReadCurrent that keeps only the first bytes of the baseline, at most keep
// of them. It verifies every byte all the same, in parts of record.ClosureChunkSize: that is
// the memory it takes beside the manifest, however large the baseline is.
func CheckCurrent(ctx context.Context, b segment.Backend, cluster, closure record.UUID, keep int) (m record.ClosureCheckpoint, head []byte, err error) {
	s := &Store{b: readOnly{b}, dir: Root + "/" + cluster.String() + "/" + closure.String(), cluster: cluster, closure: closure}
	for range readLooks {
		if m, head, err = s.checkLook(ctx, keep); !errors.Is(err, errMeanwhile) {
			break
		}
	}
	return m, head, err
}

func (s *Store) checkLook(ctx context.Context, keep int) (m record.ClosureCheckpoint, head []byte, err error) {
	c, ok, err := s.lookManifest(ctx)
	if err != nil || !ok {
		return m, nil, err
	}
	head, err = s.check(ctx, c.Manifest.Baseline, keep)
	if err != nil {
		return m, nil, fmt.Errorf("baseline: %w", err)
	}
	return c.Manifest, head, nil
}

// check is get in parts. It gives the first bytes only once all were verified.
func (s *Store) check(ctx context.Context, ref record.ArtifactRef, keep int) (head []byte, retErr error) {
	if ref.Length == 0 || ref.Length > MaxArtifact {
		return nil, fmt.Errorf("%w: artifact %s has length %d", ErrCorrupt, ref.Name, ref.Length)
	}
	name := artifactName(ref.SHA256)
	f, size, err := s.openPrivate(ctx, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: artifact %s is missing", ErrCorrupt, ref.Name)
	}
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	if size != int64(ref.Length) {
		return nil, fmt.Errorf("%w: %s has a wrong size", ErrCorrupt, name)
	}
	all, root := sha256.New(), sha256.New()
	part := make([]byte, min(size, int64(record.ClosureChunkSize)))
	for at := int64(0); at < size; at += int64(len(part)) {
		part = part[:min(size-at, int64(len(part)))]
		if n, err := f.ReadAt(ctx, part, at); n != len(part) {
			return nil, s.readFailed(name, err)
		}
		if at == 0 {
			head = bytes.Clone(part[:min(len(part), keep)])
		}
		sum := sha256.Sum256(part)
		_, _ = all.Write(part) // a hash returns no error
		_, _ = root.Write(sum[:])
	}
	got := ref
	copy(got.SHA256[:], all.Sum(nil))
	copy(got.ChunkRoot[:], root.Sum(nil))
	if got.ChunkSize = record.ClosureChunkSize; got != ref || ref.Name != fmt.Sprintf("%x", ref.SHA256[:]) {
		return nil, fmt.Errorf("%w: artifact %s does not verify", ErrCorrupt, ref.Name)
	}
	return head, nil
}
