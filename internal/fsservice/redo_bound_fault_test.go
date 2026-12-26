package fsservice

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task rc5: a volume with a floor never leaves a suffix over the redo bound
// (R5), because no start could open it again. The commit that would shorten the
// suffix may hang, fail or be slower than the writes. In every case the writes
// have to wait or be refused first. Trim is on, or was on once and is off now.

// flooredVolume is a running volume of largeVolume's sizes that was trimmed:
// the redo bound is 160 KiB, two and a half of its writes.
func flooredVolume(t *testing.T, trim bool, configure func(*Config)) *historyLoad {
	t.Helper()
	f := &fixture{t: t, backend: "os", counter: 20000, base: t.TempDir()}
	setupIn(t, f)
	largeVolume(&f.c)
	f.start()
	l := &historyLoad{f: f, name: "floored"}
	for l.open(); f.service.Trim().Trims == 0; l.i++ {
		if l.i == 1000 {
			t.Fatalf("no trim: %+v", f.service.Trim())
		}
		l.run(fsapi.Command{Operation: fsapi.Write, Handle: l.h, Data: bytes.Repeat([]byte{byte(l.i)}, largeWrite)})
	}
	f.stop()
	f.c.Storage.Trim = trim
	configure(&f.c)
	f.counter++
	f.c.Workspace.ID = uid(f.counter)
	f.start()
	h, code := openFile(f, "kept")
	if code != fsapi.OK {
		t.Fatal(code)
	}
	l.h = h
	return l
}

// killed copies the roots of the running volume, which is what a SIGKILL
// leaves, and returns a volume over the copy that is not started.
func (f *fixture) killed(trim bool) *fixture {
	f.t.Helper()
	var base string
	for tries := 1; ; tries++ {
		base = filepath.Join(f.t.TempDir(), "killed")
		out, err := exec.Command("cp", "-a", f.base, base).CombinedOutput()
		if err == nil {
			break
		}
		// The volume runs on, and a trim can take a segment that cp has listed. Such
		// a copy is no moment of the volume: take another one.
		if tries == 20 || !bytes.Contains(out, []byte("No such file or directory")) {
			f.t.Fatalf("%v: %s", err, out)
		}
	}
	k := &fixture{t: f.t, backend: "os", c: fixtureConfig("os"), base: base}
	var roots []*vfs.OS
	for _, dir := range f.paths {
		k.paths = append(k.paths, filepath.Join(base, filepath.Base(dir)))
		root, err := vfs.NewOS(f.t.Context(), k.paths[len(k.paths)-1])
		if err != nil {
			f.t.Fatal(err)
		}
		f.t.Cleanup(func() { _ = root.Close() })
		roots = append(roots, root)
	}
	largeVolume(&k.c)
	k.c.Storage.Trim = trim
	k.c.Source, k.c.Reservations = roots[0], roots[1]
	k.c.Workspace = Workspace{ID: uid(31000), Data: roots[2], Journal: roots[3], Progress: roots[4]}
	k.c.Selection = f.c.Selection
	return k
}

// reopens starts the killed volume and requires a write that is no older than
// the last acknowledged one: one more may be in the journal.
func (f *fixture) reopens(acknowledged int64) {
	f.t.Helper()
	for _, trim := range []bool{true, false} {
		k := f.killed(trim)
		k.start()
		h, code := openFile(k, "kept")
		if code != fsapi.OK {
			f.t.Fatal(code)
		}
		got := k.ok(fsapi.Command{Operation: fsapi.Read, Handle: h, Size: largeWrite}).Data
		same := func(i int64) bool { return bytes.Equal(got, bytes.Repeat([]byte{byte(i)}, largeWrite)) }
		if !same(acknowledged) && !same(acknowledged+1) {
			f.t.Fatalf("start with trim=%v: write %d was acknowledged and is not there", trim, acknowledged)
		}
		k.stop()
	}
}

