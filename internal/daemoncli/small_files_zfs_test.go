package daemoncli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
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
	fillSmallFiles(t, dir, smallCase{size: size}, zfsSettle)
}

// zfsSettle is longer than ZFS takes to count what was written or freed: a transaction group
// or two.
const zfsSettle = 12 * time.Second

// TestZFSFullDatasets runs all cases in one call, each on a dataset of its own that it makes
// itself below the one that HFS_ZFS_FULL names. It needs the right to create, mount and
// snapshot datasets there, so usually root, and 4 GiB free in the pool:
//
//	zfs create POOL/el5
//	HFS_ZFS_FULL=POOL/el5 ./daemoncli.test -test.run '^TestZFSFullDatasets$' -test.v
//
// It destroys nothing: everything is below POOL/el5/run-TIME, which its log names.
//
// The reserve knows nothing of copies: with copies=2 all takes twice as much, so the start on
// the full dataset may have no room. There the bounds are doubled, a start that fails is
// only told, and the dataset gets a larger quota to show that all data is there. Records of
// 1 MiB are not covered either: the end of each file takes a whole one. There a line over its
// bound is only told as well.
func TestZFSFullDatasets(t *testing.T) {
	parent := os.Getenv("HFS_ZFS_FULL")
	if parent == "" {
		t.Skip("HFS_ZFS_FULL names no dataset")
	}
	run := parent + "/run-" + time.Now().UTC().Format("20060102-150405")
	zfs(t, "create", "-o", "recordsize=128K", "-o", "compression=off", run)
	t.Logf("all is below %s; when you have read this: zfs destroy -r %s", run, run)
	margins := &marginTable{}
	t.Cleanup(func() { margins.print(t) }) // after all cases
	for _, tc := range zfsCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			begin := time.Now()
			defer func() { t.Logf("the case took %v", time.Since(begin).Round(time.Second)) }()
			tc.margins = margins
			tc.onDataset(t, run+"/"+tc.name)
		})
	}
}

func zfsCases() []smallCase {
	const large = 4 << 20
	return []smallCase{
		{name: "empty"},
		{name: "4k", size: 4096},
		{name: "4k-long-names", size: 4096, nameLen: 250},
		{name: "empty-long-names", nameLen: 250},
		{name: "large", size: large + 5000},
		{name: "larger", size: 5 * large, quota: 160},
		{name: "large-records-8k", size: large + 5000, record: "8K"},
		{name: "large-records-16k", size: large + 5000, record: "16K"},
		{name: "large-records-1m", size: large + 5000, record: "1M", uncovered: true},
		{name: "4k-copies-2", size: 4096, copies: 2, uncovered: true},
		{name: "large-copies-2", size: large + 5000, copies: 2, uncovered: true},
		{name: "4k-snapshot", size: 4096, snapshot: true},
		{name: "large-snapshot", size: large + 5000, snapshot: true},
		{name: "last-block", size: large + 5000, run: reallyFull},
		{name: "last-block-snapshot", size: large + 5000, run: reallyFull, snapshot: true},
		{name: "in-place-bytes", history: 1, quota: 48},
		{name: "in-place-bytes-kill", history: 1, quota: 48, kill: true},
		{name: "in-place-mixed", history: smallWrite},
		{name: "in-place-mixed-kill", history: smallWrite, kill: true},
		{name: "in-place-holes", run: onItsBound(bytesInHoles), quota: 160},
		{name: "in-place-symlinks", run: onItsBound(changedSymlinks)},
		{name: "cut-files", cut: true, size: 128 << 10},
		{name: "cut-files-compressed", cut: true, size: 128 << 10, compression: "on"},
		{name: "tight-removes", run: tightRemoves, quota: 64},
	}
}

