package fsservice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The crash tests of a whole start whose replay syncs no object (docs/spec/Durability/06-old-workspaces.md,
// "What a volume opens from"; task 6m5, point 4). With lazy the roots of the workspace leave out every
// sync of an object until it serves, those of the root of the volume too.

var errPower = errors.New("the power is off")

// power goes off after a number of changes and syncs over the roots of a service.
type power struct {
	mu   sync.Mutex
	left int  // -1: never
	lazy bool // the syncs of objects are left out
}

func (p *power) do(change func() error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.left == 0 {
		return errPower
	}
	if err := change(); err != nil {
		return err
	}
	if p.left > 0 {
		p.left--
	}
	if p.left == 0 {
		return errPower
	}
	return nil
}

// skips says whether this sync is one of an object that the start leaves out.
func (p *power) skips(workspace bool, name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.left != 0 && p.lazy && workspace && ofObjects(name)
}

func ofObjects(name string) bool { return name == "objects" || strings.HasPrefix(name, "objects/") }

type powerFS struct {
	*vfs.Simulator
	p         *power
	workspace bool
}

func (f powerFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (file vfs.File, err error) {
	open := func() (err error) { file, err = f.Simulator.Open(ctx, name, flag, perm); return err }
	if flag&os.O_CREATE != 0 {
		err = f.p.do(open)
	} else {
		err = open()
	}
	if err != nil {
		return nil, err
	}
	return powerFile{file, f, name}, nil
}
func (f powerFS) Rename(ctx context.Context, a, b string) error {
	return f.p.do(func() error { return f.Simulator.Rename(ctx, a, b) })
}
func (f powerFS) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	return f.p.do(func() error { return f.Simulator.Mkdir(ctx, name, perm) })
}
func (f powerFS) Unlink(ctx context.Context, name string) error {
	return f.p.do(func() error { return f.Simulator.Unlink(ctx, name) })
}
func (f powerFS) SyncDir(ctx context.Context, name string) error {
	if f.p.skips(f.workspace, name) {
		return nil
	}
	return f.p.do(func() error { return f.Simulator.SyncDir(ctx, name) })
}

type powerFile struct {
	vfs.File
	in   powerFS
	name string
}

func (f powerFile) WriteAt(ctx context.Context, b []byte, off int64) (n int, err error) {
	err = f.in.p.do(func() (err error) { n, err = f.File.WriteAt(ctx, b, off); return err })
	return n, err
}
func (f powerFile) Truncate(ctx context.Context, size int64) error {
	return f.in.p.do(func() error { return f.File.Truncate(ctx, size) })
}
func (f powerFile) Sync(ctx context.Context) error {
	if f.in.p.skips(f.in.workspace, f.name) {
		return nil
	}
	return f.in.p.do(func() error { return f.File.Sync(ctx) })
}
func (f powerFile) DataSync(ctx context.Context) error { return f.Sync(ctx) }

// powered puts the service's roots behind p and gives them back bare.
func (f *fixture) powered(p *power) (back func()) {
	bare := f.c
	w := &f.c.Workspace
	for _, r := range []struct {
		root *storage.Filesystem
		of   bool
	}{{&f.c.Source, false}, {&f.c.Reservations, false}, {&w.Data, true}, {&w.Journal, true}, {&w.Progress, true}} {
		*r.root = powerFS{(*r.root).(*vfs.Simulator), p, r.of}
	}
	return func() { f.c = bare }
}

// said is what the volume has acknowledged: the names, their bytes and their objects.
type said struct {
	bytes   map[string][]byte
	objects map[string]fsapi.ObjectID
}

// put makes a file and writes to it, and says which of both was acknowledged.
func (f *fixture) put(s said, name string, data []byte) bool {
	f.t.Helper()
	r, ok := f.attempt(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: name, Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	if !ok {
		return false
	}
	s.bytes[name], s.objects[name] = nil, r.Attr.Object
	if _, ok = f.attempt(fsapi.Command{Operation: fsapi.Write, Handle: r.Handle, Generation: f.c.Workspace.ID, Data: data}); ok {
		s.bytes[name] = data
	}
	return ok
}

func (f *fixture) attempt(c fsapi.Command) (fsapi.Result, bool) {
	f.t.Helper()
	c.Mount = f.c.Storage.Volume
	r := fsapi.NewRequest(fsapi.Cred{UID: 1000, GID: 1001, Groups: []uint32{200, 300}})
	if err := f.service.Dispatch(f.t.Context(), r, c); err != nil {
		return fsapi.Result{}, false
	}
	result, err := r.Completion().Wait(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	return result, result.Code == fsapi.OK
}

// has asks the volume for all that was acknowledged. A file whose write was not may have its bytes too.
func (f *fixture) has(s said) {
	f.t.Helper()
	for name, want := range s.bytes {
		o := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: name})
		if o.Attr.Object != s.objects[name] {
			f.t.Fatalf("%s is another object", name)
		}
		h := f.ok(fsapi.Command{Operation: fsapi.Open, Object: o.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}})
		have := f.ok(fsapi.Command{Operation: fsapi.Read, Handle: h.Handle, Size: 4096}).Data
		if want != nil && !bytes.Equal(have, want) {
			f.t.Fatalf("%s has %d bytes, want %d", name, len(have), len(want))
		}
	}
}