// writeUntil writes until a write is refused, or most are done, or, once hung is
// closed, a write is not acknowledged within a second. It returns the last
// acknowledged write, the answer that ended it (OK while one still waits), and
// what waits for that one. Before hung a write that takes long is only slow: it
// waits for a commit that a loaded machine has not finished yet. With hung nil
// no write may wait for ever.
func (l *historyLoad) writeUntil(most int64, hung <-chan struct{}) (last int64, code fsapi.Errno, wait func()) {
	l.f.t.Helper()
	answers := make(chan fsapi.Errno)
	var stop atomic.Bool
	go func() {
		defer close(answers)
		for i := int64(0); i < most && !stop.Load(); i++ {
			answers <- l.f.try(fsapi.Command{Operation: fsapi.Write, Handle: l.h, Data: bytes.Repeat([]byte{byte(i)}, largeWrite)}).Code
		}
	}()
	drain := func() {
		stop.Store(true)
		for range answers {
		}
	}
	for last = -1; ; last++ {
		var stands <-chan time.Time
		forever, hangs := time.After(time.Minute), hung
		for answered := false; !answered; {
			select {
			case code, more := <-answers:
				if !more || code != fsapi.OK {
					return last, code, drain
				}
				answered = true
			case <-hangs:
				hangs, stands = nil, time.After(time.Second)
			case <-stands:
				return last, fsapi.OK, drain
			case <-forever:
				l.f.t.Fatalf("write %d has no answer in a minute, and no commit was made to hang", last+1)
			}
		}
	}
}

func eachTrim(t *testing.T, test func(*testing.T, bool)) {
	for _, trim := range []bool{true, false} {
		name := "Trim on"
		if !trim {
			name = "Trim off again"
		}
		t.Run(name, func(t *testing.T) { t.Parallel(); test(t, trim) })
	}
}

// TestHungCommitStopsWrites: while a commit hangs, at any of its points, or the
// trim after it, the writes wait before the suffix is over the bound.
func TestHungCommitStopsWrites(t *testing.T) {
	points := []failpoint.Name{failpoint.StorageCut, failpoint.StorageCommitFlushed, failpoint.StorageCommitPages, failpoint.StorageCommitMeta, failpoint.StorageCommitReread, failpoint.StorageTrimBeforeUnlink}
	eachTrim(t, func(t *testing.T, trim bool) {
		for _, at := range points {
			if at == failpoint.StorageTrimBeforeUnlink && !trim {
				continue // no trim ever runs
			}
			t.Run(string(at), func(t *testing.T) {
				reg, ctl := failpoint.NewForTesting()
				l := flooredVolume(t, trim, func(c *Config) { c.Storage.Failpoints = reg })
				hang, err := ctl.Enable(at, failpoint.Rule{Action: failpoint.Block, Nth: 3})
				if err != nil {
					t.Fatal(err)
				}
				const most = 200
				last, code, wait := l.writeUntil(most, hang.Triggered())
				defer wait()
				defer hang.Release()
				select {
				case <-hang.Triggered():
				default:
					t.Fatalf("fixture: %s never hung; %d writes, %v", at, last+1, code)
				}
				if code != fsapi.OK || last+1 >= most {
					t.Fatalf("%d writes, %v; want one that waits", last+1, code)
				}
				l.f.reopens(last)
			})
		}
	})
}

// failingSync fails the sync of a payload while it is armed: the first step of
// every commit (C1). Every later step ends in the same place (Store.finish).
type failingSync struct {
	storage.Filesystem
	fail atomic.Pointer[error]
	// When set, deliver the error only after the worker has answered.
	afterReply atomic.Pointer[chan struct{}]
}

func (s *failingSync) HostPath() string {
	return s.Filesystem.(interface{ HostPath() string }).HostPath()
}

func (s *failingSync) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.Filesystem.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasSuffix(name, "/payload") {
		return f, err
	}
	return &failingSyncFile{f, s}, nil
}

type failingSyncFile struct {
	vfs.File
	s *failingSync
}

func (f *failingSyncFile) Sync(ctx context.Context) error {
	if err := f.s.fail.Load(); err != nil {
		if ch := f.s.afterReply.Load(); ch != nil {
			select {
			case <-*ch:
			case <-time.After(30 * time.Second):
				return fmt.Errorf("payload sync timed out waiting for the reply")
			}
		}
		return *err
	}
	return f.File.Sync(ctx)
}