// onDataset makes the dataset of the case and runs it there.
func (tc smallCase) onDataset(t *testing.T, dataset string) {
	t.Helper()
	quota := cmp.Or(tc.quota, 96) * max(tc.copies, 1)
	args := []string{"create", "-o", fmt.Sprintf("quota=%dM", quota), "-o", fmt.Sprintf("copies=%d", max(tc.copies, 1))}
	if tc.record != "" {
		args = append(args, "-o", "recordsize="+tc.record)
	}
	if tc.compression != "" {
		args = append(args, "-o", "compression="+tc.compression)
	}
	zfs(t, append(args, dataset)...)
	tc.says = func() string {
		return strings.Join(strings.Fields(zfs(t, "get", "-H", "-p", "-o", "property,value", "used,referenced,compression,compressratio", dataset)), " ")
	}
	tc.takeSnapshot = func() { zfs(t, "snapshot", dataset+"@full") }
	tc.moreRoom = func() { zfs(t, "set", fmt.Sprintf("quota=%dM", 3*quota), dataset) }
	dir := strings.TrimSpace(zfs(t, "get", "-H", "-o", "value", "mountpoint", dataset))
	if !filepath.IsAbs(dir) {
		t.Fatalf("%s has no mountpoint: %q", dataset, dir)
	}
	if tc.run != nil {
		tc.run(t, dir, tc, zfsSettle)
		return
	}
	fillSmallFiles(t, dir, tc, zfsSettle)
}

func zfs(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "zfs", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("zfs %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// nfsDefault opens a volume as nfs-serve does with 64 MiB.
func nfsDefault(v volumeIdentity) (fsservice.Config, error) {
	return nfsServiceConfig(v, nfsbudget.Default())
}

// smallCase is what fillSmallFiles fills a dataset with, and what it does then.
type smallCase struct {
	name    string
	size    int    // of each file
	nameLen int    // of each name, 0: short
	copies  int    // the property of the dataset, 0: 1
	quota   int    // of the dataset in MiB, without copies, 0: 96
	record  string // the recordsize of the dataset, "": 128K
	// uncovered: the reserve is known not to hold for such a dataset, so what does not is told
	// and no failure.
	uncovered bool
	// snapshot: when the volume is full a snapshot is taken and every file removed, which
	// gives nothing back.
	snapshot bool
	// history: a random history in place with writes of up to so many bytes, and no more files
	// than a few (in_place_zfs_test.go); with kill it runs in a daemon that gets SIGKILL.
	history int
	kill    bool
	// cut: each file is cut after it was written.
	cut         bool
	compression string // of the dataset, "": off
	// run is another program than fillSmallFiles.
	run func(*testing.T, string, smallCase, time.Duration)

	margins                *marginTable  // may be nil
	says                   func() string // what ZFS says of the dataset; may be nil
	takeSnapshot, moreRoom func()        // may be nil, then nothing holds what is removed
	beforeStart            func()        // may be nil; for the test of this program
}

// smallVolume is a volume that fillSmallFiles measures.
type smallVolume struct {
	smallCase
	t      *testing.T
	c      Config
	settle time.Duration // until the free space no longer changes
	files  []int         // the acknowledged bytes of each acknowledged file
	made   int           // how many files there ever were
	past   *history      // instead of files
}

// usage is what a volume takes at a moment when nothing is written.
type usage struct {
	free           uint64
	source         int64 // blocks of the journal
	index, payload int64 // blocks in the newest workspace
	look           fsservice.JournalLook
}

func fillSmallFiles(t *testing.T, dir string, tc smallCase, settle time.Duration) {
	t.Helper()
	config := filepath.Join(dir, "config.json")
	if _, err := os.Lstat(config); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s holds a volume already, or cannot be read (%v): take a new dataset", dir, err)
	}
	c := zfsTailVolume(t, dir, config)
	tc.copies = max(tc.copies, 1)
	v := &smallVolume{smallCase: tc, t: t, c: c, settle: settle}
	empty := v.settled()
	if !v.fillAndStop() {
		return
	}
	full := v.usage()
	t.Logf("filled with %d files, %d frames: %d of %d bytes are free, %d were used for each file", v.made, full.look.Frames, full.free, empty, (empty-min(empty, full.free))/uint64(v.made))
	v.sector()

	if v.beforeStart != nil {
		v.beforeStart()
	}
	low, stop := v.watch()
	begin := time.Now()
	l, err := v.tryOpen()
	stop()
	if err != nil {
		v.failed("the start on the full dataset", err)
		return
	}
	v.t.Logf("the start on the full dataset took %v", time.Since(begin).Round(time.Millisecond))
	started := v.settled()
	v.readAll(l)
	if err := l.close(); err != nil {
		v.failed("the stop after the start on the full dataset", err)
		return
	}
	v.report(full, v.usage(), started, *low)
	if v.history == 0 { // for a history the one start is what is asked, and it can take minutes on a slow disk
		v.opensOnAndOn()
	}
}

// fillAndStop leaves a full volume without a daemon. False: the stop failed, and that is told.
func (v *smallVolume) fillAndStop() bool {
	v.t.Helper()
	if v.history != 0 {
		return v.live()
	}
	l := v.open()
	v.fill(l)
	if v.snapshot {
		v.removeAll(l)
	}
	if err := l.close(); err != nil {
		v.failed("the stop on the full dataset", err)
		return false
	}
	return true
}

// workspacesOf is the names of the volume's workspaces.
func workspacesOf(t *testing.T, c Config) (ids []string) {
	t.Helper()
	entries, err := os.ReadDir(workspacesDir(c))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			ids = append(ids, e.Name())
		}
	}
	return ids
}

