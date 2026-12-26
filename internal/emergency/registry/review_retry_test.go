package registry

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/vfs"
)

type retryDisk struct {
	vfs.FS
	failure error
}

type retryWrite struct {
	vfs.File
	failure error
}

func (d *retryDisk) Open(ctx context.Context, path string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.FS.Open(ctx, path, flags, mode)
	if err == nil && flags == os.O_WRONLY && d.failure != nil {
		return retryWrite{f, d.failure}, nil
	}
	return f, err
}

func (f retryWrite) Close() error {
	return errors.Join(f.File.Close(), f.failure)
}

// A matched object is reopened on the OS without truncating. A late write
// error at close still prevents a successful retry.
func TestConfirmF7RetryClose(t *testing.T) {
	ctx := t.Context()
	disk, err := vfs.NewOS(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	d := &retryDisk{FS: disk}
	s := NewVFSStore(d)
	data, err := em.EncodeObject(em.KindExitCommitted, []byte("existing object"))
	if err != nil {
		t.Fatal(err)
	}
	ref := mustRef(t, data)
	if err := s.CreateObject(ctx, ref, data); err != nil {
		t.Fatal(err)
	}
	d.failure = errors.New("late object close error")
	if err := s.CreateObject(ctx, ref, data); !errors.Is(err, d.failure) {
		t.Fatalf("reopened object: %v", err)
	}
	d.failure = nil
	if err := s.CreateObject(ctx, ref, data); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ReadObject(ctx, ref); err != nil || !bytes.Equal(data, got) {
		t.Fatalf("object changed on retry: %v", err)
	}
}
