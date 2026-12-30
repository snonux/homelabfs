package normalnode

import (
	"context"
	"encoding/hex"
	"fmt"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Holders of a published closure checkpoint that have it whole in memory: an in-process source for
// tests. The daemon checks and serves files in pieces (replica_stage.go).

func storeHolder(ctx context.Context, b segment.Backend, a record.NormalAuthority) (*receiver.StageHolder, record.ClosureCheckpoint, error) {
	m, raw, err := closurestore.ReadCurrent(ctx, b, a.Cluster, a.Closure)
	if err != nil || raw == nil {
		return nil, m, err
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		return nil, m, err
	}
	dir := closurestore.Root + "/" + a.Cluster.String() + "/" + a.Closure.String()
	manifest, err := readDiskFile(ctx, b, dir+"/manifest-"+hex.EncodeToString(d[:]), record.MaxFrame)
	if err != nil {
		return nil, m, err
	}
	arts, err := readHolderFiles(ctx, b, m, raw, func(a record.ArtifactRef) string {
		return dir + "/artifact-" + hex.EncodeToString(a.SHA256[:])
	})
	if err != nil {
		return nil, m, err
	}
	h, err := pointedHolder(d, manifest, arts)
	if err != nil || m.Predecessor == nil {
		return h, m, err
	}
	// The store keeps the current checkpoint's predecessor, for a replica that
	// missed it. If it is gone or damaged, this checkpoint is whole all the
	// same and is served without it.
	if prev, err := readDiskFile(ctx, b, dir+"/manifest-"+hex.EncodeToString(m.Predecessor[:]), record.MaxFrame); err == nil {
		_ = h.KeepPredecessor(prev) // refuses other bytes and then keeps none
	}
	return h, m, nil
}

// CURRENT or the installed pointer already selected d. A second valid
// manifest may describe all the same artifacts under a different identity.
// Never offer its bytes or use its digest with the first manifest's cuts.
func pointedHolder(d record.Hash, manifest []byte, arts map[string][]byte) (*receiver.StageHolder, error) {
	h, err := receiver.NewStageHolder(manifest, arts)
	if err != nil {
		return nil, err
	}
	if h.Checkpoint() != d {
		return nil, fmt.Errorf("normalnode: holder manifest differs from selected checkpoint: %w", segment.ErrCorrupt)
	}
	return h, nil
}

func readHolderFiles(ctx context.Context, b segment.Backend, m record.ClosureCheckpoint, raw []byte, path func(record.ArtifactRef) string) (map[string][]byte, error) {
	refs, err := receiver.StageArtifacts(m, raw)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{m.Baseline.Name: raw}
	for _, ref := range refs[1:] {
		data, err := readDiskFile(ctx, b, path(ref), int64(ref.Length))
		if err != nil {
			return nil, err
		}
		out[ref.Name] = data
	}
	return out, nil
}

func archiveArts(m record.ClosureCheckpoint) []record.ArtifactRef {
	var out []record.ArtifactRef
	for _, a := range m.Archive {
		out = append(out, a.Artifact)
	}
	return out
}

func gatedHolder(ctx context.Context, b segment.Backend, a record.NormalAuthority) (*receiver.StageHolder, record.ClosureCheckpoint, error) {
	d, m, ok, err := receiver.InstalledManifest(ctx, b, a)
	if err != nil || !ok {
		return nil, m, err
	}
	dir := receiver.StageDirectory(a.Cluster, a.Volumes[0].Volume, a.Volumes[0].Generation, d)
	manifest, err := readDiskFile(ctx, b, dir+"/manifest", 64<<20)
	if err != nil {
		return nil, m, err
	}
	root := fmt.Sprintf("%s/root-%x", receiver.GatedDirectory(a.Cluster, a.Volumes[0].Volume, a.Volumes[0].Generation), d)
	raw, err := readDiskFile(ctx, b, root+"/"+m.Baseline.Name, int64(m.Baseline.Length))
	if err != nil {
		return nil, m, err
	}
	arts, err := readHolderFiles(ctx, b, m, raw, func(a record.ArtifactRef) string { return root + "/" + a.Name })
	if err != nil {
		return nil, m, err
	}
	h, err := pointedHolder(d, manifest, arts)
	return h, m, err
}

func localHolder(ctx context.Context, b segment.Backend, a record.NormalAuthority) (receiver.StageSource, record.ClosureCheckpoint, error) {
	h, m, err := storeHolder(ctx, b, a)
	if err != nil {
		return nil, m, err
	}
	if h != nil {
		return h, m, nil
	}
	h, m, err = gatedHolder(ctx, b, a)
	if err != nil || h == nil {
		return nil, m, err
	}
	return h, m, nil
}
