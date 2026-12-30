package closurestore

import (
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Reader reads one published checkpoint beside the producer. It takes no lock and writes nothing.
// It says what the files say now, not what is durable.
type Reader struct {
	s  *Store
	at Checkpoint
}

// OpenCurrent returns the reader of the checkpoint that CURRENT names, or nil if nothing is
// published. The producer may publish another one at any time and then drops the files of this
// one that the new one does not name. So after an error of the reader ask Current.
func OpenCurrent(ctx context.Context, b segment.Backend, cluster, closure record.UUID) (*Reader, error) {
	c, ok, err := ReadCurrentManifest(ctx, b, cluster, closure)
	if err != nil || !ok {
		return nil, err
	}
	return &Reader{s: &Store{b: readOnly{b}, dir: Root + "/" + cluster.String() + "/" + closure.String(), cluster: cluster, closure: closure}, at: c}, nil
}

// Checkpoint is the one that r reads.
func (r *Reader) Checkpoint() Checkpoint { return r.at }

// Get reads an artifact and verifies every byte against ref.
func (r *Reader) Get(ctx context.Context, ref record.ArtifactRef) ([]byte, error) {
	return r.s.get(ctx, ref)
}

// Before is the manifest that the checkpoint names as its predecessor, nil if it names none.
func (r *Reader) Before(ctx context.Context) (*record.ClosureCheckpoint, error) {
	d := r.at.Manifest.Predecessor
	if d == nil {
		return nil, nil
	}
	c, err := r.s.load(ctx, *d)
	if err != nil {
		return nil, err
	}
	return &c.Manifest, nil
}

// Current reports whether CURRENT still names the checkpoint.
func (r *Reader) Current(ctx context.Context) (bool, error) {
	c, ok, err := ReadCurrentManifest(ctx, r.s.b, r.s.cluster, r.s.closure)
	return ok && c.Digest == r.at.Digest, err
}
