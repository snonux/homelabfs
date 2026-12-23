package fsservice

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task oc5: which path calls of vfs.OS one durable 4 KiB write makes, from
// where, and their share of its time.

// pathCall is one kind of path call: its operation, the number of path
// components it walks and the function that made it.
type pathCall struct {
	op     string
	depth  int
	caller string
}

// opens is the number of directory and file opens vfs.OS makes for the call:
// checkPath looks each component up from the root, so the k-th costs k-1
// directory opens; then the last lookup and, for Open, the open itself walk
// the whole name again. It is computed, not counted; strace counted the same
// 110 opens per write+commit on Linux.
func (c pathCall) opens() int {
	n := c.depth*(c.depth-1)/2 + c.depth - 1
	if c.op == "Open" {
		n += c.depth
	}
	return n
}

// singleWalkOpens is the same with one walk that looks each component up in
// its already opened parent.
func (c pathCall) singleWalkOpens() int {
	if c.op == "Open" {
		return c.depth
	}
	return c.depth - 1
}

type pathCost struct {
	calls int
	time  time.Duration
}

// pathMeter collects the calls of every root of one service. Background
// goroutines call it too, hence the lock.
type pathMeter struct {
	mu    sync.Mutex
	paths map[pathCall]pathCost
	syncs pathCost
}

func (m *pathMeter) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.paths, m.syncs = map[pathCall]pathCost{}, pathCost{}
}

func (m *pathMeter) path(op, name string, took time.Duration) {
	pc := make([]uintptr, 1)
	runtime.Callers(3, pc) // skip Callers, path and the meteredFS method
	frame, _ := runtime.CallersFrames(pc).Next()
	c := pathCall{op: op, depth: strings.Count(name, "/") + 1, caller: frame.Function[strings.LastIndex(frame.Function, "/")+1:]}
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.paths[c]
	m.paths[c] = pathCost{old.calls + 1, old.time + took}
}

func (m *pathMeter) sync(took time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.syncs = pathCost{m.syncs.calls + 1, m.syncs.time + took}
}

// meteredFS times every path call and the file syncs. A small write makes only
// Open and Stat; the others are here so that a new one is seen (6d5).
type meteredFS struct {
	storage.Filesystem
	m *pathMeter
}

func (f meteredFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	start := time.Now()
	file, err := f.Filesystem.Open(ctx, name, flag, perm)
	f.m.path("Open", name, time.Since(start))
	if err != nil {
		return nil, err
	}
	return meteredFile{file, f.m}, nil
}

func (f meteredFS) Stat(ctx context.Context, name string) (vfs.Info, error) {
	start := time.Now()
	info, err := f.Filesystem.Stat(ctx, name)
	f.m.path("Stat", name, time.Since(start))
	return info, err
}

func (f meteredFS) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	start := time.Now()
	dir, err := f.Filesystem.OpenDir(ctx, name)
	f.m.path("OpenDir", name, time.Since(start))
	return dir, err
}

// Rename walks two names; it is counted with its new one.
func (f meteredFS) Rename(ctx context.Context, from, to string) error {
	start := time.Now()
	err := f.Filesystem.Rename(ctx, from, to)
	f.m.path("Rename", to, time.Since(start))
	return err
}

func (f meteredFS) Unlink(ctx context.Context, name string) error {
	start := time.Now()
	err := f.Filesystem.Unlink(ctx, name)
	f.m.path("Unlink", name, time.Since(start))
	return err
}

func (f meteredFS) Rmdir(ctx context.Context, name string) error {
	start := time.Now()
	err := f.Filesystem.Rmdir(ctx, name)
	f.m.path("Rmdir", name, time.Since(start))
	return err
}

func (f meteredFS) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	start := time.Now()
	err := f.Filesystem.Mkdir(ctx, name, perm)
	f.m.path("Mkdir", name, time.Since(start))
	return err
}

func (f meteredFS) SyncDir(ctx context.Context, name string) error {
	start := time.Now()
	err := f.Filesystem.SyncDir(ctx, name)
	f.m.path("SyncDir", name, time.Since(start))
	return err
}

// HostPath keeps the real bbolt index of the OS backend.
func (f meteredFS) HostPath() string {
	if h, ok := f.Filesystem.(interface{ HostPath() string }); ok {
		return h.HostPath()
	}
	return ""
}

type meteredFile struct {
	vfs.File
	m *pathMeter
}

func (f meteredFile) Sync(ctx context.Context) error {
	start := time.Now()
	err := f.File.Sync(ctx)
	f.m.sync(time.Since(start))
	return err
}

func (f meteredFile) DataSync(ctx context.Context) error {
	start := time.Now()
	err := f.File.DataSync(ctx)
	f.m.sync(time.Since(start))
	return err
}

func (f meteredFile) Stat(ctx context.Context) (vfs.Info, error) {
	s, ok := f.File.(vfs.Statter)
	if !ok {
		return vfs.Info{}, fsapi.Unsupported
	}
	return s.Stat(ctx)
}

