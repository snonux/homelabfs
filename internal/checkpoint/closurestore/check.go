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
	"hash"
	"io/fs"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// CheckCurrent is ReadCurrent that keeps only the first bytes of the baseline, at most keep
// of them. It verifies every byte all the same, in parts of record.ClosureChunkSize: that is
// the memory it takes beside the manifest, however large the baseline is.
func CheckCurrent(ctx context.Context, b segment.Backend, cluster, closure record.UUID, keep int) (m record.ClosureCheckpoint, head []byte, err error) {
	return (&Checks{}).Current(ctx, b, cluster, closure, keep)
}

// Checks makes checks of a baseline that go on where the one before ran out of time, so that a
// slow disk needs several looks and not one long one. What was read counts as long as the
// manifest names the same baseline and its name leads to the same file, by size and identity,
// and is not older than Age: a file that changes in its place, by a fault of the disk, is found
// only by another read. The manifest is read each time. One check at a time.
type Checks struct {
	Age  time.Duration
	Now  func() time.Time // nil is time.Now
	part *partCheck
}

type partCheck struct {
	ref       record.ArtifactRef
	file      vfs.Info
	began     time.Time
	at        int64 // every byte before it was read
	all, root hash.Hash
	head      []byte
	keep      int
	whole     bool
}

// Current is CheckCurrent.
func (k *Checks) Current(ctx context.Context, b segment.Backend, cluster, closure record.UUID, keep int) (m record.ClosureCheckpoint, head []byte, err error) {
	s := &Store{b: readOnly{b}, dir: Root + "/" + cluster.String() + "/" + closure.String(), cluster: cluster, closure: closure}
	for range readLooks {
		if m, head, err = k.look(ctx, s, keep); !errors.Is(err, errMeanwhile) {
			break
		}
	}
	return m, head, err
}

// Left is how many bytes of the baseline that was looked at last are left to read.
func (k *Checks) Left() int64 {
	if k.part == nil {
		return 0
	}
	return k.part.file.Size - k.part.at
}

func (k *Checks) look(ctx context.Context, s *Store, keep int) (m record.ClosureCheckpoint, head []byte, err error) {
	c, ok, err := s.lookManifest(ctx)
	if err != nil || !ok {
		return m, nil, err
	}
	head, err = k.check(ctx, s, c.Manifest.Baseline, keep)
	if err != nil {
		return m, nil, fmt.Errorf("baseline: %w", err)
	}
	return c.Manifest, head, nil
}

// check is Store.get in parts. It gives the first bytes only once all were verified.
func (k *Checks) check(ctx context.Context, s *Store, ref record.ArtifactRef, keep int) (head []byte, retErr error) {
	if ref.Length == 0 || ref.Length > MaxArtifact {
		return nil, fmt.Errorf("%w: artifact %s has length %d", ErrCorrupt, ref.Name, ref.Length)
	}
	name := artifactName(ref.SHA256)
	f, info, err := s.openPrivate(ctx, name)
	if err != nil {
		if ctx.Err() == nil {
			k.part = nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			err = fmt.Errorf("%w: artifact %s is missing", ErrCorrupt, ref.Name)
		}
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	if info.Size != int64(ref.Length) {
		k.part = nil
		return nil, fmt.Errorf("%w: %s has a wrong size", ErrCorrupt, name)
	}
	p := k.of(ref, info, keep)
	if ok, err := p.read(ctx, f); !ok {
		return nil, s.readFailed(name, err)
	}
	if !p.whole && !p.verifies() {
		k.part = nil
		return nil, fmt.Errorf("%w: artifact %s does not verify", ErrCorrupt, ref.Name)
	}
	p.whole = true
	return bytes.Clone(p.head[:min(len(p.head), keep)]), nil
}

// of is what is known of the baseline ref in the file info, a new one if that is not usable.
func (k *Checks) of(ref record.ArtifactRef, info vfs.Info, keep int) *partCheck {
	now := time.Now()
	if k.Now != nil {
		now = k.Now()
	}
	if p := k.part; p == nil || p.ref != ref || p.file != info || p.keep < keep || now.Sub(p.began) >= k.Age {
		k.part = &partCheck{ref: ref, file: info, began: now, all: sha256.New(), root: sha256.New(), keep: keep}
	}
	return k.part
}

// read goes on to the end of f, or says what stopped it. What it read before that counts.
func (p *partCheck) read(ctx context.Context, f vfs.File) (ok bool, err error) {
	part := make([]byte, min(p.file.Size-p.at, int64(record.ClosureChunkSize)))
	for p.at < p.file.Size {
		part = part[:min(p.file.Size-p.at, int64(len(part)))]
		if n, err := f.ReadAt(ctx, part, p.at); n != len(part) {
			return false, err
		}
		if p.at == 0 {
			p.head = bytes.Clone(part[:min(len(part), p.keep)])
		}
		sum := sha256.Sum256(part)
		_, _ = p.all.Write(part) // a hash returns no error
		_, _ = p.root.Write(sum[:])
		p.at += int64(len(part))
	}
	return true, nil
}

func (p *partCheck) verifies() bool {
	got := p.ref
	copy(got.SHA256[:], p.all.Sum(nil))
	copy(got.ChunkRoot[:], p.root.Sum(nil))
	got.ChunkSize = record.ClosureChunkSize
	return got == p.ref && p.ref.Name == fmt.Sprintf("%x", p.ref.SHA256[:])
}
