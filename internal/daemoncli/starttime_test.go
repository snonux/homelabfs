package daemoncli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/workstats"
)

// Task 6m5: where the time of a start goes. TestStartTime makes a volume like that of fl5's run on
// the pair, closes it, and starts it again as nfs-serve does with remove_old_workspaces. A root of
// this file sees each call on the journal and the workspace and so knows the phases. The steps are
// those of openLocalWith; nothing in the product is changed or added for it.
//
// Ordinary runs take 6 files. The measurement:
//
//	HFS_START_FILES=289,578 HFS_START_OUT=/tmp/start HFS_START_DIR=/POOL/scratch daemoncli.test -test.run '^TestStartTime$' -test.v
//
// HFS_START_OUT gets start-N.txt, start-N.json and cpu-N.pprof (labels: phase). HFS_START_DIR is where
// the volume is made, so that the file system is the one in question; it goes at the end.
//
// TestStartReadings holds the counts to a limit.

// HFS_START_SIZE gives each file that many bytes instead of startSizes, and HFS_START_IO is the size of
// a write: with 4096 the same bytes make many more frames.

// startSizes is the order of the sizes in the fill of old-workspaces-pair-rocky.py: 72 MB in 289 files.
var startSizes = []int{1048576, 16384, 131072, 4096, 4096, 300001}

// phaseCost is what one phase took. The counts are of the calls through the volume's own file system
// layer; the index does its own I/O, which only strace, truss or ktrace see.
type phaseCost struct {
	Phase                       string
	WallMS, CPUMS               float64
	Hashed, Encoded, RecordRead int64
	Ops                         map[string]opCost
}

type opCost struct {
	Calls, Bytes int64
	MS           float64
}

// startTrace divides a start into phases by the calls that it sees.
type startTrace struct {
	mu     sync.Mutex
	ctx    context.Context
	began  time.Time
	cpu    time.Duration
	work   workstats.Snapshot
	phases []phaseCost
	passes int // over the journal, by its first segment
	fresh  bool
	over   bool // the start has ended: what the service reads from now on is its own check
}

func cpuTime() time.Duration {
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
		return 0
	}
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

// phase ends the present phase and begins the next one. The label goes to the calling goroutine,
// which is the one that starts the service.
func (s *startTrace) phase(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.over {
		return
	}
	s.end()
	s.phases = append(s.phases, phaseCost{Phase: name, Ops: map[string]opCost{}})
	s.began, s.cpu, s.work = time.Now(), cpuTime(), workstats.Read()
	pprof.SetGoroutineLabels(pprof.WithLabels(s.ctx, pprof.Labels("phase", name)))
}

func (s *startTrace) end() {
	if len(s.phases) == 0 {
		return
	}
	p, w := &s.phases[len(s.phases)-1], workstats.Read().Sub(s.work)
	p.WallMS, p.CPUMS = ms(time.Since(s.began)), ms(cpuTime()-s.cpu)
	p.Hashed, p.Encoded, p.RecordRead = w.HashedBytes, w.EncodedBytes, w.RecordBytesRead
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func (s *startTrace) did(op string, bytes int, began time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.over || len(s.phases) == 0 {
		return
	}
	o := s.phases[len(s.phases)-1].Ops
	c := o[op]
	c.Calls, c.Bytes, c.MS = c.Calls+1, c.Bytes+int64(bytes), c.MS+ms(time.Since(began))
	o[op] = c
}

// tracedRoot is a root of the volume that tells the trace. The embedded one keeps Stat, OpenDir,
// Space and HostPath.
type tracedRoot struct {
	*vfs.OS
	trace   *startTrace
	journal bool
}

func (r tracedRoot) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	r.look(name, flag)
	began := time.Now()
	f, err := r.OS.Open(ctx, name, flag, perm)
	op := "open"
	if flag&os.O_CREATE != 0 {
		op = "create"
	}
	r.trace.did(op, 0, began)
	if err != nil {
		return nil, err
	}
	return tracedFile{f, r.trace}, nil
}

// look begins a phase at the first segment of a pass over the journal, and at the first file of the
// new workspace.
func (r tracedRoot) look(name string, flag int) {
	t := r.trace
	t.mu.Lock()
	over := t.over
	t.mu.Unlock()
	if over {
		return
	}
	if r.journal && strings.HasPrefix(filepath.Base(name), fmt.Sprintf("%020d-", 1)) {
		t.passes++
		t.phase(fmt.Sprintf("journal pass %d", t.passes))
	}
	if !r.journal && !t.fresh && flag&os.O_CREATE != 0 {
		t.fresh = true
		t.phase("workspace written")
	}
}