// opensOnAndOn starts the full volume twice more, now with remove_old_workspaces (task fl5): the
// start that was measured had it off, so that it gave no space back. The first of these finds
// two workspaces and room for none, so it must remove the older one and wait for its space,
// which a snapshot does not give back. The second needs the space of what the first removed
// beside the commands, which may still be on its way.
func (v *smallVolume) opensOnAndOn() {
	v.t.Helper()
	v.c.RemoveOldWorkspaces = true
	defer func() { v.t.Logf("%d bytes are free in the end", v.free()) }()
	for i := range 2 {
		begin, before := time.Now(), v.free()
		l, err := v.tryOpen()
		if err != nil && (v.snapshot || v.uncovered) {
			v.t.Logf("start %d more was refused with %d bytes free before it, as a snapshot or copies allow: %v", i+1, before, err)
			return
		}
		if err != nil {
			v.t.Fatalf("start %d more on the full dataset: %v", i+1, err)
		}
		took := time.Since(begin)
		l.old.work.Wait()
		removed, kept := l.old.counts()
		if i == 1 {
			v.readAll(l)
		}
		v.close(l)
		v.t.Logf("start %d more: %d bytes are free after its stop", i+1, v.free())
		if removed == nil || *removed == 0 || *kept != 0 || len(workspacesOf(v.t, v.c)) != 1 {
			v.t.Fatalf("start %d more: %v removed, %q are there", i+1, removed, workspacesOf(v.t, v.c))
		}
		v.t.Logf("start %d more took %v with %d bytes free before it, and %d older workspaces were removed", i+1, took.Round(time.Millisecond), before, *removed)
	}
}

// failed tells what had no room, and shows that all data is there once there is some.
func (v *smallVolume) failed(what string, err error) {
	v.t.Helper()
	if v.uncovered {
		v.t.Logf("%s had no room, which is known for such a dataset: %v", what, err)
	} else {
		v.t.Errorf("%s: %v", what, err)
	}
	if v.moreRoom == nil {
		return
	}
	v.moreRoom()
	v.settled()
	l := v.open()
	v.readAll(l)
	v.close(l)
	v.t.Log("that was with a larger quota")
}

func (v *smallVolume) open() *localService {
	v.t.Helper()
	return openVolumeWith(v.t, v.c, nfsDefault)
}

// tryOpen is open for a start that may be refused.
func (v *smallVolume) tryOpen() (*localService, error) {
	l, err := openLocalWith(v.t.Context(), v.c, nfsDefault)
	for end := time.Now().Add(5 * time.Second); errors.Is(err, syscall.EWOULDBLOCK) && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
		l, err = openLocalWith(v.t.Context(), v.c, nfsDefault)
	}
	return l, err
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

// file is the name of file i.
func (v *smallVolume) file(i int) string {
	name := fmt.Sprintf("small-%05d", i)
	return name + strings.Repeat("n", max(0, v.nameLen-len(name)))
}

// removeAll removes every file of the full volume with a snapshot that keeps its blocks, and
// prints what a remove takes beside its part of the reserve.
func (v *smallVolume) removeAll(l *localService) {
	v.t.Helper()
	if v.takeSnapshot != nil {
		v.takeSnapshot()
	}
	before := v.settled()
	for i := range v.files {
		if code := v.ask(l, fsapi.Command{Operation: fsapi.Unlink, Parent: l.service.FrontendInfo().Root, Name: v.file(i)}).Code; code != fsapi.OK {
			v.t.Fatalf("remove %d of %d on the full volume: %v", i, len(v.files), code)
		}
	}
	after := v.settled()
	each := (int64(before) - int64(after)) / int64(len(v.files))
	v.t.Logf("removed all %d files with a snapshot: %d bytes for each, the bound is %d (below 0: something was given back)", len(v.files), each, fsservice.RemoveBound)
	// A few files share a rewritten record; the fixed part of the reserve is for that.
	if each > fsservice.RemoveBound && int64(before)-int64(after) > 1<<20 {
		v.t.Error("a remove takes more than its bound")
	}
	v.files = nil
}

