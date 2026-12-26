package normalnode

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"os"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Holders of a published closure checkpoint (task 4m5). A serves from its
// store; a replica that installed D serves from its gated root.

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
	arts, err := storeArtifacts(ctx, b, dir, m)
	if err != nil {
		return nil, m, err
	}
	h, err := receiver.NewStageHolder(manifest, arts)
	return h, m, err
}

func storeArtifacts(ctx context.Context, b segment.Backend, dir string, m record.ClosureCheckpoint) (map[string][]byte, error) {
	out := map[string][]byte{}
	refs := append([]record.ArtifactRef{m.Baseline}, archiveArts(m)...)
	for _, ref := range refs {
		if _, ok := out[ref.Name]; ok {
			continue
		}
		data, err := readDiskFile(ctx, b, dir+"/artifact-"+hex.EncodeToString(ref.SHA256[:]), int64(ref.Length))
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
	arts, err := gatedArtifacts(ctx, b, root, m)
	if err != nil {
		return nil, m, err
	}
	h, err := receiver.NewStageHolder(manifest, arts)
	return h, m, err
}

func gatedArtifacts(ctx context.Context, b segment.Backend, dir string, m record.ClosureCheckpoint) (map[string][]byte, error) {
	out := map[string][]byte{}
	refs := append([]record.ArtifactRef{m.Baseline}, archiveArts(m)...)
	for _, ref := range refs {
		if _, ok := out[ref.Name]; ok {
			continue
		}
		data, err := readDiskFile(ctx, b, dir+"/"+ref.Name, int64(ref.Length))
		if err != nil {
			return nil, err
		}
		out[ref.Name] = data
	}
	return out, nil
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

func readDiskFile(ctx context.Context, b segment.Backend, name string, limit int64) (_ []byte, retErr error) {
	f, err := b.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = joinClose(retErr, f.Close()) }()
	st, ok := f.(vfs.Statter)
	if !ok {
		return nil, fmt.Errorf("normalnode: a disk file needs descriptor metadata")
	}
	info, err := st.Stat(ctx)
	if err != nil {
		return nil, err
	}
	if info.Size > limit {
		return nil, fmt.Errorf("normalnode: %s is larger than %d", name, limit)
	}
	data := make([]byte, info.Size)
	if n, err := f.ReadAt(ctx, data, 0); err != nil && (err != io.EOF || n != len(data)) {
		return nil, err
	}
	return data, nil
}

func joinClose(err, closeErr error) error {
	if err != nil {
		return err
	}
	return closeErr
}
