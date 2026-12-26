package registry

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func TestRegistrySyncsExistingParents(t *testing.T) {
	vfstest.CheckParents(t, objectsDir, func(d vfstest.Disk) error {
		return NewVFSStore(d).ensureObjectsDir(t.Context())
	})
}

type syncErrorDisk struct {
	vfs.FS
	fail error
}

type syncErrorFile struct {
	vfs.File
	fail error
}

func (d *syncErrorDisk) Open(ctx context.Context, path string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.FS.Open(ctx, path, flags, mode)
	if err != nil || d.fail == nil {
		return f, err
	}
	return syncErrorFile{f, d.fail}, nil
}

func (f syncErrorFile) Sync(context.Context) error { return f.fail }

func TestCreateObjectRetriesFailedFileSync(t *testing.T) {
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	d := &syncErrorDisk{disk, errors.New("object sync failed")}
	s := NewVFSStore(d)
	data, err := em.EncodeObject(em.KindExitCommitted, []byte("first object"))
	if err != nil {
		t.Fatal(err)
	}
	ref := mustRef(t, data)
	for i := range 2 {
		if err := s.CreateObject(t.Context(), ref, data); !errors.Is(err, d.fail) {
			t.Fatalf("file sync attempt %d: %v", i+1, err)
		}
	}
	d.fail = nil
	if err := s.CreateObject(t.Context(), ref, data); err != nil {
		t.Fatal(err)
	}
}
