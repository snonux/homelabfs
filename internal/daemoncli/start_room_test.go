//go:build linux

package daemoncli

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/oldspace/oldspacetest"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// onSmallDisk moves the volume to a tmpfs of its own.
func onSmallDisk(t *testing.T, c Config, size string) {
	t.Helper()
	away := c.VolumeDir + ".away"
	if err := os.Rename(c.VolumeDir, away); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(c.VolumeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mount("tmpfs", c.VolumeDir, "tmpfs", 0, "mode=0700,size="+size); err != nil {
		t.Skipf("no tmpfs: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Unmount(c.VolumeDir, syscall.MNT_DETACH) })
	if out, err := exec.Command("cp", "-a", away+"/.", c.VolumeDir).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// namesIn is every name with its size and time of change.
func namesIn(t *testing.T, dir string) (names []string) {
	t.Helper()
	if err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		i, err := e.Info()
		if err == nil {
			names = append(names, fmt.Sprint(path, i.Size(), i.ModTime().UnixNano()))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return names
}

// Over NFS, on a real small disk: a client that fills the volume gets NOSPC and not IO, reads
// and removes go on, nfs-status names the reserve, and the daemon starts again on the same
// disk. When others take that room too, the start says how much it needs and changes nothing.
func TestNFSOnAFullDisk(t *testing.T) {
	withTestLoopback(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	onSmallDisk(t, c, "48m")
	_, stop := startNFSServe(t, file)
	r := &retryingClient{t: t, addr: c.NFSListen}
	client := dialRPC(t, c.NFSListen)
	root := client.mountRoot(t)
	r.c = client
	create := be32(opaque(opaque(nil, root), []byte("big")), 0)
	for range 6 {
		create = be32(create, 0)
	}
	body, err := client.call(100003, 3, 8, create)
	if err != nil || len(body) < 12 || binary.BigEndian.Uint32(body) != 0 {
		t.Fatalf("CREATE: %v %x", err, body)
	}
	handle := body[12 : 12+binary.BigEndian.Uint32(body[8:])]
	write := func(n int) uint32 {
		data := slices.Repeat([]byte{byte(n + 1)}, 32<<10)
		args := binary.BigEndian.AppendUint64(opaque(nil, handle), uint64(n*len(data)))
		return r.status(7, opaque(be32(be32(args, uint32(len(data))), 2), data), 1e10)
	}
	acked, status := 0, uint32(0)
	for ; acked < 2000 && status == 0; acked++ {
		status = write(acked)
	}
	acked--
	const noSpace = 28
	t.Logf("%d writes of 32 KiB, then status %d", acked, status)
	if status != noSpace || acked < 50 {
		t.Fatal("want NFS3ERR_NOSPC")
	}
	intact := func(when string) {
		t.Helper()
		for n := range acked {
			args := be32(binary.BigEndian.AppendUint64(opaque(nil, handle), uint64(n*32<<10)), 32<<10)
			body, err := r.c.call(100003, 3, 6, args)
			if err != nil || len(body) < 4 || binary.BigEndian.Uint32(body) != 0 || body[len(body)-1] != byte(n+1) || len(body) < 32<<10 {
				t.Fatalf("%s: read %d: %v, %d bytes", when, n, err, len(body))
			}
		}
	}
	intact("full")
	if n := readNFS(t, c); n.ReserveBytes == nil || *n.ReserveBytes < 4<<20 || *n.ReserveBytes > 48<<20 {
		t.Fatalf("reserve: %v", n.ReserveBytes)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	startsAgain(t, c, file, r, root, &handle, intact)
}

// startsAgain is the second half of the test above.
func startsAgain(t *testing.T, c Config, file string, r *retryingClient, root []byte, handle *[]byte, intact func(string)) {
	t.Helper()
	ballast := filepath.Join(c.VolumeDir, "ballast")
	free := freeOf(t, c.VolumeDir)
	if err := os.WriteFile(ballast, make([]byte, free-(3<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	before := namesIn(t, c.VolumeDir)
	_, err := openLocalWith(t.Context(), c, nfsDefault)
	if !errors.Is(err, errStartRoom) || !strings.Contains(err.Error(), "a start needs up to") || !strings.Contains(err.Error(), "an older build filled this volume") {
		t.Fatalf("a start on a full disk: %v", err)
	}
	t.Log(err)
	if after := namesIn(t, c.VolumeDir); !slices.Equal(before, after) {
		t.Fatalf("the refused start changed the volume: %d names before, %d after", len(before), len(after))
	}
	if err := os.Remove(ballast); err != nil {
		t.Fatal(err)
	}
	_, stop := startNFSServe(t, file)
	r.c = dialRPC(t, c.NFSListen)
	r.c.mountRoot(t)
	body, err := r.c.call(100003, 3, 3, opaque(opaque(nil, root), []byte("big"))) // LOOKUP
	if err != nil || len(body) < 8 || binary.BigEndian.Uint32(body) != 0 {
		t.Fatalf("LOOKUP after the start: %v %x", err, body)
	}
	*handle = body[8 : 8+binary.BigEndian.Uint32(body[4:])]
	intact("after the start")
	if st := r.status(12, opaque(opaque(nil, root), []byte("big")), 1e10); st != 0 {
		t.Fatalf("REMOVE: %d", st)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// Without an NFS budget nothing asks: serve and mount start as before.
func TestStartRoomOnlyWithTheReserve(t *testing.T) {
	c := trimVolume(t)
	old := startSpace
	t.Cleanup(func() { startSpace = old })
	asked := 0
	startSpace = func(context.Context, *vfs.OS) (vfs.Space, error) { asked++; return vfs.Space{Total: 1, Free: 0}, nil }
	closeTrimVolume(t, openTrimVolume(t, c))
	if asked != 0 {
		t.Fatal("serve asked for the space")
	}
	if _, err := openLocalWith(t.Context(), c, nfsDefault); !errors.Is(err, errStartRoom) || asked != 1 {
		t.Fatalf("%v, asked %d times", err, asked)
	}
}

// The largest volume with an NFS budget, all of it in files of one byte more than a record,
// needs less than what counts as plenty.
func TestPlentyIsEnough(t *testing.T) {
	if most := fsservice.StartBound(nfsbudget.ReplayFrames, nfsbudget.StorageOperations, storage.MostPayloadDisk(nfsbudget.StorageOperations, nfsbudget.MaxLogicalBytes), nfsbudget.StorageOperations, nfsbudget.Budget{LogicalBytes: nfsbudget.MaxLogicalBytes}.JournalBytes()); most > plentyFree {
		t.Fatalf("a start can need %d bytes", most)
	}
}

// The program that measures the bounds on ZFS by hand (TestZFSSmallFiles), on a small tmpfs.
func TestSmallFilesOnAFullDisk(t *testing.T) {
	for _, tc := range []struct {
		smallCase
		disk string
	}{
		{smallCase{name: "empty"}, "16m"}, {smallCase{name: "4k", size: 4096}, "16m"}, {smallCase{name: "large", size: 3<<20 + 5000}, "40m"},
		{smallCase{name: "long names", nameLen: 250}, "16m"}, {smallCase{name: "removed", size: 4096, snapshot: true}, "16m"},
		{smallCase{name: "no room", size: 4096, copies: 2, uncovered: true}, "16m"},
		{smallCase{name: "cut", size: 128 << 10, cut: true}, "32m"},
		{smallCase{name: "in place", history: 1}, "12m"}, {smallCase{name: "in place, mixed", history: smallWrite}, "16m"},
		{smallCase{name: "in place, killed", history: 1, kill: true}, "12m"}, {smallCase{name: "in place, mixed, killed", history: smallWrite, kill: true}, "16m"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := syscall.Mount("tmpfs", dir, "tmpfs", 0, "mode=0700,size="+tc.disk); err != nil {
				t.Skipf("no tmpfs: %v", err)
			}
			t.Cleanup(func() { _ = syscall.Unmount(dir, syscall.MNT_DETACH) })
			if tc.copies > 1 { // as if the start took more than the reserve
				ballast := filepath.Join(dir, "ballast")
				tc.beforeStart = func() {
					if err := os.WriteFile(ballast, make([]byte, freeOf(t, dir)-(1<<20)), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				tc.moreRoom = func() {
					if err := os.Remove(ballast); err != nil {
						t.Fatal(err)
					}
				}
			}
			fillSmallFiles(t, dir, tc.smallCase, 0)
		})
	}
}

// The case of TestZFSFullDatasets after a forced start, on a tmpfs.
func TestTightRemovesToTheLastBlock(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mount("tmpfs", dir, "tmpfs", 0, "mode=0700,size=48m"); err != nil {
		t.Skipf("no tmpfs: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Unmount(dir, syscall.MNT_DETACH) })
	tightRemoves(t, dir, smallCase{}, 0)
}

// The cases of TestZFSFullDatasets whose stop and start have just their bounds, on a tmpfs.
func TestHistoriesOnTheirBounds(t *testing.T) {
	for name, do := range map[string]boundHistory{"holes": bytesInHoles, "symlinks": changedSymlinks} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := syscall.Mount("tmpfs", dir, "tmpfs", 0, "mode=0700,size=160m"); err != nil {
				t.Skipf("no tmpfs: %v", err)
			}
			t.Cleanup(func() { _ = syscall.Unmount(dir, syscall.MNT_DETACH) })
			onItsBound(do)(t, dir, smallCase{name: name}, 0)
		})
	}
}

// The cases of TestZFSFullDatasets with the last block, on a tmpfs that refuses the rename of a
// removal as ZFS does. A tmpfs has no snapshots.
func TestReallyFullDisk(t *testing.T) {
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return oldspacetest.Full{FS: f} }
	defer func() { oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f } }()
	dir := t.TempDir()
	if err := syscall.Mount("tmpfs", dir, "tmpfs", 0, "mode=0700,size=48m"); err != nil {
		t.Skipf("no tmpfs: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Unmount(dir, syscall.MNT_DETACH) })
	reallyFull(t, dir, smallCase{size: 1<<20 + 5000}, 0)
}

// A person can let a start through that only the bound refuses (review of el5, F3), by a flag
// that the refusal names. The start then works or runs out of space in the middle; the
// acknowledged data is there in both cases, and opens with room.
func TestStartWithLessSpace(t *testing.T) {
	const files = 40
	c := trimVolume(t)
	onSmallDisk(t, c, "64m")
	l := openVolumeWith(t, c, nfsDefault)
	putTailFiles(t, l, 0, files)
	closeTrimVolume(t, l)
	closeTrimVolume(t, swept(t, c)) // so that no start below finds a workspace to remove
	ballast := filepath.Join(c.VolumeDir, "ballast")
	worked, failed := 0, 0
	for free := uint64(100 << 10); free < 3<<20; free += 400 << 10 {
		if err := os.WriteFile(ballast, make([]byte, freeOf(t, c.VolumeDir)-free), 0o600); err != nil {
			t.Fatal(err)
		}
		before := namesIn(t, c.VolumeDir)
		_, err := openLocalWith(t.Context(), c, nfsDefault)
		if !errors.Is(err, errStartRoom) || !strings.Contains(err.Error(), "--"+tightStartFlag) {
			t.Fatalf("%d bytes are free: %v", free, err)
		}
		if !slices.Equal(before, namesIn(t, c.VolumeDir)) {
			t.Fatal("the refused start changed the volume")
		}
		tight := c
		tight.tightStart = true
		if l, err := openLocalWith(t.Context(), tight, nfsDefault); err == nil {
			worked++
			readTailFiles(t, l, files)
			if err := l.close(); err != nil {
				t.Fatal(err)
			}
		} else {
			failed++
			t.Logf("%d bytes: %.200v", free, err)
		}
		if err := os.Remove(ballast); err != nil {
			t.Fatal(err)
		}
		l := swept(t, c)
		checkTailFiles(t, l, files)
		closeTrimVolume(t, l)
	}
	t.Logf("%d starts worked, %d ran out of space", worked, failed)
	if worked == 0 || failed == 0 {
		t.Fatal("want both")
	}
}

// readTailFiles is checkTailFiles with no reference and no pin, which need space.
func readTailFiles(t *testing.T, l *localService, n int) {
	t.Helper()
	for i := range n {
		name, data := tailFile(i)
		o := send(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: name, Unreferenced: true})
		h := send(t, l, fsapi.Command{Operation: fsapi.Open, Object: o.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}).Handle
		if got := send(t, l, fsapi.Command{Operation: fsapi.Read, Handle: h, Size: 1 << 16}); !bytes.Equal(got.Data, data) {
			t.Fatalf("%s: %d bytes", name, len(got.Data))
		}
		send(t, l, fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
}

func TestStartWithLessSpaceIsForNFSServe(t *testing.T) {
	for _, args := range [][]string{{"serve"}, {"mount"}, {"nfs-supervise"}, {"nfs-serve", "--refuse-all"}} {
		_, err := parseVolumeFlags(append(args, "--config", "/x", "--disposable-validation", "--"+tightStartFlag), io.Discard)
		if err == nil || !strings.Contains(err.Error(), tightStartFlag) {
			t.Errorf("%v: %v", args, err)
		}
	}
	v, err := parseVolumeFlags([]string{"nfs-serve", "--config", "/x", "--disposable-validation"}, io.Discard)
	if err != nil || v.tightStart {
		t.Fatal(v, err)
	}
	if v, err = parseVolumeFlags([]string{"nfs-serve", "--config", "/x", "--disposable-validation", "--" + tightStartFlag}, io.Discard); err != nil || !v.tightStart {
		t.Fatal(v, err)
	}
}
