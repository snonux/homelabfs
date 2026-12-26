package fsservice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// syncsSeen counts the syncs of objects in a workspace, by name. A payload counts only by the handle that
// can write to it: the committer syncs payloads too, through one that only reads.
type syncsSeen struct {
	mu   sync.Mutex
	seen map[string]int
}

func (s *syncsSeen) did(name string, err error) error {
	if err == nil && ofObjects(name) {
		s.mu.Lock()
		s.seen[name]++
		s.mu.Unlock()
	}
	return err
}

type syncCountedRoot struct {
	*vfs.OS
	s *syncsSeen
}

func (r syncCountedRoot) SyncDir(ctx context.Context, name string) error {
	return r.s.did(name, r.OS.SyncDir(ctx, name))
}

func (r syncCountedRoot) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := r.OS.Open(ctx, name, flag, perm)
	if err != nil || filepath.Base(name) == "payload" && flag&os.O_RDWR == 0 {
		return f, err
	}
	return syncCountedFile{f, r.s, name}, nil
}

type syncCountedFile struct {
	vfs.File
	s    *syncsSeen
	name string
}

func (f syncCountedFile) Sync(ctx context.Context) error { return f.s.did(f.name, f.File.Sync(ctx)) }

// syncsOf is what making these objects syncs: for each the directory of all, its group, itself after the
// identity, after that was read back or written, and after the payload; and both files.
func syncsOf(files []fsapi.ObjectID, root ...fsapi.ObjectID) map[string]int {
	want := map[string]int{}
	add := func(id fsapi.ObjectID, itself int) string {
		group := "objects/" + id.Allocation.String()[:2]
		dir := group + "/" + id.Allocation.String()
		want["objects"]++
		want[group]++
		want[dir] += itself
		want[dir+"/identity.json"]++
		return dir
	}
	for _, id := range files {
		want[add(id, 3)+"/payload"]++
	}
	for _, id := range root {
		add(id, 2)
	}
	return want
}

// TestAStartWithReuseSyncsEachObject: what a start with Reuse writes is what the next one opens, so it
// makes each sync of each object: in a new workspace, in one that replaces a refused one, and for
// the objects that the redo of a kept one makes. That is so with Trim and without. A
// start without Reuse makes none but for the root (TestAStartWithoutReuseSyncsNoObject).
func TestAStartWithReuseSyncsEachObject(t *testing.T) {
	for _, trim := range []bool{false, true} {
		for _, kind := range []string{"new", "redo", "refused"} {
			t.Run(fmt.Sprintf("%s, trim %v", kind, trim), func(t *testing.T) {
				f := setup(t, "os")
				s := said{map[string][]byte{}, map[string]fsapi.ObjectID{}}
				want := f.beforeReuse(s, kind)
				f.c.Storage.Trim = trim
				count := &syncsSeen{seen: map[string]int{}}
				counted := func(w Workspace) Workspace {
					w.Data = syncCountedRoot{w.Data.(*vfs.OS), count}
					return w
				}
				f.c.FreshWorkspace = func(context.Context) (Workspace, error) {
					f.counter++
					return counted(Workspace{ID: uid(f.counter), Data: f.fresh(), Journal: f.fresh(), Progress: f.fresh()}), nil
				}
				f.c.Workspace = counted(f.c.Workspace)
				f.start()
				count.mu.Lock()
				seen := maps.Clone(count.seen)
				count.mu.Unlock()
				if r := f.service.Reuse(); r.Reused != (kind == "redo") || (r.Fallbacks > 0) != (kind == "refused") {
					t.Fatalf("not the start that was meant: %+v", r)
				}
				if !maps.Equal(seen, want) {
					t.Errorf("synced\n%v, want\n%v", seen, want)
				}
				f.c.Workspace.ID = f.service.config.Workspace.ID
				f.has(s)
			})
		}
	}
}

// TestAStartWithoutReuseSyncsNoObject: its workspace is built from the journal, which is durable, and no
// start opens it again. What a command makes after that is synced as ever, with all above it.
func TestAStartWithoutReuseSyncsNoObject(t *testing.T) {
	f := setup(t, "os")
	s := said{map[string][]byte{}, map[string]fsapi.ObjectID{}}
	f.start()
	for _, name := range []string{"a", "b"} {
		if !f.put(s, name, bytes.Repeat([]byte{7}, 1000)) {
			t.Fatal(name)
		}
	}
	f.closed()
	f.workspace()
	count := &syncsSeen{seen: map[string]int{}}
	f.c.Workspace.Data = syncCountedRoot{f.c.Workspace.Data.(*vfs.OS), count}
	seen := func(want map[string]int) {
		t.Helper()
		count.mu.Lock()
		defer count.mu.Unlock()
		if !maps.Equal(count.seen, want) {
			t.Errorf("synced\n%v, want\n%v", count.seen, want)
		}
		clear(count.seen)
	}
	f.start()
	seen(syncsOf(nil, f.c.Storage.Root))
	f.has(s)
	if !f.put(s, "c", []byte("one")) {
		t.Fatal("c")
	}
	seen(syncsOf([]fsapi.ObjectID{s.objects["c"]}))
	f.closed()
}

// beforeReuse makes the volume whose next start is of this kind, and says what that one is to sync.
func (f *fixture) beforeReuse(s said, kind string) (want map[string]int) {
	f.t.Helper()
	f.c.Logf = func(string, ...any) {}
	put := func(name string) fsapi.ObjectID {
		if !f.put(s, name, bytes.Repeat([]byte{7}, 1000)) {
			f.t.Fatal(name)
		}
		return s.objects[name]
	}
	f.start()
	made := []fsapi.ObjectID{put("a"), put("b")}
	f.closed()
	f.workspace()
	f.c.Storage.Reuse = true
	if kind == "new" {
		return syncsOf(made, f.c.Storage.Root)
	}
	f.start() // the workspace of this one is kept
	c := put("c")
	if kind == "redo" { // it ends as by a kill: c is in the journal, and no record has it
		if err := errors.Join(f.service.writer.Close(), f.service.applied.Store.Abandon()); err != nil {
			f.t.Fatal(err)
		}
		f.service = nil
		want = syncsOf([]fsapi.ObjectID{c})
	} else {
		f.closed()
		f.damageIndex()
		want = syncsOf(append(made, c), f.c.Storage.Root)
	}
	f.counter++
	f.c.Workspace.ID = uid(f.counter)
	return want
}

// damageIndex makes the kept store one that a start refuses.
func (f *fixture) damageIndex() {
	f.t.Helper()
	name := filepath.Join(f.c.Workspace.Data.(interface{ HostPath() string }).HostPath(), "index.db")
	if err := os.Truncate(name, 4096); err != nil {
		f.t.Fatal(err)
	}
}

var _ storage.Filesystem = syncCountedRoot{}
