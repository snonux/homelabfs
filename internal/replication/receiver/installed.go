package receiver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// pendingInstall keeps only the cuts left to reopen. Open after a restart
// already derives all copies from disk, so this is for a live retry only.
type pendingInstall struct {
	d     record.Hash
	basis record.NormalRef
	left  []record.SourceCut
}

// adoptPublished runs under resyncMu. A readback error after the rename of
// ROOT used to leave the copies gated even after a successful retry. limit is
// that of readPointerWithin; an outstanding install is always read back.
func (r *Receiver) adoptPublished(ctx context.Context, limit time.Duration) (*installedRoot, error) {
	if r.pendingRoot != nil {
		limit = 0
	}
	root, err := r.readInstalled(ctx, limit)
	if err != nil {
		return nil, err
	}
	pending := root != nil && r.pendingRoot != nil && r.pendingRoot.d == root.d
	if !pending && r.broken == nil {
		return root, nil
	}
	defer r.lockInstall()()
	if !pending {
		r.reads(ctx, root)
	} else if err := r.finishInstall(ctx, root); err != nil {
		return nil, err
	}
	return root, nil
}

// finishInstall runs with both locks. Reopen each copy once. A copy that
// already reopened can have received more frames between attempts.
func (r *Receiver) finishInstall(ctx context.Context, root *installedRoot) error {
	p := r.pendingRoot
	if root.policy != p.basis {
		return fmt.Errorf("receiver: installed policy changed: %w", ErrStagingBlocked)
	}
	r.installed = root
	for len(p.left) > 0 {
		if err := r.reloadCopy(ctx, p.left[0].Stream); err != nil {
			return err
		}
		p.left = p.left[1:]
	}
	r.reads(ctx, root)
	r.pendingRoot = nil
	return nil
}

// ReopenCopy returns the copy of a journal of origin when none is open for readers. An install
// closes every copy that it looks at, also one that it does not change, and opens them again
// behind the root pointer, or when it fails. One that did not open then stays closed until a frame
// comes. Nil if r has no copy of origin's; one that is not usable now is an error. One that rests
// on an installed checkpoint that does not read is returned: its frames are whole, and one of them
// may name the checkpoint that replaces the damaged one.
func (r *Receiver) ReopenCopy(ctx context.Context, origin record.UUID) (*segment.OriginSource, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var closed []error
	for s := range r.streams {
		if s.Origin != origin || !r.copyStream(s) {
			continue
		}
		_, err := r.loadUntil(ctx, s)
		if err == nil {
			var c *copyState
			if c, err = r.readable(s); err == nil {
				return c.src, nil
			}
		}
		closed = append(closed, fmt.Errorf("%w: origin %s, journal %s: %w", ErrCopyUnusable, s.Origin, s.Journal, err))
	}
	return nil, errors.Join(closed...)
}

// loadUntil is load for a ctx that may end while r goes on. A cut open says nothing about the
// copy, so it does not stay as its failure.
func (r *Receiver) loadUntil(ctx context.Context, s record.OriginStream) (*copyState, error) {
	c := r.state(s)
	before := c.err
	c, err := r.load(ctx, s)
	if err != nil && before == nil && ctx.Err() != nil {
		c.reset()
	}
	return c, err
}

// verifyInstalledFiles checks the assembled files in the root. A manifest
// and even a whole stage do not prove that these copies are still readable.
// This proves local byte identity only, not a contiguous archive chain.
func verifyInstalledFiles(ctx context.Context, b segment.Backend, dir string, m record.ClosureCheckpoint) error {
	return CheckFiles(ctx, b, m, func(a record.ArtifactRef) string { return dir + "/" + a.Name })
}

// CheckFiles reads every artifact of m from the file that path names, 4 MiB at a time, and compares
// it with its hash. Of the bytes it keeps only a baseline of at most 64 MiB, until that has named
// its claim artifacts.
func CheckFiles(ctx context.Context, b segment.Backend, m record.ClosureCheckpoint, path func(record.ArtifactRef) string) error {
	refs, err := filedRefs(ctx, b, path(m.Baseline), m)
	if err != nil {
		return err
	}
	for _, a := range refs[1:] { // filedRefs checked the baseline
		if err := verifyWhole(ctx, b, path(a), a); err != nil {
			return fmt.Errorf("receiver: artifact %q: %w", a.Name, err)
		}
	}
	return nil
}

// InstalledCuts returns what the gated root pointer of a's volume covers of
// each stream, as it is on the disk of b. Nothing if no pointer was published.
// An unreadable pointer, manifest, baseline, claim or archive is an error.
func InstalledCuts(ctx context.Context, b segment.Backend, a record.NormalAuthority) ([]record.SourceCut, error) {
	return InstalledCutsWithin(ctx, b, a, nil, 0)
}

