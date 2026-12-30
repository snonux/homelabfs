package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The published closure checkpoint on this node's own disk (task 4m5): read whole before A writes
// a policy that names it, and as a source for a stage on the same disk. An artifact can have a GiB
// and a guest has two, so both go through the files in pieces of 4 MiB and keep no artifact.
// Requests of other nodes are served in the same way (stage_shelf.go).

// wholeStored reads every byte of the checkpoint at, which CURRENT named. Then it reads CURRENT and
// the manifest once more, since the files of one that was replaced meanwhile can go. false: it was
// replaced.
func wholeStored(ctx context.Context, b segment.Backend, a record.NormalAuthority, at closurestore.Checkpoint) (bool, error) {
	bad := receiver.CheckFiles(ctx, b, at.Manifest, func(ref record.ArtifactRef) string { return storeFile(a, "artifact", ref.SHA256) })
	now, still, err := closurestore.ReadCurrentManifest(ctx, b, a.Cluster, a.Closure)
	same := still && now.Digest == at.Digest
	if err != nil || same && bad != nil {
		return false, errors.Join(bad, err)
	}
	return same, nil
}

// localStage is a source of the checkpoint that this node's own disk has: the one of its store, else
// the installed one. It checks each piece when it is asked for.
type localStage struct {
	disk segment.Backend
	*heldStage
}

func (h localStage) Fetch(ctx context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	c, err := h.piece(ctx, h.disk, req, func() bool { return true })
	if err != nil {
		return nil, err
	}
	return []receiver.StageChunk{c}, nil
}

// localSource is the localStage of this disk, nil if it has no checkpoint.
func localSource(ctx context.Context, b segment.Backend, a record.NormalAuthority) (receiver.StageSource, error) {
	h, err := selectedStage(ctx, b, a)
	if err != nil || h == nil {
		return nil, err
	}
	return localStage{b, h}, nil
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