func newMetered(t *testing.T) (*scaling, *pathMeter) {
	m := &pathMeter{}
	m.reset()
	s := newScalingWith(t, func(c *Config) {
		for _, root := range []*storage.Filesystem{&c.Source, &c.Reservations, &c.Workspace.Data, &c.Workspace.Journal, &c.Workspace.Progress} {
			*root = meteredFS{*root, m}
		}
	})
	s.setTarget(64 << 10)
	s.writeCommit() // the first unit after setup may finish setup work
	return s, m
}

// TestSmallWritePathCalls pins the path calls of one 4 KiB write plus commit:
// every one is made by the journal cursor or by the store, under the
// service lock. A path call added to a small write fails here, so its cost is
// noticed (docs/spec/Local-io.md, "Cost of the path walk").
func TestSmallWritePathCalls(t *testing.T) {
	s, m := newMetered(t)
	m.reset()
	s.writeCommit()
	want := map[pathCall]int{
		{"Stat", 7, "segment.(*Cursor).extend"}:      1,
		{"Open", 7, "segment.(*Cursor).scanSegment"}: 1,
		{"Stat", 7, "segment.(*Cursor).scanSegment"}: 1,
		{"Stat", 4, "storage.(*Store).checkPrivate"}: 1,
		{"Stat", 1, "storage.(*Store).checkPrivate"}: 1,
		{"Open", 4, "storage.(*Store).applyPayload"}: 1,
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	got := map[pathCall]int{}
	for c, cost := range m.paths {
		got[c] = cost.calls
	}
	if !maps.Equal(got, want) {
		t.Fatalf("path calls of one write+commit:\n got %v\nwant %v", got, want)
	}
}

// 6d5, N12 of batch review 8: the meter sees every call of the interface that
// takes a path, so TestSmallWritePathCalls fails for a new one of any kind.
func TestMeterSeesEveryPathCall(t *testing.T) {
	root, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	m := &pathMeter{}
	m.reset()
	var f storage.Filesystem = meteredFS{root, m}
	name := reflect.TypeFor[string]()
	want := map[string]bool{}
	for i := range reflect.TypeFor[storage.Filesystem]().NumMethod() {
		method := reflect.TypeFor[storage.Filesystem]().Method(i)
		args := []reflect.Value{reflect.ValueOf(t.Context())}
		for j := 1; j < method.Type.NumIn(); j++ {
			if method.Type.In(j) == name {
				args = append(args, reflect.ValueOf("absent"))
				want[method.Name] = true
			} else {
				args = append(args, reflect.Zero(method.Type.In(j)))
			}
		}
		reflect.ValueOf(f).MethodByName(method.Name).Call(args)
	}
	got := map[string]bool{}
	for c := range m.paths {
		got[c.op] = true
	}
	if len(want) < 8 || !maps.Equal(got, want) {
		t.Fatalf("the meter saw %v of %v", got, want)
	}
}

// TestOpenWalkMeasure prints the time of the path calls and of the syncs in
// 4 KiB durable writes. It runs only with HFS_OC5_MEASURE=1 and works in
// TMPDIR, so TMPDIR on a ZFS dataset measures ZFS.
func TestOpenWalkMeasure(t *testing.T) {
	if os.Getenv("HFS_OC5_MEASURE") != "1" {
		t.Skip("measurement only: set HFS_OC5_MEASURE=1")
	}
	const writes = 500
	s, m := newMetered(t)
	for round := range 3 {
		m.reset()
		start := time.Now()
		for range writes {
			s.writeCommit()
		}
		m.report(t, round, writes, time.Since(start))
	}
}

func (m *pathMeter) report(t *testing.T, round, writes int, total time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	per := func(d time.Duration) string {
		return fmt.Sprintf("%.1f us (%.1f%%)", float64(d.Nanoseconds())/float64(writes)/1e3, 100*float64(d)/float64(total))
	}
	calls := slices.SortedFunc(maps.Keys(m.paths), func(a, b pathCall) int { return cmp.Compare(m.paths[b].time, m.paths[a].time) })
	var took time.Duration
	var opens, single int
	for _, c := range calls {
		cost := m.paths[c]
		took, opens, single = took+cost.time, opens+cost.calls*c.opens(), single+cost.calls*c.singleWalkOpens()
		t.Logf("  %s depth %d by %-32s %5.2f calls, %6.1f opens, %s", c.op, c.depth, c.caller, float64(cost.calls)/float64(writes), float64(cost.calls*c.opens())/float64(writes), per(cost.time))
	}
	t.Logf("round %d, per write: total %s; path calls %s, %.1f opens (single walk: %.1f); %.2f syncs %s", round, per(total), per(took),
		float64(opens)/float64(writes), float64(single)/float64(writes), float64(m.syncs.calls)/float64(writes), per(m.syncs.time))
}
