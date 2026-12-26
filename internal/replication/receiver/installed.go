package receiver

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// InstalledCuts returns what the gated root pointer of a's volume covers of
// each stream, as it is on the disk of b. Nothing if no pointer was published.
// A pointer or manifest that cannot be read whole is an error.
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