// breakable makes the volume's next start use a data root that can fail.
func (f *fixture) breakable() *failingSync {
	data := &failingSync{Filesystem: f.c.Workspace.Data}
	f.c.Workspace.Data = data
	return data
}

// TestFailedCommitStopsWrites: a commit that fails refuses the writes, and
// so does every start while the fault lasts, without making the suffix longer.
// Once the fault is gone the volume starts. The same again and again, each time
// on what the last kill left, adds nothing up.
func TestFailedCommitStopsWrites(t *testing.T) {
	for _, fault := range []error{syscall.EIO, syscall.ENOSPC} {
		t.Run(fault.Error(), func(t *testing.T) {
			eachTrim(t, func(t *testing.T, trim bool) {
				var data *failingSync
				l := flooredVolume(t, trim, func(*Config) {})
				for range 4 {
					l.f = l.f.killed(trim)
					data = l.f.breakable()
					l.f.start()
					h, code := openFile(l.f, "kept")
					if code != fsapi.OK {
						t.Fatal(code)
					}
					l.h = h
					data.fail.Store(&fault)
					last, code, wait := l.writeUntil(200, nil)
					wait()
					if code == fsapi.OK || last < 0 {
						t.Fatalf("%d writes, %v; want some and then a refusal", last+1, code)
					}
					l.f.refusesWhile(fault, trim)
					l.f.reopens(last)
				}
			})
		})
	}
}

// TestFirstCheckpointWithoutRoom: a volume that ran without Trim is started with
// it, and the dataset is full at the first checkpoint. The volume blocks, nothing
// is dropped, and with room again it starts with Trim and without.
func TestFirstCheckpointWithoutRoom(t *testing.T) {
	f := &fixture{t: t, backend: "os", counter: 20000, base: t.TempDir()}
	setupIn(t, f)
	largeVolume(&f.c)
	f.c.Storage.Trim = false
	f.start()
	h := f.create(f.c.Storage.Root, "kept").Handle
	for i := range 8 {
		f.ok(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: bytes.Repeat([]byte{byte(i)}, largeWrite)})
	}
	f.stop()
	k := f.killed(true)
	data := k.breakable()
	k.start()
	h, code := openFile(k, "kept")
	if code != fsapi.OK {
		t.Fatal(code)
	}
	var full error = syscall.ENOSPC
	data.fail.Store(&full)
	last, code, wait := (&historyLoad{f: k, h: h}).writeUntil(200, nil)
	wait()
	if code == fsapi.OK || k.service.State() != Blocked || k.service.Trim().Removed != 0 {
		t.Fatalf("%d writes, then %v; state %v, trim %+v", last+1, code, k.service.State(), k.service.Trim())
	}
	if last < 0 {
		last = 7 // the last write before the start
	}
	k.reopens(last)
}

// refusesWhile starts one copy of the killed volume several times while its
// commits fail.
func (f *fixture) refusesWhile(fault error, trim bool) {
	f.t.Helper()
	k := f.killed(trim)
	k.breakable().fail.Store(&fault)
	before := journalSize(f.t, k)
	for i := range uint64(3) {
		k.c.Workspace.ID = uid(32000 + i)
		if s, err := New(f.t.Context(), k.c); err == nil {
			_ = s.Close()
			f.t.Fatal("a start whose commit fails served")
		}
		if after := journalSize(f.t, k); after != before {
			f.t.Fatalf("the refused start changed the journal from %d to %d bytes", before, after)
		}
	}
}

