//go:build linux

package daemoncli

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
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
	if !errors.Is(err, errStartRoom) || !strings.Contains(err.Error(), "a start needs up to") {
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
	if most := fsservice.StartBound(nfsbudget.ReplayFrames, nfsbudget.StorageOperations, storage.MostPayloadDisk(nfsbudget.StorageOperations, nfsbudget.MaxLogicalBytes)); most > plentyFree {
		t.Fatalf("a start can need %d bytes", most)
	}
}

// The program that measures the bounds on ZFS by hand (TestZFSSmallFiles), on a small tmpfs.
func TestSmallFilesOnAFullDisk(t *testing.T) {
	for _, tc := range []struct {
		size int
		disk string
	}{{0, "16m"}, {4096, "16m"}, {3<<20 + 5000, "40m"}} {
		t.Run(fmt.Sprint(tc.size), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := syscall.Mount("tmpfs", dir, "tmpfs", 0, "mode=0700,size="+tc.disk); err != nil {
				t.Skipf("no tmpfs: %v", err)
			}
			t.Cleanup(func() { _ = syscall.Unmount(dir, syscall.MNT_DETACH) })
			fillSmallFiles(t, dir, tc.size, 0)
		})
	}
}