// InstalledCutsWithin is InstalledCuts for a caller that asks again and again: it reads the
// artifacts only if known, which belongs to b, has no readback of them that began less than
// limit ago.
func InstalledCutsWithin(ctx context.Context, b segment.Backend, a record.NormalAuthority, known *InstalledReadback, limit time.Duration) ([]record.SourceCut, error) {
	if len(a.Volumes) != 1 {
		return nil, fmt.Errorf("receiver: installed cuts of %d volumes, not one", len(a.Volumes))
	}
	r := &Receiver{cfg: Config{Backend: b, Authority: a, Readback: known}, vol: a.Volumes[0]}
	root, err := r.readPointerWithin(ctx, limit)
	if err != nil || root == nil {
		return nil, err
	}
	m, err := r.readManifest(ctx, root.d)
	if err != nil {
		return nil, err
	}
	return m.Sources, nil
}

// InstalledManifest returns the gated root's digest and manifest, if a pointer
// was published.
func InstalledManifest(ctx context.Context, b segment.Backend, a record.NormalAuthority) (record.Hash, record.ClosureCheckpoint, bool, error) {
	if len(a.Volumes) != 1 {
		return record.Hash{}, record.ClosureCheckpoint{}, false, fmt.Errorf("receiver: installed manifest of %d volumes, not one", len(a.Volumes))
	}
	r := &Receiver{cfg: Config{Backend: b, Authority: a}, vol: a.Volumes[0]}
	root, err := r.readPointer(ctx)
	if err != nil || root == nil {
		return record.Hash{}, record.ClosureCheckpoint{}, false, err
	}
	m, err := r.readManifest(ctx, root.d)
	return root.d, m, err == nil, err
}

// Root is what the gated root pointer names: a checkpoint, and the frame with the policy by which
// it was installed.
type Root struct {
	Checkpoint record.Hash
	Manifest   record.ClosureCheckpoint
	Policy     record.NormalRef
}

// InstalledRoot returns what the gated root pointer names, nil if no pointer was published. It
// reads the pointer and the manifest only, so it says nothing of the other files.
func InstalledRoot(ctx context.Context, b segment.Backend, a record.NormalAuthority) (*Root, error) {
	if len(a.Volumes) != 1 {
		return nil, fmt.Errorf("receiver: installed root of %d volumes, not one", len(a.Volumes))
	}
	r := &Receiver{cfg: Config{Backend: b, Authority: a}, vol: a.Volumes[0]}
	d, policy, present, err := r.readPointerFile(ctx)
	if err != nil || !present {
		return nil, err
	}
	m, err := r.readManifest(ctx, d)
	if err != nil {
		return nil, err
	}
	return &Root{Checkpoint: d, Manifest: m, Policy: policy}, nil
}

// InstalledFiles is the checkpoint that the gated root pointer names, to be served
// from its files, or nil if no pointer was published. Unlike InstalledManifest it
// reads only the pointer and the manifest: StageFiles checks an artifact when it
// serves it.
func InstalledFiles(ctx context.Context, b segment.Backend, a record.NormalAuthority) (*StageFiles, error) {
	if len(a.Volumes) != 1 {
		return nil, fmt.Errorf("receiver: installed files of %d volumes, not one", len(a.Volumes))
	}
	r := &Receiver{cfg: Config{Backend: b, Authority: a}, vol: a.Volumes[0]}
	d, _, present, err := r.readPointerFile(ctx)
	if err != nil || !present {
		return nil, err
	}
	dir := StageDirectory(a.Cluster, r.vol.Volume, r.vol.Generation, d)
	raw, err := readBounded(ctx, b, dir+"/"+manifestName, maxStagePart)
	if err != nil {
		return nil, err
	}
	return NewStageFiles(b, d, raw, func(ref record.ArtifactRef) string { return r.installDir(d) + "/" + ref.Name })
}

// StagedManifest reads the manifest d of a stage on this disk, installed or
// not. Its bytes have the digest d; nothing else about it is checked.
func StagedManifest(ctx context.Context, b segment.Backend, a record.NormalAuthority, d record.Hash) (record.ClosureCheckpoint, error) {
	if len(a.Volumes) != 1 {
		return record.ClosureCheckpoint{}, fmt.Errorf("receiver: staged manifest of %d volumes, not one", len(a.Volumes))
	}
	r := &Receiver{cfg: Config{Backend: b, Authority: a}, vol: a.Volumes[0]}
	return r.readManifest(ctx, d)
}
