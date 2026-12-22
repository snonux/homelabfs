package fsservice

import (
	"context"
	"io/fs"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// dirtySource tracks which journal files hold a write no sync has covered
// yet (a power cut could lose it).
type dirtySource struct {
	storage.Filesystem
	mu    sync.Mutex
	dirty map[string]bool
}

func (d *dirtySource) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := d.Filesystem.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &dirtyFile{File: f, d: d, name: name}, nil
}

func (d *dirtySource) mark(name string, dirty bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if dirty {
		d.dirty[name] = true
	} else {
		delete(d.dirty, name)
	}
}

func (d *dirtySource) unsynced() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for n := range d.dirty {
		out = append(out, n)
	}
	return out
}

type dirtyFile struct {
	vfs.File
	d    *dirtySource
	name string
}

func (f *dirtyFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	f.d.mark(f.name, true)
	return f.File.WriteAt(ctx, p, off)
}

func (f *dirtyFile) Truncate(ctx context.Context, size int64) error {
	f.d.mark(f.name, true)
	return f.File.Truncate(ctx, size)
}

func (f *dirtyFile) Sync(ctx context.Context) error {
	err := f.File.Sync(ctx)
	if err == nil {
		f.d.mark(f.name, false)
	}
	return err
}

func (f *dirtyFile) DataSync(ctx context.Context) error {
	err := f.File.DataSync(ctx)
	if err == nil {
		f.d.mark(f.name, false)
	}
	return err
}

// TestApplyAfterDurable pins the precondition of storage step S6b (m65,
// docs/design/Storage-core-S6b-plan/01-scope-rule-l0.md section 0): the
// service applies a frame only after it is durable (design W2 before W4
// and W6). At every apply boundary no journal file may hold a write that
// no sync has covered; a Truncate and a Reclaim are therefore suffix ops
// whenever a kill leaves them half done (Lemma 2).
func TestApplyAfterDurable(t *testing.T) {
	f := setup(t, "sim")
	src := &dirtySource{Filesystem: f.c.Source, dirty: map[string]bool{}}
	f.c.Source = src
	var mu sync.Mutex
	applies, bad := 0, []string(nil)
	f.c.Apply.Hook = func(_ context.Context, b apply.Boundary) error {
		if b != apply.BeforeApply && b != apply.AfterApply {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		applies++
		bad = append(bad, src.unsynced()...)
		return nil
	}
	f.start()
	root := f.c.Storage.Root
	file := f.create(root, "a")
	for i := range 20 {
		f.ok(fsapi.Command{Operation: fsapi.Write, Handle: file.Handle, Offset: int64(i * 100), Data: []byte("payload of the pin")})
	}
	f.ok(fsapi.Command{Operation: fsapi.Truncate, Object: file.Attr.Object, Size: 50})
	mu.Lock()
	defer mu.Unlock()
	if applies < 22 {
		t.Fatalf("%d apply boundaries reached", applies)
	}
	if len(bad) != 0 {
		t.Fatalf("a frame was applied while journal files held unsynced writes: %v", bad)
	}
}
