package daemoncli

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// TestZFSSmallFiles measures the bounds of the disk reserve (task el5,
// internal/fsservice/disk_reserve.go) on real ZFS. It runs only when HFS_ZFS_SMALL names the
// directory of an empty dataset, which it touches nothing outside of:
//
//	zfs create -o quota=96M -o recordsize=128K -o compression=off POOL/small
//	HFS_ZFS_SMALL=/POOL/small HFS_ZFS_SMALL_BYTES=4096 ./daemoncli.test -test.run '^TestZFSSmallFiles$' -test.v
//
// HFS_ZFS_SMALL_BYTES is the size of each file: 0 for empty ones, up to 64 MiB, and 4096
// without it. Take a new dataset for each run. It fills the volume with such files until a
// command is refused, stops, starts it on the full dataset, reads all back, stops, and prints
// what was used beside the bounds: for each object, each frame and the payload, and the sums.
// A sum over its bound means that the reserve did not hold here; a single line over its
// bound, that it would not hold for a volume with more of that. It fails for either, and says
// which. It leaves the volume there.
func TestZFSSmallFiles(t *testing.T) {
	dir := os.Getenv("HFS_ZFS_SMALL")
	if dir == "" {
		t.Skip("HFS_ZFS_SMALL names no dataset")
	}
	size := 4096
	if v := os.Getenv("HFS_ZFS_SMALL_BYTES"); v != "" {
		var err error
		if size, err = strconv.Atoi(v); err != nil || size < 0 || size > 64<<20 {
			t.Fatalf("HFS_ZFS_SMALL_BYTES=%s: want 0 to 67108864", v)
		}
	}
	// ZFS counts what was written or freed after a transaction group or two.
	fillSmallFiles(t, dir, size, 12*time.Second)
}

// nfsDefault opens a volume as nfs-serve does with 64 MiB.
func nfsDefault(v volumeIdentity) (fsservice.Config, error) {
	return nfsServiceConfig(v, nfsbudget.Default())
}

// smallVolume is a volume that fillSmallFiles measures.
type smallVolume struct {
	t      *testing.T
	c      Config
	size   int           // of each file
	settle time.Duration // until the free space no longer changes
	files  []int         // the acknowledged bytes of each acknowledged file
	bound  int64         // of the payload, by the size that each file has
}

// usage is what a volume takes at a moment when nothing is written.
type usage struct {
	free            uint64
	source          int64 // blocks of the journal
	index, payload  int64 // blocks in the newest workspace
	frames, objects int64
}

func fillSmallFiles(t *testing.T, dir string, size int, settle time.Duration) {
	t.Helper()
	config := filepath.Join(dir, "config.json")
	if _, err := os.Lstat(config); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s holds a volume already, or cannot be read (%v): take a new dataset", dir, err)
	}
	c := zfsTailVolume(t, dir, config)
	c.Metrics = true // so that the service counts its frames
	v := &smallVolume{t: t, c: c, size: size, settle: settle}
	empty := v.settled()
	l := v.open()
	v.fill(l)
	frames := v.frames(l)
	v.close(l)
	full := v.usage(frames)
	t.Logf("filled with %d files of %d bytes, %d frames: %d of %d bytes are free, %d were used for each file", len(v.files), size, frames, full.free, empty, (empty-min(empty, full.free))/uint64(len(v.files)))

	low, stop := v.watch()
	l = v.open()
	stop()
	started := v.settled()
	v.readAll(l)
	frames = v.frames(l)
	v.close(l)
	v.report(full, v.usage(frames), started, *low)
}

func (v *smallVolume) open() *localService {
	v.t.Helper()
	return openVolumeWith(v.t, v.c, nfsDefault)
}

func (v *smallVolume) close(l *localService) {
	v.t.Helper()
	if err := l.close(); err != nil {
		v.t.Fatal(err)
	}
}

// smallWrite is the largest write.
const smallWrite = 64 << 10

// data is what file i holds. It does not compress.
func (v *smallVolume) data(i int) *rand.ChaCha8 {
	var seed [32]byte
	binary.LittleEndian.PutUint64(seed[:], uint64(i)+1)
	return rand.NewChaCha8(seed)
}

func smallName(i int) string { return fmt.Sprintf("small-%05d", i) }

