package receiver

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// verifyInstalledFiles checks the assembled files in the root. A manifest
// and even a whole stage do not prove that these copies are still readable.
// This proves local byte identity only, not a contiguous archive chain.
func verifyInstalledFiles(ctx context.Context, b segment.Backend, dir string, m record.ClosureCheckpoint) error {
	refs, err := stageArtifacts(m)
	if err != nil {
		return err
	}
	for _, a := range refs {
		if err := verifyWhole(ctx, b, dir+"/"+a.Name, a); err != nil {
			return fmt.Errorf("receiver: installed artifact %q: %w", a.Name, err)
		}
	}
	return nil
}

// InstalledCuts returns what the gated root pointer of a's volume covers of
// each stream, as it is on the disk of b. Nothing if no pointer was published.
// An unreadable pointer, manifest, baseline or archive is an error.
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