func (r tracedRoot) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	defer r.trace.did("mkdir", 0, time.Now())
	return r.OS.Mkdir(ctx, name, perm)
}

func (r tracedRoot) Rename(ctx context.Context, from, to string) error {
	defer r.trace.did("rename", 0, time.Now())
	return r.OS.Rename(ctx, from, to)
}

func (r tracedRoot) Unlink(ctx context.Context, name string) error {
	defer r.trace.did("unlink", 0, time.Now())
	return r.OS.Unlink(ctx, name)
}

func (r tracedRoot) SyncDir(ctx context.Context, name string) error {
	defer r.trace.did("syncdir", 0, time.Now())
	return r.OS.SyncDir(ctx, name)
}

func (r tracedRoot) Stat(ctx context.Context, name string) (vfs.Info, error) {
	defer r.trace.did("stat", 0, time.Now())
	return r.OS.Stat(ctx, name)
}

func (r tracedRoot) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	defer r.trace.did("opendir", 0, time.Now())
	return r.OS.OpenDir(ctx, name)
}

type tracedFile struct {
	vfs.File
	trace *startTrace
}

func (f tracedFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	began := time.Now()
	n, err := f.File.ReadAt(ctx, p, off)
	f.trace.did("read", n, began)
	return n, err
}

func (f tracedFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	began := time.Now()
	n, err := f.File.WriteAt(ctx, p, off)
	f.trace.did("write", n, began)
	return n, err
}

func (f tracedFile) Truncate(ctx context.Context, size int64) error {
	defer f.trace.did("truncate", 0, time.Now())
	return f.File.Truncate(ctx, size)
}

func (f tracedFile) Sync(ctx context.Context) error {
	defer f.trace.did("fsync", 0, time.Now())
	return f.File.Sync(ctx)
}

func (f tracedFile) DataSync(ctx context.Context) error {
	defer f.trace.did("fdatasync", 0, time.Now())
	return f.File.DataSync(ctx)
}

// startConfig is nfs-serve's configuration, with room for four times the volume of the run. The
// profile itself ends at 128 MiB; beyond that only this measurement goes.
func startConfig(v volumeIdentity) (fsservice.Config, error) {
	c, err := nfsServiceConfig(v, nfsbudget.Budget{LogicalBytes: nfsbudget.MaxLogicalBytes})
	if err != nil {
		return c, err
	}
	const journal = 1 << 30 // the most that the service takes
	c.Limits.LogicalBytes = 4 * nfsbudget.MaxLogicalBytes
	c.Segment.Recovery.Limits.Bytes = journal
	c.Segment.Recovery.Limits.Segments = journal / int(nfsbudget.SegmentBytes)
	c.Apply.MaxBytes = journal
	return c, nil
}

// startNumber is the number in the environment, or without one the default.
func startNumber(t *testing.T, name string, without int) int {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		return without
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		t.Fatalf("%s: %q", name, v)
	}
	return n
}

