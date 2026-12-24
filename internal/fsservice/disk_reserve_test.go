//go:build linux

package fsservice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The disk reserve (task el5) on a real small file system, and with a disk that runs full at
// each single write.

// reserveConfig gives c the limits of an NFS volume.
func reserveConfig(t *testing.T, f *fixture) {
	t.Helper()
	c := &f.c
	c.Segment.MaximumBytes = 1 << 20
	c.Segment.Recovery.Limits = segment.Limits{Segments: 256, Bytes: 256 << 20}
	c.Apply.MaxBytes, c.Apply.MaxFrames = 256<<20, 131072
	c.Limits.LogicalBytes, c.Limits.IOBytes = 64<<20, 64<<10
	c.Reclamation = localPolicy(t, f)
	c.DiskReserve = true
}

// smallDisk mounts a tmpfs.
func smallDisk(t *testing.T, size int) string {
	t.Helper()
	dir := t.TempDir()
	if err := syscall.Mount("tmpfs", dir, "tmpfs", 0, fmt.Sprintf("size=%d,mode=0700", size)); err != nil {
		t.Skipf("no tmpfs: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Unmount(dir, syscall.MNT_DETACH) })
	return dir
}

func freeIn(t *testing.T, dir string) uint64 {
	t.Helper()
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		t.Fatal(err)
	}
	return st.Bavail * uint64(st.Bsize)
}

// leaveIn takes all but free bytes of the disk with a file, and gives back what it had before.
func leaveIn(t *testing.T, dir string, free uint64) {
	t.Helper()
	name := filepath.Join(dir, "ballast")
	if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if have := freeIn(t, dir); have > free {
		if err := os.WriteFile(name, make([]byte, have-free), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// filled is a volume and what it acknowledged, by name.
type filled struct {
	*fixture
	files map[string][]byte
}

func newFilled(t *testing.T, base string) *filled {
	t.Helper()
	f := &fixture{t: t, backend: "os", counter: 20000, base: base}
	setupIn(t, f)
	reserveConfig(t, f)
	return &filled{f, map[string][]byte{}}
}

// write makes a file of size bytes and records what was acknowledged of it.
func (f *filled) write(name string, size int) fsapi.Errno {
	f.t.Helper()
	made := f.request(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: name, Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	if made.Code != fsapi.OK {
		return made.Code
	}
	f.files[name] = nil
	code := fsapi.OK
	for off := 0; off < size && code == fsapi.OK; {
		data := bytes.Repeat([]byte{byte(len(f.files)), byte(off >> 16)}, min(size-off, 64<<10)/2)
		if code = f.request(fsapi.Command{Operation: fsapi.Write, Handle: made.Handle, Offset: int64(off), Data: data}).Code; code == fsapi.OK {
			f.files[name] = append(f.files[name], data...)
		}
		off += len(data)
	}
	if f.service.State() == Serving {
		// These journal too, and so may meet the end of a quota.
		for _, c := range []fsapi.Command{{Operation: fsapi.Release, Handle: made.Handle}, {Operation: fsapi.Forget, Object: made.Attr.Object, Count: 1}} {
			if f.service.State() == Serving && f.request(c).Code != fsapi.OK && f.service.State() == Serving {
				f.t.Fatalf("operation %d was refused", c.Operation)
			}
		}
	}
	return code
}

func (f *filled) remove(name string) fsapi.Errno {
	f.t.Helper()
	code := f.request(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: name}).Code
	if code == fsapi.OK {
		delete(f.files, name)
	}
	return code
}

// holds reads back all that was acknowledged. A command that failed in the middle may have
// left more: unsure names the file it was about.
func (f *filled) holds(when, unsure string) {
	f.t.Helper()
	for name, want := range f.files {
		at := f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: name, Unreferenced: true})
		if at.Code == fsapi.NotFound && name == unsure {
			continue
		}
		if at.Code != fsapi.OK || at.Attr.Size < int64(len(want)) || at.Attr.Size != int64(len(want)) && name != unsure {
			f.t.Fatalf("%s: %s: %v %+v, want %d bytes", when, name, at.Code, at.Attr, len(want))
		}
		h := f.ok(fsapi.Command{Operation: fsapi.Open, Object: at.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}).Handle
		for off := 0; off < len(want); off += 64 << 10 {
			part := want[off:min(off+64<<10, len(want))]
			if got := f.ok(fsapi.Command{Operation: fsapi.Read, Handle: h, Offset: int64(off), Size: int64(len(part))}).Data; !bytes.Equal(got, part) {
				f.t.Fatalf("%s: %s differs at %d", when, name, off)
			}
		}
		f.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
}

// fill writes files of size bytes until one is refused.
func (f *filled) fill(name string, size int) {
	f.t.Helper()
	for i := range 20000 {
		code := f.write(fmt.Sprintf("%s%d", name, i), size)
		if code == fsapi.OK {
			continue
		}
		if code != fsapi.NoSpace || f.service.State() != Serving {
			f.t.Fatalf("file %d: %v, the service is %v", i, code, f.service.State())
		}
		return
	}
	f.t.Fatal("the disk never ran short")
}

// again starts the volume with a new workspace, as a daemon without trim does.
func (f *filled) again() {
	f.t.Helper()
	f.workspace()
	f.start()
}

// A volume that is filled refuses growth, reads and removes everything, and opens again on
// the same full disk, after a clean stop and after a kill.
func TestFullDiskRefusesGrowthAndOpensAgain(t *testing.T) {
	for _, tc := range []struct {
		name       string
		size, disk int
	}{{"large", 300 << 10, 64 << 20}, {"empty", 0, 40 << 20}, {strings.Repeat("long", 60), 5000, 48 << 20}} {
		for _, kill := range []bool{false, true} {
			t.Run(fmt.Sprintf("%.5s kill %v", tc.name, kill), func(t *testing.T) {
				t.Parallel()
				disk := smallDisk(t, tc.disk)
				f := newFilled(t, disk)
				f.start()
				f.fill(tc.name, tc.size)
				f.holds("full", "")
				reserve, known := f.service.DiskReserve()
				free := freeIn(t, disk)
				t.Logf("%d files, %d of %d bytes are free, the reserve is %d", len(f.files), free, tc.disk, reserve)
				if !known || reserve == 0 {
					t.Fatal("no reserve")
				}
				if !kill {
					if err := f.service.Close(); err != nil {
						t.Fatal(err)
					}
				}
				old := f.service
				need, err := StartDisk(t.Context(), f.c)
				if err != nil || uint64(need) > freeIn(t, disk) {
					t.Fatalf("a start needs %d bytes, %d are free: %v", need, freeIn(t, disk), err)
				}
				before := freeIn(t, disk)
				f.again()
				if kill {
					defer func() { _ = old.Close() }()
				}
				if took := int64(before) - int64(freeIn(t, disk)); took > need {
					t.Errorf("the start took %d bytes and said %d", took, need)
				}
				f.holds("after the start", "")
				for _, name := range slices.Collect(maps.Keys(f.files)) {
					if code := f.remove(name); code != fsapi.OK {
						t.Fatalf("a remove on the full disk: %v", code)
					}
				}
				if err := f.service.Close(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// A snapshot keeps every block, so nothing that is removed gives room. The reserve holds one
// remove of every name, and the start after it.
func TestFullDiskWithASnapshot(t *testing.T) {
	disk := smallDisk(t, 48<<20)
	f := newFilled(t, disk)
	f.start()
	f.fill("small", 3000)
	// The snapshot: whatever the disk frees from here on is taken at once.
	low := freeIn(t, disk)
	for _, name := range slices.Collect(maps.Keys(f.files)) {
		if code := f.remove(name); code != fsapi.OK {
			t.Fatalf("a remove: %v", code)
		}
		if free := freeIn(t, disk); free > low {
			leaveIn(t, disk, low)
		} else {
			low = free
		}
	}
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	if need, err := StartDisk(t.Context(), f.c); err != nil || uint64(need) > freeIn(t, disk) {
		t.Fatalf("a start needs %d bytes, %d are free: %v", need, freeIn(t, disk), err)
	}
	f.again()
	f.holds("after the start", "")
}

// Others take the room: growth stops, a remove goes on and gives room again.
func TestFullDiskByOthers(t *testing.T) {
	disk := smallDisk(t, 64<<20)
	f := newFilled(t, disk)
	f.start()
	for i := range 20 {
		if code := f.write(fmt.Sprint(i), 300<<10); code != fsapi.OK {
			t.Fatal(code)
		}
	}
	leaveIn(t, disk, 8<<20)
	if code := f.write("new", 0); code != fsapi.NoSpace {
		t.Fatal(code)
	}
	f.holds("full", "")
	for i := range 20 {
		if code := f.remove(fmt.Sprint(i)); code != fsapi.OK {
			t.Fatal(code)
		}
	}
	leaveIn(t, disk, 64<<20)
	if code := f.write("new", 1000); code != fsapi.OK {
		t.Fatal(code)
	}
}

// quota fails the write it counts down to, and every later one, with EDQUOT, after a part of
// it is written. It says that much is free until then.
type quota struct {
	*vfs.OS
	left *atomic.Int64
}

func (q quota) take() bool { return q.left.Add(-1) >= 0 }

func (q quota) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 && !q.take() {
		return nil, syscall.EDQUOT
	}
	file, err := q.OS.Open(ctx, name, flag, perm)
	return quotaFile{file, q}, err
}

func (q quota) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	if !q.take() {
		return syscall.EDQUOT
	}
	return q.OS.Mkdir(ctx, name, perm)
}

type quotaFile struct {
	vfs.File
	q quota
}

func (f quotaFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if f.q.take() {
		return f.File.WriteAt(ctx, p, off)
	}
	n, err := f.File.WriteAt(ctx, p[:len(p)/2], off)
	return n, errors.Join(err, syscall.EDQUOT)
}

func (f *filled) limit(left *atomic.Int64) {
	c := &f.c
	c.Source, c.Reservations = quota{c.Source.(*vfs.OS), left}, quota{c.Reservations.(*vfs.OS), left}
	c.Workspace.Data, c.Workspace.Journal, c.Workspace.Progress = quota{c.Workspace.Data.(*vfs.OS), left}, quota{c.Workspace.Journal.(*vfs.OS), left}, quota{c.Workspace.Progress.(*vfs.OS), left}
}

// copied is the stopped volume in a directory of its own.
func (f *filled) copied() *filled {
	f.t.Helper()
	base := filepath.Join(f.t.TempDir(), "copy")
	if out, err := exec.Command("cp", "-a", f.base, base).CombinedOutput(); err != nil {
		f.t.Fatalf("%v: %s", err, out)
	}
	k := &filled{&fixture{t: f.t, backend: "os", counter: f.counter + 100, base: base, c: fixtureConfig("os"), paths: slices.Clone(f.paths)}, maps.Clone(f.files)}
	reserveConfig(f.t, k.fixture)
	k.c.Selection = f.c.Selection
	for i := range 2 {
		root, err := vfs.NewOS(f.t.Context(), filepath.Join(base, filepath.Base(f.paths[i])))
		if err != nil {
			f.t.Fatal(err)
		}
		f.t.Cleanup(func() { _ = root.Close() })
		if i == 0 {
			k.c.Source = root
		} else {
			k.c.Reservations = root
		}
	}
	return k
}

// The quota ends at each single write of a start, of a few commands and of the stop, as when
// others take the last of it. Nothing that was acknowledged is lost, and with room the volume
// opens.
func TestQuotaEndsAtEachWrite(t *testing.T) {
	base := filepath.Join(t.TempDir(), "volume")
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}
	f := newFilled(t, base)
	f.start()
	for i := range 3 {
		if code := f.write(fmt.Sprint("kept", i), 100<<10); code != fsapi.OK {
			t.Fatal(code)
		}
	}
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.service = nil
	n := int64(0)
	for ; f.at(n); n++ {
	}
	t.Logf("%d writes", n)
	if n < 50 {
		t.Fatal("too few")
	}
}

// at runs the start, commands and stop with a quota that ends after n writes.
func (f *filled) at(n int64) (ended bool) {
	f.t.Helper()
	k := f.copied()
	defer func() {
		if k.service != nil {
			_ = k.service.Close()
		}
	}()
	source, reservations := k.c.Source, k.c.Reservations
	var left atomic.Int64
	left.Store(n)
	k.workspace()
	k.limit(&left)
	unsure := ""
	if s, err := New(f.t.Context(), k.c); err == nil {
		k.service = s
		unsure = k.commands()
		_ = s.Close()
		k.service = nil
	}
	k.c.Source, k.c.Reservations = source, reservations
	k.again()
	k.holds(fmt.Sprintf("the quota ended after %d writes", n), unsure)
	if err := k.service.Close(); err != nil {
		f.t.Fatal(err)
	}
	k.service = nil
	return left.Load() < 0
}

// commands does some of each kind until one fails, and names the file that one was about.
func (f *filled) commands() (unsure string) {
	for _, name := range []string{"a", "b"} {
		if f.service.State() != Serving {
			return ""
		}
		if f.write(name, 70<<10) != fsapi.OK {
			// A create that failed may be in the journal all the same.
			if _, made := f.files[name]; !made {
				return ""
			}
			return name
		}
	}
	if f.service.State() != Serving {
		return ""
	}
	if f.remove("kept0") != fsapi.OK {
		return "kept0"
	}
	return ""
}

// Others take all but a little of a real disk just after the question, so the index meets
// ENOSPC too, which quota does not reach. Nothing acknowledged is lost, and with room the
// volume opens.
func TestDiskEndsAtEachStep(t *testing.T) {
	for part := range 4 {
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			t.Parallel()
			blocked := 0
			for step := part; step < 48; step += 4 {
				f := newFilled(t, smallDisk(t, 32<<20))
				f.c.DiskReserve = false
				f.start()
				for i := range 3 {
					if code := f.write(fmt.Sprint("kept", i), 100<<10); code != fsapi.OK {
						t.Fatal(code)
					}
				}
				leaveIn(t, f.base, uint64(step)*(12<<10))
				unsure := f.commands()
				if f.service.State() != Serving {
					blocked++
				}
				_ = f.service.Close()
				f.service = nil
				leaveIn(t, f.base, 32<<20)
				f.again()
				f.holds(fmt.Sprintf("%d bytes were left", step*12<<10), unsure)
				if err := f.service.Close(); err != nil {
					t.Fatal(err)
				}
				f.service = nil
			}
			if blocked == 0 {
				t.Fatal("no write met the end of the disk")
			}
		})
	}
}

// With Reuse and Trim a start goes on from the kept workspace: the reserve has no part for a
// new one, and the volume opens on the full disk all the same.
func TestFullDiskWithTrim(t *testing.T) {
	disk := smallDisk(t, 48<<20)
	f := newFilled(t, disk)
	trimOn(&f.c)
	f.start()
	f.fill("large", 300<<10)
	reserve, _ := f.service.DiskReserve()
	t.Logf("%d files, %d bytes are free, the reserve is %d", len(f.files), freeIn(t, disk), reserve)
	for range 2 {
		if err := f.service.Close(); err != nil {
			t.Fatal(err)
		}
		f.start()
		f.holds("after the start", "")
	}
	for _, name := range slices.Collect(maps.Keys(f.files)) {
		if code := f.remove(name); code != fsapi.OK {
			t.Fatal(code)
		}
	}
}

// What can be repeated without end and frees nothing never uses the room of the next start,
// whoever repeats it (review of el5, F1). When it is all used up, a file that a client has
// open can still be removed, which is a rename and later an unlink (F4), and a real cut goes on.
func TestFullDiskLines(t *testing.T) {
	disk := smallDisk(t, 48<<20)
	f := newFilled(t, disk)
	f.start()
	f.fill("large", 300<<10)
	root := f.c.Storage.Root
	object := func(name string) fsapi.Attr {
		t.Helper()
		return *f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name, Unreferenced: true}).Attr
	}
	first := object("large0")
	h := f.ok(fsapi.Command{Operation: fsapi.Open, Object: first.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
	rename := func(from, to string) fsapi.Errno {
		return f.request(fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: from, Destination: root, NewName: to}).Code
	}
	names := []string{"large1", "other"}
	for what, again := range map[string]func(i int) fsapi.Errno{
		"write in place": func(int) fsapi.Errno {
			return f.request(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte{f.files["large0"][0]}}).Code
		},
		"same size": func(int) fsapi.Errno {
			return f.request(fsapi.Command{Operation: fsapi.Truncate, Object: first.Object, Size: first.Size}).Code
		},
		"rename": func(i int) fsapi.Errno { return rename(names[i%2], names[1-i%2]) },
	} {
		n := 0
		for ; ; n++ {
			if code := again(n); code == fsapi.NoSpace {
				break
			} else if code != fsapi.OK || n == 20000 {
				t.Fatalf("%s %d: %v", what, n, code)
			}
		}
		if n%2 == 1 && what == "rename" {
			f.files["other"] = f.files["large1"]
			delete(f.files, "large1")
		}
		t.Logf("%s: %d until NO_SPACE", what, n)
		f.startFits(what)
	}
	f.holds("used up", "")
	for name := range maps.Clone(f.files) {
		if code := rename(name, ".nfs"+name); code != fsapi.OK {
			t.Fatalf("the unlink of an open file, %s: %v", name, code)
		}
		if code := rename(".nfs"+name, name); code != fsapi.NoSpace {
			t.Fatalf("the way back: %v", code)
		}
		f.files[".nfs"+name] = f.files[name]
		delete(f.files, name)
	}
	f.startFits("every file renamed as by a client that has it open")
	if code := f.request(fsapi.Command{Operation: fsapi.Truncate, Object: first.Object, Size: 0}).Code; code != fsapi.OK {
		t.Fatalf("a real cut: %v", code)
	}
	f.files[".nfslarge0"] = nil
	for name := range maps.Clone(f.files) {
		if code := f.remove(name); code != fsapi.OK {
			t.Fatal(code)
		}
	}
	f.startFits("empty")
}