// directories are the allocations that have a directory in data: what question 6 of the removal of old
// workspaces sees (storage.Allocations).
func directories(t *testing.T, data storage.Filesystem) (have []fsapi.UUID) {
	t.Helper()
	if err := storage.Allocations(t.Context(), data.(vfs.Discovery), func(id fsapi.UUID) error { have = append(have, id); return nil }); err != nil {
		t.Fatal(err)
	}
	return have
}

// TestPowerCutAtEachChangeOfAStart cuts the power after each change and each sync of a start and of
// the commands after it, in the journal, the reservations and the workspace. What was not synced is
// lost, kept, torn or mixed. The next start has every acknowledged byte, and each file that a command
// made is still seen in the workspace that was cut, so a removal could not take it for one that knows
// nothing new. Those of the replay need not be seen: the index says them, which the daemon syncs before
// LAST (internal/daemoncli, TestAPowerCutAfterLASTLeavesTheIndex).
func TestPowerCutAtEachChangeOfAStart(t *testing.T) {
	var modes []vfs.Config
	for _, data := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
		for _, names := range []vfs.LossMode{vfs.Lose, vfs.Keep} {
			modes = append(modes, vfs.Config{DataLoss: data, NamespaceLoss: names})
		}
	}
	for _, lazy := range []bool{false, true} {
		for i, mode := range modes {
			t.Run(fmt.Sprintf("syncs left out %v, data %d, names %d", lazy, mode.DataLoss, mode.NamespaceLoss), func(t *testing.T) {
				t.Parallel()
				starts, serving, unseen := 0, 0, 0
				for n, over := 1+i%powerStep, false; !over; n += powerStep {
					c := cutStart{t: t, mode: mode, lazy: lazy, n: n}
					c.run()
					if over = c.over; c.served {
						serving++
					} else {
						starts++
					}
					unseen += c.unseen
				}
				t.Logf("%d cuts in the start, %d after it; %d old files not seen", starts, serving, unseen)
				if starts < 20/powerStep || serving < 10/powerStep || (unseen > 0) != (mode.NamespaceLoss == vfs.Lose) {
					t.Fatal("not what this test is for")
				}
			})
		}
	}
}

// cutStart is a volume with three files whose next start, or what follows it, loses the power.
type cutStart struct {
	t    *testing.T
	mode vfs.Config
	lazy bool
	n    int // the change at which the power goes

	served, over bool // the start ended; the commands after it did too
	unseen       int  // files of before that the workspace of a start that ended does not show
}

func (c *cutStart) run() {
	c.mode.Seed = uint64(c.n)
	// A torn last frame of the journal is refused until repair-tail (docs/design/Torn-tail-repair.md
	// and its own tests), so the journal loses or keeps it, and only the workspace is torn.
	f := setupMode(c.t, "sim", vfs.Config{Seed: c.mode.Seed, DataLoss: c.mode.DataLoss % 2, NamespaceLoss: c.mode.NamespaceLoss})
	s := said{map[string][]byte{}, map[string]fsapi.ObjectID{}}
	f.start()
	for i := range 3 {
		if !f.put(s, fmt.Sprint("old", i), bytes.Repeat([]byte{byte(i + 1)}, 700)) {
			c.t.Fatal("no power cut yet")
		}
	}
	f.closed()
	before := maps.Clone(s.objects)
	f.simConfig = c.mode
	f.workspace()
	c.cut(f, s)
	for _, r := range f.roots {
		r.(*vfs.Simulator).Crash()
	}
	seen := directories(c.t, f.c.Workspace.Data)
	for name, id := range s.objects {
		_, old := before[name]
		switch shown := slices.Contains(seen, id.Allocation); {
		case !shown && !old:
			c.t.Fatalf("cut %d: %s was acknowledged, and the workspace does not show it", c.n, name)
		case !shown && c.served:
			c.unseen++
		}
	}
	f.workspace()
	f.start()
	f.has(s)
	f.closed()
}

// cut starts the service and sends it commands until the power goes.
func (c *cutStart) cut(f *fixture, s said) {
	p := &power{left: c.n, lazy: c.lazy}
	defer f.powered(p)()
	service, err := New(c.t.Context(), f.c)
	if err != nil {
		if !errors.Is(err, errPower) {
			c.t.Fatalf("cut %d: %v", c.n, err)
		}
		return
	}
	f.service, c.served = service, true
	p.mu.Lock()
	p.lazy = false
	p.mu.Unlock()
	c.over = f.put(s, "new0", []byte("one")) && f.put(s, "new1", bytes.Repeat([]byte{9}, 900))
	_ = f.service.Close() // the power is off: an error, or it comes too late
	f.service = nil
}

func (f *fixture) closed() {
	f.t.Helper()
	if err := f.service.Close(); err != nil {
		f.t.Fatal(err)
	}
	f.service = nil
}
