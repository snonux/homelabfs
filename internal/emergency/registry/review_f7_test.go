package registry

import (
	"context"
	"errors"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/vfs"
)

type f7Disk struct {
	*vfs.Simulator
	path    string
	failure error
}

func (d *f7Disk) SyncDir(ctx context.Context, path string) error {
	if path == d.path && d.failure != nil {
		return d.failure
	}
	return d.Simulator.SyncDir(ctx, path)
}

func TestReviewF7ReusedObjectNeedsSyncedName(t *testing.T) {
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	d := &f7Disk{Simulator: disk, path: objectsDir, failure: errors.New("object name sync refused")}
	s := NewVFSStore(d)
	ctx := t.Context()
	data, err := em.EncodeObject(em.KindExitCommitted, []byte("object"))
	if err != nil {
		t.Fatal(err)
	}
	ref := mustRef(t, data)
	for i := range 2 {
		if err := s.CreateObject(ctx, ref, data); !errors.Is(err, d.failure) {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	d.failure = nil
	if err := s.CreateObject(ctx, ref, data); err != nil {
		t.Fatal(err)
	}
}