// fillStart writes the files as the NFS front end hands them on: pieces of 64 KiB, a sync, a release.
func fillStart(t *testing.T, l *localService, files int) (total int64) {
	t.Helper()
	root := l.service.FrontendInfo().Root
	sizes, io := startSizes, startNumber(t, "HFS_START_IO", nfsbudget.IOBytes)
	if n := startNumber(t, "HFS_START_SIZE", 0); n > 0 {
		sizes = []int{n}
	}
	for i := range files {
		data := make([]byte, sizes[i%len(sizes)])
		for j := range data {
			data[j] = byte(i*7 + j*13 + j>>8)
		}
		r := send(t, l, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: fmt.Sprintf("f%06d", i), Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		for off := 0; off < len(data); off += io {
			send(t, l, fsapi.Command{Operation: fsapi.Write, Handle: r.Handle, Offset: int64(off), Data: data[off:min(off+io, len(data))]})
		}
		send(t, l, fsapi.Command{Operation: fsapi.Sync, Handle: r.Handle, Durability: fsapi.FileDurability})
		send(t, l, fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
		send(t, l, fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
		total += int64(len(data))
	}
	return total
}

// askRoom lets a start ask for its room on any disk: a dataset with a quota has no plenty of free space,
// so the journal was read for the number on the pair.
func askRoom(t *testing.T) {
	t.Helper()
	old := startSpace
	t.Cleanup(func() { startSpace = old })
	startSpace = func(ctx context.Context, root *vfs.OS) (vfs.Space, error) {
		space, err := old(ctx, root)
		space.Free = min(space.Free, plentyFree-1)
		return space, err
	}
}

// tracedStart is openLocalWith with roots that tell the trace.
func tracedStart(t *testing.T, c Config, trace *startTrace) (l *localService) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	trace.phase("lock and choose")
	v, err := inspectVolume(c)
	must(err)
	l = &localService{faults: &testFaults{}}
	l.lock, err = lockVolume(c)
	must(err)
	fc, err := startConfig(v)
	must(err)
	l.start, err = chooseStart(ctx, c, sourcePath(c), fc)
	must(err)
	l.old, err = openOldWorkspaces(ctx, c, fc, l.start)
	must(err)
	trace.phase("removal and room")
	must(startRoom(ctx, c, fc, l.old))
	trace.phase("directories")
	id, err := freshID()
	must(err)
	must(createWorkspace(c, id.String(), func() error { return l.old.mark(ctx, id.String()) }))
	l.paths, _ = workspacePaths(c, id.String())
	must(l.openRoots(ctx, l.paths))
	w := l.workspace(id)
	see := func(f storage.Filesystem) storage.Filesystem { return tracedRoot{OS: f.(*vfs.OS), trace: trace} }
	fc.Source, fc.Reservations = tracedRoot{OS: l.roots[0], trace: trace, journal: true}, l.roots[1]
	fc.Workspace = fsservice.Workspace{ID: id, Data: see(w.Data), Journal: see(w.Journal), Progress: see(w.Progress)}
	l.keepWorkspace(c, l.start, id.String(), &fc)
	l.old.watch(&fc, id.String())
	defer func() { syncIndex = storage.SyncIndex }()
	syncIndex = func(ctx context.Context, data storage.Filesystem) error {
		info, err := data.Stat(ctx, "index.db")
		must(err)
		defer trace.did("index sync", int(info.Size), time.Now())
		return storage.SyncIndex(ctx, data)
	}
	l.service, err = fsservice.New(ctx, fc)
	must(err)
	trace.mu.Lock()
	trace.end()
	trace.over = true
	trace.mu.Unlock()
	pprof.SetGoroutineLabels(ctx)
	l.old.start()
	return l
}

// machineSpeed says what this machine does with the three things that a start is made of.
func machineSpeed(t *testing.T, dir string) string {
	t.Helper()
	block := make([]byte, 1<<20)
	began := time.Now()
	for range 64 {
		sha256.Sum256(block)
	}
	sum := 64 / time.Since(began).Seconds()
	const n = 50
	began = time.Now()
	for i := range n {
		name := filepath.Join(dir, "speed"+strconv.Itoa(i))
		f, err := os.Create(name)
		if err == nil {
			_, err = f.Write(block[:4096])
			err = errors.Join(err, f.Sync(), f.Close(), os.Remove(name))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return fmt.Sprintf("%s %s/%s, %d CPUs: SHA-256 %.0f MiB/s, create+write 4 KiB+fsync %.2f ms", runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), sum, ms(time.Since(began))/n)
}

// peakMemory tells at its end the most that the process had since: what the collector found alive, and,
// where Linux tells it, what was resident. The second has garbage in it.
func peakMemory() func() string {
	debug.FreeOSMemory()
	_ = os.WriteFile("/proc/self/clear_refs", []byte("5"), 0) // the peak begins anew
	stop, most := make(chan struct{}), make(chan uint64)
	go func() {
		live := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
		peak := uint64(0)
		for {
			metrics.Read(live)
			peak = max(peak, live[0].Value.Uint64())
			select {
			case <-stop:
				most <- peak
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	return func() string {
		close(stop)
		said := fmt.Sprintf("memory: at most %d MiB alive after a collection", <-most>>20)
		status, _ := os.ReadFile("/proc/self/status")
		for line := range strings.Lines(string(status)) {
			if v, ok := strings.CutPrefix(line, "VmHWM:"); ok {
				said += ", at most " + strings.TrimSpace(v) + " resident"
			}
		}
		return said
	}
}

func (s *startTrace) table() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-28s %9s %9s %11s %11s %11s  %s\n", "phase", "wall ms", "cpu ms", "hashed MB", "encoded MB", "journal MB", "calls (ms)")
	mb := func(n int64) float64 { return float64(n) / 1e6 }
	var wall, cpu float64
	for _, p := range s.phases {
		fmt.Fprintf(&b, "%-28s %9.0f %9.0f %11.1f %11.1f %11.1f ", p.Phase, p.WallMS, p.CPUMS, mb(p.Hashed), mb(p.Encoded), mb(p.RecordRead))
		for _, op := range []string{"open", "create", "read", "write", "truncate", "fsync", "fdatasync", "index sync", "syncdir", "mkdir", "rename", "unlink", "stat", "opendir"} {
			if c := p.Ops[op]; c.Calls > 0 {
				fmt.Fprintf(&b, " %s %d (%.0f)", op, c.Calls, c.MS)
			}
		}
		b.WriteByte('\n')
		wall, cpu = wall+p.WallMS, cpu+p.CPUMS
	}
	fmt.Fprintf(&b, "%-28s %9.0f %9.0f\n", "all", wall, cpu)
	return b.String()
}

func TestStartTime(t *testing.T) {
	files, out := []int{6}, os.Getenv("HFS_START_OUT")
	if v := os.Getenv("HFS_START_FILES"); v != "" {
		files = nil
		for word := range strings.SplitSeq(v, ",") {
			n, err := strconv.Atoi(word)
			if err != nil || n < 1 {
				t.Fatalf("HFS_START_FILES: %q", word)
			}
			files = append(files, n)
		}
	}
	for _, n := range files {
		t.Run(strconv.Itoa(n), func(t *testing.T) { measureStart(t, n, out) })
	}
}

func startVolume(t *testing.T) Config {
	t.Helper()
	c := removingVolumeAt(t, os.Getenv("HFS_START_DIR"))
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	return c
}

// removingVolumeAt is a configuration whose volume is under dir, or beside its control directory.
func removingVolumeAt(t *testing.T, dir string) Config {
	t.Helper()
	c, _ := fixtureConfig(t)
	c.RemoveOldWorkspaces = true
	if dir != "" {
		base, err := os.MkdirTemp(dir, "hfs-start-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(base) })
		c.VolumeDir = filepath.Join(base, "volume")
	}
	return c
}

// profiled runs do under a CPU profile that goes to name.
func profiled(t *testing.T, name string, do func()) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if err = pprof.StartCPUProfile(f); err != nil {
		t.Fatal(errors.Join(err, f.Close()))
	}
	do()
	pprof.StopCPUProfile()
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}

func measureStart(t *testing.T, files int, out string) {
	c := startVolume(t)
	l := openVolumeWith(t, c, startConfig)
	total := fillStart(t, l, files)
	if err := l.close(); err != nil {
		t.Fatal(err)
	}
	askRoom(t)
	speed := machineSpeed(t, c.VolumeDir)
	peak := peakMemory()
	trace := &startTrace{ctx: t.Context()}
	start := func() { l = tracedStart(t, c, trace) }
	if out == "" {
		start()
	} else {
		profiled(t, filepath.Join(out, fmt.Sprintf("cpu-%d.pprof", files)), start)
	}
	memory := peak()
	defer func() {
		if err := l.close(); err != nil {
			t.Error(err)
		}
	}()
	text := fmt.Sprintf("%d files, %d bytes, frames %d\n%s\n%s\n%s", files, total, l.old.journal.Frames, speed, memory, trace.table())
	t.Log("\n" + text)
	if trace.passes == 0 || !trace.fresh {
		t.Error("the trace saw no journal or no new workspace: its phases mean nothing")
	}
	if out == "" {
		return
	}
	raw, err := json.MarshalIndent(trace.phases, "", " ")
	if err == nil {
		err = errors.Join(os.WriteFile(filepath.Join(out, fmt.Sprintf("start-%d.json", files)), raw, 0o600),
			os.WriteFile(filepath.Join(out, fmt.Sprintf("start-%d.txt", files)), []byte(text), 0o600))
	}
	if err != nil {
		t.Fatal(err)
	}
}