func journalSize(t *testing.T, f *fixture) (n int64) {
	t.Helper()
	root := f.c.Source.(interface{ HostPath() string }).HostPath()
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		i, err := d.Info()
		if err == nil {
			n += i.Size()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestSlowCommitKeepsBound: every commit is far slower than the writes that
// fill the bound, and the volume is killed at many moments.
func TestSlowCommitKeepsBound(t *testing.T) {
	eachTrim(t, func(t *testing.T, trim bool) {
		reg, ctl := failpoint.NewForTesting()
		l := flooredVolume(t, trim, func(c *Config) { c.Storage.Failpoints = reg })
		if _, err := ctl.Enable(failpoint.StorageCommitFlushed, failpoint.Rule{Action: failpoint.Sleep, Duration: 30 * time.Millisecond}); err != nil {
			t.Fatal(err)
		}
		for i := range int64(24) {
			l.f.ok(fsapi.Command{Operation: fsapi.Write, Handle: l.h, Data: bytes.Repeat([]byte{byte(i)}, largeWrite)})
			if i%3 == 2 {
				l.f.reopens(i)
			}
		}
	})
}

// TestNeverTrimmedIsNotPaced: a volume that still has its genesis runs with
// Trim off as before rc5. Writes far past the redo bound force no checkpoint and
// close no segment. The same writes over a floor do force checkpoints, and drop
// nothing and close no segment either.
func TestNeverTrimmedIsNotPaced(t *testing.T) {
	const writes = 12 // 768 KiB, almost five bounds, below the catalog's trigger
	run := func(l *historyLoad) (cuts uint64) {
		s := l.f.service
		cuts, before := s.Status().Catalog.Epoch, s.writer.Usage()
		for i := range writes {
			l.f.ok(fsapi.Command{Operation: fsapi.Write, Handle: l.h, Data: bytes.Repeat([]byte{byte(i)}, largeWrite)})
		}
		s.applied.Store.WaitTrimmed()
		if u := s.writer.Usage(); u.Segments > before.Segments+1 || u.Frames < before.Frames+2*writes {
			t.Fatalf("journal %+v -> %+v", before, u)
		}
		return s.Status().Catalog.Epoch - cuts
	}
	for _, reuse := range []bool{false, true} {
		f := setup(t, "os")
		largeVolume(&f.c)
		f.c.Storage.Trim, f.c.Storage.Reuse = false, reuse
		f.start()
		l := &historyLoad{f: f, h: f.create(f.c.Storage.Root, "kept").Handle}
		// Writes this large reach the catalog's own trigger now and then.
		if n := run(l); n > writes/4 {
			t.Fatalf("reuse=%v: %d checkpoints for %d writes", reuse, n, writes)
		}
		if g := f.service.pace; g != (historyPace{}) {
			t.Fatalf("reuse=%v: the pace counted %+v", reuse, g)
		}
	}
	l := flooredVolume(t, false, func(*Config) {})
	if n := run(l); n < writes/2 {
		t.Fatalf("over a floor: %d checkpoints for %d writes", n, writes)
	}
	if st := l.f.service.Trim(); st.Trims != 0 || st.Removed != 0 {
		t.Fatalf("Trim is off and dropped segments: %+v", st)
	}
}

// TestOverBoundNamesTheWay: a trimmed volume that is over the bound all the
// same says that nothing is lost and what starts it; that value does start it.
func TestOverBoundNamesTheWay(t *testing.T) {
	l := flooredVolume(t, false, func(c *Config) { c.Storage.IntervalBytes = 1 << 20 })
	for i := range 6 {
		l.f.ok(fsapi.Command{Operation: fsapi.Write, Handle: l.h, Data: bytes.Repeat([]byte{byte(i)}, largeWrite)})
	}
	k := l.f.killed(false)
	_, err := New(t.Context(), k.c)
	if err == nil {
		t.Fatal("fixture: the suffix is within the bound")
	}
	_, text, found := strings.Cut(err.Error(), "it starts with a Storage.IntervalBytes of ")
	var enough int64
	if _, e := fmt.Sscan(text, &enough); !found || e != nil || !strings.Contains(err.Error(), "nothing is lost: keep the whole volume directory") {
		t.Fatalf("the refusal names no way: %v", err)
	}
	k.c.Storage.IntervalBytes = enough
	k.start()
	h, code := openFile(k, "kept")
	if got := k.ok(fsapi.Command{Operation: fsapi.Read, Handle: h, Size: 1}).Data; code != fsapi.OK || !bytes.Equal(got, []byte{5}) {
		t.Fatalf("%v, read %v", code, got)
	}
}