// sector prints what the smallest file takes. It tells the sector size of the pool, on which
// the cost of an object depends: 512 bytes and 4 KiB differ a lot.
func (v *smallVolume) sector() {
	v.t.Helper()
	found := errors.New("found")
	err := filepath.WalkDir(v.c.VolumeDir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.Name() != "identity.json" {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		v.t.Logf("an identity.json of %d bytes takes %d on disk", info.Size(), info.Sys().(*syscall.Stat_t).Blocks*512)
		return found
	})
	if !errors.Is(err, found) {
		v.t.Fatal("no identity.json: ", err)
	}
}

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
		if code := v.create(l, i); code != fsapi.OK {
			v.refused(l, i, code)
			return
		}
	}
}

// create makes file i and writes it until a command is refused.
func (v *smallVolume) create(l *localService, i int) fsapi.Errno {
	v.t.Helper()
	made := v.ask(l, fsapi.Command{Operation: fsapi.Create, Parent: l.service.FrontendInfo().Root, Name: v.file(i), Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	if made.Code != fsapi.OK {
		return made.Code
	}
	v.files, v.made = append(v.files, 0), v.made+1
	code := v.write(l, i, made.Handle)
	if v.cut && code == fsapi.OK {
		code = v.cutFile(l, i, made)
	}
	send(v.t, l, fsapi.Command{Operation: fsapi.Release, Handle: made.Handle})
	send(v.t, l, fsapi.Command{Operation: fsapi.Forget, Object: made.Attr.Object, Count: 1})
	return code
}

func (v *smallVolume) write(l *localService, i int, h fsapi.OpenHandle) fsapi.Errno {
	v.t.Helper()
	data, size := v.data(i), v.size
	if v.cut {
		size -= i % 8 * 5000
	}
	for v.files[i] < size {
		b := make([]byte, min(size-v.files[i], smallWrite))
		_, _ = data.Read(b)
		if code := v.ask(l, fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: int64(v.files[i]), Data: b}).Code; code != fsapi.OK {
			return code
		}
		v.files[i] += len(b)
	}
	return fsapi.OK
}

// cutFile cuts file i in one of four ways: to a byte, to a half, to a block, and to nothing with a
// byte written after that. What remains is the beginning of its data.
func (v *smallVolume) cutFile(l *localService, i int, made fsapi.Result) fsapi.Errno {
	v.t.Helper()
	to := []int{1, v.files[i] / 2, 4096, 0}[i%4]
	if code := v.ask(l, fsapi.Command{Operation: fsapi.Truncate, Object: made.Attr.Object, Size: int64(to)}).Code; code != fsapi.OK {
		return code
	}
	if v.files[i] = to; to != 0 {
		return fsapi.OK
	}
	b := make([]byte, 1)
	_, _ = v.data(i).Read(b)
	code := v.ask(l, fsapi.Command{Operation: fsapi.Write, Handle: made.Handle, Data: b}).Code
	if code == fsapi.OK {
		v.files[i] = 1
	}
	return code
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
	if v.past != nil {
		v.past.check(v, l)
		return
	}
	for i, size := range v.files {
		at := send(v.t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: v.file(i), Unreferenced: true})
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

// look reads the journal of the stopped volume, as a start does for its bound.
func (v *smallVolume) look() fsservice.JournalLook {
	v.t.Helper()
	id, err := inspectVolume(v.c)
	if err != nil {
		v.t.Fatal(err)
	}
	fc, err := nfsDefault(id)
	if err != nil {
		v.t.Fatal(err)
	}
	look, err := readSource(v.t.Context(), v.c, fc)
	if err != nil {
		v.t.Fatal(err)
	}
	return look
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
func (v *smallVolume) usage() usage {
	v.t.Helper()
	if out, err := exec.Command("sync").CombinedOutput(); err != nil {
		v.t.Fatalf("sync: %v: %s", err, out)
	}
	u := usage{free: v.settled(), look: v.look()}
	u.source = v.blocks(filepath.Join(v.c.VolumeDir, "source"), "")
	newest := v.newest()
	u.index, u.payload = v.blocks(newest, "index.db"), v.blocks(newest, "payload")
	return u
}

// newest is the directory of the newest workspace.
func (v *smallVolume) newest() string {
	v.t.Helper()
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
	return newest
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