// ask sends a command and returns its answer, whatever it is.
func (v *smallVolume) ask(l *localService, cmd fsapi.Command) fsapi.Result {
	v.t.Helper()
	info := l.service.FrontendInfo()
	cmd.Mount = info.Volume
	if cmd.Handle != 0 {
		cmd.Generation = info.Generation
	}
	r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
	if err := l.service.Dispatch(v.t.Context(), r, cmd); err != nil {
		v.t.Fatal(err)
	}
	result, err := r.Completion().Wait(v.t.Context())
	if err != nil {
		v.t.Fatal(err)
	}
	return result
}

// fill makes files until a command is refused, and requires that the disk was the reason.
func (v *smallVolume) fill(l *localService) {
	v.t.Helper()
	for i := 0; ; i++ {
		made := v.ask(l, fsapi.Command{Operation: fsapi.Create, Parent: l.service.FrontendInfo().Root, Name: smallName(i), Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		code := made.Code
		if code == fsapi.OK {
			v.files = append(v.files, 0)
			code = v.write(l, i, made.Handle)
			v.bound += storage.PayloadDisk(int64(v.files[i]))
			send(v.t, l, fsapi.Command{Operation: fsapi.Release, Handle: made.Handle})
			send(v.t, l, fsapi.Command{Operation: fsapi.Forget, Object: made.Attr.Object, Count: 1})
		}
		if code != fsapi.OK {
			v.refused(l, i, code)
			return
		}
	}
}

func (v *smallVolume) write(l *localService, i int, h fsapi.OpenHandle) fsapi.Errno {
	v.t.Helper()
	data := v.data(i)
	for v.files[i] < v.size {
		b := make([]byte, min(v.size-v.files[i], smallWrite))
		_, _ = data.Read(b)
		if code := v.ask(l, fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: int64(v.files[i]), Data: b}).Code; code != fsapi.OK {
			return code
		}
		v.files[i] += len(b)
	}
	return fsapi.OK
}

func (v *smallVolume) refused(l *localService, i int, code fsapi.Errno) {
	v.t.Helper()
	reserve, known := l.service.DiskReserve()
	free := v.free()
	v.t.Logf("file %d: %v; %d bytes are free, the reserve is %d", i, code, free, reserve)
	if code != fsapi.NoSpace || !known || len(v.files) == 0 {
		v.t.Fatal("want NO_SPACE after some files")
	}
	// What the command itself takes is less than 1 MiB.
	if free > reserve+1<<20 {
		v.t.Fatal("the disk has room, so another limit of the volume was met first: take a smaller quota")
	}
}

func (v *smallVolume) readAll(l *localService) {
	v.t.Helper()
	for i, size := range v.files {
		at := send(v.t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: smallName(i), Unreferenced: true})
		if at.Attr.Size != int64(size) {
			v.t.Fatalf("file %d has %d bytes, %d were acknowledged", i, at.Attr.Size, size)
		}
		h := send(v.t, l, fsapi.Command{Operation: fsapi.Open, Object: at.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}).Handle
		data := v.data(i)
		for off := 0; off < size; off += smallWrite {
			want := make([]byte, min(size-off, smallWrite))
			_, _ = data.Read(want)
			if got := send(v.t, l, fsapi.Command{Operation: fsapi.Read, Handle: h, Offset: int64(off), Size: smallWrite}).Data; !bytes.Equal(got, want) {
				v.t.Fatalf("file %d differs at %d", i, off)
			}
		}
		send(v.t, l, fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
	v.t.Logf("the volume opened on the full dataset, and all %d files are as they were acknowledged", len(v.files))
}

// frames is what the bound counts: the frames of the journal, and those owed.
func (v *smallVolume) frames(l *localService) int64 {
	v.t.Helper()
	for _, h := range l.service.Status().History.Limits {
		if h.Name == "frames" {
			return h.Use
		}
	}
	v.t.Fatal("no count of the frames")
	return 0
}

func (v *smallVolume) free() uint64 {
	v.t.Helper()
	root, err := vfs.NewOS(v.t.Context(), v.c.VolumeDir)
	if err != nil {
		v.t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	space, err := root.Space(v.t.Context())
	if err != nil {
		v.t.Fatal(err)
	}
	return space.Free
}

// settled is the free space once it has not changed for settle.
func (v *smallVolume) settled() uint64 {
	v.t.Helper()
	free, since := v.free(), time.Now()
	for end := since.Add(10 * v.settle); time.Since(since) < v.settle; {
		if time.Now().After(end) {
			v.t.Fatal("the free space does not settle: does something else write to the dataset or its pool?")
		}
		time.Sleep(v.settle / 24)
		if now := v.free(); now != free {
			free, since = now, time.Now()
		}
	}
	return free
}

// watch notes the least free space until stop is called.
func (v *smallVolume) watch() (low *uint64, stop func()) {
	v.t.Helper()
	root, err := vfs.NewOS(v.t.Context(), v.c.VolumeDir)
	if err != nil {
		v.t.Fatal(err)
	}
	low = new(uint64)
	*low = v.free()
	ctx, cancel := context.WithCancel(v.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = root.Close() }()
		for ctx.Err() == nil {
			if space, err := root.Space(ctx); err == nil {
				*low = min(*low, space.Free)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return low, func() { cancel(); <-done }
}

// usage looks at a stopped volume.
func (v *smallVolume) usage(frames int64) usage {
	v.t.Helper()
	u := usage{free: v.settled(), frames: frames, objects: int64(len(v.files)) + 1} // and the root
	u.source = v.blocks(filepath.Join(v.c.VolumeDir, "source"), "")
	entries, err := os.ReadDir(workspacesDir(v.c))
	if err != nil {
		v.t.Fatal(err)
	}
	newest, at := "", time.Time{}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			v.t.Fatal(err)
		}
		if e.IsDir() && info.ModTime().After(at) {
			newest, at = filepath.Join(workspacesDir(v.c), e.Name()), info.ModTime()
		}
	}
	u.index, u.payload = v.blocks(newest, "index.db"), v.blocks(newest, "payload")
	return u
}

// blocks is what the files of that name below dir take, or all files and directories.
func (v *smallVolume) blocks(dir, name string) (sum int64) {
	v.t.Helper()
	if err := filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err != nil || name != "" && (e.IsDir() || e.Name() != name) {
			return err
		}
		info, err := e.Info()
		if err == nil {
			sum += info.Sys().(*syscall.Stat_t).Blocks * 512
		}
		return err
	}); err != nil {
		v.t.Fatal(err)
	}
	return sum
}

// report prints and checks. Everything that is neither journal, payload nor index counts for
// the objects: their directories and identities, what the file system keeps for each, and
// the little that a workspace has besides.
func (v *smallVolume) report(full, end usage, started, low uint64) {
	v.t.Helper()
	perFrame := fsservice.StartBound(1, 0, 0) - fsservice.StartBound(0, 0, 0)
	perObject := fsservice.StartBound(0, 1, 0) - fsservice.StartBound(0, 0, 0)
	journal := end.source - full.source
	all := int64(full.free) - int64(end.free)
	objects := all - end.index - end.payload - journal
	var b strings.Builder
	over := 0
	line := func(what string, used, bound int64) {
		note := ""
		if used > bound {
			note, over = "  MORE THAN THE BOUND", over+1
		}
		_, _ = fmt.Fprintf(&b, "\n%-34s %12d %12d %4d %%%s", what, used, bound, used*100/bound, note)
	}
	_, _ = fmt.Fprintf(&b, "\n%-34s %12s %12s", "bytes", "used", "bound")
	line("for each object", objects/end.objects, perObject)
	line("for each frame (index.db)", end.index/end.frames, perFrame)
	line("payload", end.payload, v.bound)
	lines := over
	bound := fsservice.StartBound(full.frames, full.objects, v.bound)
	line("sum: the start, when it was ready", int64(full.free)-int64(started), bound)
	line("sum: the start, at its most", int64(full.free)-int64(low), bound)
	line("sum: start and stop, no journal", all-journal, fsservice.StartBound(end.frames, end.objects, v.bound))
	_, _ = fmt.Fprintf(&b, "\n%d objects, %d frames; the start and stop took %d: index.db %d, payload %d, journal %d, all else %d", end.objects, end.frames, all, end.index, end.payload, journal, objects)
	v.t.Log(b.String())
	switch sums := over - lines; {
	case sums > 0:
		v.t.Errorf("%d sums are over their bound: the reserve does not hold here", sums)
	case lines > 0:
		v.t.Errorf("the sums hold here, but %d single bounds do not", lines)
	}
}
