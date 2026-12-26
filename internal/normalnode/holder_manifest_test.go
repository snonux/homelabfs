package normalnode

import (
	"bytes"
	"context"
	"io/fs"
	"path"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The pointer reader has already checked D. Return another valid manifest
// of the very same artifacts when the holder reads the manifest for transfer.
type changedManifest struct {
	segment.Backend
	replacement       []byte
	opens             int
	afterPointerCheck bool
}

func (d *changedManifest) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.Backend.Open(ctx, name, flags, mode)
	if err != nil || !strings.HasPrefix(path.Base(name), "manifest") {
		return f, err
	}
	d.opens++
	target := 2
	if d.afterPointerCheck {
		target = 3 // readPointer and InstalledManifest each validate a replica manifest
	}
	if d.opens != target {
		return f, nil
	}
	return rereadManifest{f, f.(vfs.Statter), bytes.NewReader(d.replacement)}, nil
}

type rereadManifest struct {
	vfs.File
	vfs.Statter
	replacement *bytes.Reader
}

func (f rereadManifest) ReadAt(_ context.Context, b []byte, off int64) (int, error) {
	return f.replacement.ReadAt(b, off)
}

func TestHolderServesOnlyPointedManifest(t *testing.T) {
	ctx := t.Context()
	w, b, own, stream, through := review4m5PinWorld(t, 5752)
	a := w.authority
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatal(err)
	}
	c := readyB(t, w, b, own)
	copyJournalsTo(t, w, c.round.receiver)
	requireResyncPolicy(t, c, stream, through)
	holder, m, err := storeHolder(ctx, w.disk, a)
	if err != nil || holder == nil {
		t.Fatal(err)
	}
	c.holders = []receiver.StageSource{holder}
	if err := driveReplicaResync(ctx, c); err != nil {
		t.Fatal(err)
	}
	m.Checkpoint[0] ^= 1
	other, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	for label, disk := range map[string]segment.Backend{"store": w.disk, "replica": own} {
		t.Run(label, func(t *testing.T) {
			h, _, err := localHolder(ctx, disk, a)
			if err != nil || h == nil {
				t.Fatalf("intact checkpoint: %v", err)
			}
			d := &changedManifest{Backend: disk, replacement: other}
			h, _, err = localHolder(ctx, d, a)
			if err == nil || h != nil || d.opens != 2 {
				t.Fatalf("changed checkpoint: opens %d, holder %T, err %v", d.opens, h, err)
			}
		})
	}
	t.Run("replica transfer", func(t *testing.T) {
		d := &changedManifest{Backend: own, replacement: other, afterPointerCheck: true}
		h, _, err := localHolder(ctx, d, a)
		if err == nil || h != nil || d.opens != 3 {
			t.Fatalf("changed checkpoint: opens %d, holder %T, err %v", d.opens, h, err)
		}
	})
}
