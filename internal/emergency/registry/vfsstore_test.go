package registry

import (
	"context"
	"errors"
	"io/fs"
	"sync"
	"syscall"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/vfs"
)

// emfileFS passes the first armed Open through and fails the next two with
// EMFILE, as a transient descriptor shortage would.
type emfileFS struct {
	vfs.FS
	mu    sync.Mutex
	armed bool
	opens int
}

func (f *emfileFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f.mu.Lock()
	if f.armed {
		f.opens++
		if f.opens == 2 || f.opens == 3 {
			f.mu.Unlock()
			return nil, &fs.PathError{Op: "open", Path: name, Err: syscall.EMFILE}
		}
	}
	f.mu.Unlock()
	return f.FS.Open(ctx, name, flag, perm)
}

// TestCreateObjectKeepsDurableObjectOnReadError: re-creating a stored object
// while the read-back fails transiently must return the error and leave the
// durable object in place (review h05 round 1, BLOCKING).
func TestCreateObjectKeepsDurableObjectOnReadError(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	fsys := &emfileFS{FS: sim}
	s := NewVFSStore(fsys)
	b, err := em.EncodeObject(em.KindExitCommitted, []byte("durable object"))
	if err != nil {
		t.Fatal(err)
	}
	ref := mustRef(t, b)
	if err := s.CreateObject(t.Context(), ref, b); err != nil {
		t.Fatal(err)
	}
	fsys.armed = true
	if err := s.CreateObject(t.Context(), ref, b); !errors.Is(err, syscall.EMFILE) {
		t.Fatalf("re-create under EMFILE: %v", err)
	}
	fsys.armed = false
	got, err := s.ReadObject(t.Context(), ref)
	if err != nil || string(got) != string(b) {
		t.Fatalf("durable object after a failed re-create: %v", err)
	}
	// A torn residue (other bytes read back under the name) is replaced.
	b2, err := em.EncodeObject(em.KindExitCommitted, []byte("second object"))
	if err != nil {
		t.Fatal(err)
	}
	ref2 := mustRef(t, b2)
	if err := s.writeExclusive(t.Context(), objectName(ref2), []byte("torn")); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateObject(t.Context(), ref2, b2); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ReadObject(t.Context(), ref2); err != nil || string(got) != string(b2) {
		t.Fatalf("torn residue not replaced: %v", err)
	}
}
