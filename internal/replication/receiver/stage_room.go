package receiver

import (
	"context"
	"crypto/sha256"
	"errors"
	"math"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func (r *Receiver) fetchManifest(ctx context.Context, p *stagePlan, rs Resync) ([]byte, error) {
	return fetchPart(ctx, rs.Holders, StageRequest{Checkpoint: p.d, Part: PartManifest}, -1, func(b []byte) bool {
		return r.verifyManifest(p, rs, b, false) == nil
	})
}

// Before INTENT charge the files of a whole fresh stage and its install.
// On resume the verified files may already take nearly all that room. Only
// the remaining writes are charged then, each before its publication.
func (r *Receiver) admitStage(ctx context.Context, p *stagePlan, rs Resync) error {
	present, err := exists(ctx, r.cfg.Backend, p.dir+"/"+intentName)
	if err != nil || present {
		return err
	}
	p.manifest, err = r.fetchManifest(ctx, p, rs)
	if err != nil {
		return err
	}
	ref, err := record.NormalReference(rs.Policy)
	if err != nil {
		return err
	}
	pointer, err := encodePointer(p.d, ref)
	if err != nil {
		return err
	}
	intent := encodeIntent(p.d, r.cfg.Self, rs.Policy)
	refs, err := offeredRefs(ctx, p, rs.Holders)
	if err != nil {
		return err
	}
	metadata := len(intent) + len(p.manifest) + len(encodeStaged(p.d, refs)) + len(pointer)
	need, err := stageBytes(uint64(metadata), refs)
	if err != nil {
		return err
	}
	return p.room(ctx, need)
}

// stageBytes counts every distinct artifact twice (chunks and assembled
// root), and the table once. The limit on the table also bounds arithmetic
// for each artifact. Reject larger lengths before rounding up the chunk count.
func stageBytes(need uint64, refs []record.ArtifactRef) (uint64, error) {
	for _, a := range refs {
		if a.ChunkSize != record.ClosureChunkSize || a.Length > uint64(maxStagePart/sha256.Size)*uint64(a.ChunkSize) {
			return 0, errors.New("receiver: artifact exceeds the stage table bound")
		}
		add := 2*a.Length + chunkCount(a)*sha256.Size
		if need > math.MaxUint64-add {
			return 0, errors.New("receiver: stage size exceeds the disk size range")
		}
		need += add
	}
	return need, nil
}

func (r *Receiver) publishStage(ctx context.Context, p *stagePlan, dir, name string, data []byte) error {
	if p.room != nil {
		if err := p.room(ctx, uint64(len(data))); err != nil {
			return err
		}
	}
	return publishVerified(ctx, r.cfg.Backend, dir, name, data, p.fail)
}

// Check the pointer before any copy can change its anchor. No free-space
// call belongs between the first anchor and the pointer, or under r.mu.
func (p *stagePlan) checkPointerRoom(ctx context.Context) error {
	if p.room == nil {
		return nil
	}
	raw, err := encodePointer(p.d, p.basis)
	if err != nil {
		return err
	}
	return p.room(ctx, uint64(len(raw)))
}
