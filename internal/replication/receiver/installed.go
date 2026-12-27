package receiver

import (
	"context"
	"fmt"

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
// ROOT used to leave the copies gated even after a successful retry.
func (r *Receiver) adoptPublished(ctx context.Context) (*installedRoot, error) {
	root, err := r.readPointer(ctx)
	if err != nil || root == nil || r.pendingRoot == nil || r.pendingRoot.d != root.d {
		return root, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.finishInstall(ctx, root); err != nil {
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
	r.pendingRoot = nil
	return nil
}

// verifyInstalledFiles checks the assembled files in the root. A manifest
// and even a whole stage do not prove that these copies are still readable.
// This proves local byte identity only, not a contiguous archive chain.
func verifyInstalledFiles(ctx context.Context, b segment.Backend, dir string, m record.ClosureCheckpoint) error {
	refs, err := installedRefs(ctx, b, dir, m)
	if err != nil {
		return err
	}
	for _, a := range refs[1:] { // installedRefs checked the baseline
		if err := verifyWhole(ctx, b, dir+"/"+a.Name, a); err != nil {
			return fmt.Errorf("receiver: installed artifact %q: %w", a.Name, err)
		}
	}
	return nil
}

// InstalledCuts returns what the gated root pointer of a's volume covers of
// each stream, as it is on the disk of b. Nothing if no pointer was published.
// An unreadable pointer, manifest, baseline, claim or archive is an error.
func InstalledCuts(ctx context.Context, b segment.Backend, a record.NormalAuthority) ([]record.SourceCut, error) {
	if len(a.Volumes) != 1 {
		return nil, fmt.Errorf("receiver: installed cuts of %d volumes, not one", len(a.Volumes))
	}
	r := &Receiver{cfg: Config{Backend: b, Authority: a}, vol: a.Volumes[0]}
	root, err := r.readPointer(ctx)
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
