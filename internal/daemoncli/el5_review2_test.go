//go:build linux

package daemoncli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
)

// Attacks of the second look at el5 (164e2ad9).

// ballastTo leaves free bytes on the volume's disk.
func ballastTo(t *testing.T, c Config, free uint64) {
	t.Helper()
	name := filepath.Join(c.VolumeDir, "ballast")
	if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if have := freeOf(t, c.VolumeDir); have > free {
		if err := os.WriteFile(name, make([]byte, have-free), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// codeOf is send for a command that may fail.
func codeOf(t *testing.T, l *localService, cmd fsapi.Command) fsapi.Errno {
	t.Helper()
	info := l.service.FrontendInfo()
	cmd.Mount = info.Volume
	if cmd.Operation == fsapi.RenameOp {
		cmd.DestinationMount = info.Volume
	}
	r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
	if err := l.service.Dispatch(t.Context(), r, cmd); err != nil {
		return fsapi.IO // a blocked volume
	}
	result, err := r.Completion().Wait(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return result.Code
}

// A person tries --start-with-less-space again and again on a disk that nobody enlarges. What
// each try leaves stays there. Between the tries an ordinary start says that there is no room,
// and changes nothing. A try that works serves removes until something fails. In the end there
// is room: every file is there whose remove was not acknowledged, and no other but the one
// whose remove failed.
func TestReviewEl5TightStartsInARow(t *testing.T) {
	const files = 40
	for _, trim := range []bool{false, true} {
		for _, free := range []uint64{300 << 10, 1200 << 10, 2 << 20, 2600 << 10, 4 << 20} {
			t.Run(fmt.Sprintf("trim %v %d KiB", trim, free>>10), func(t *testing.T) {
				t.Parallel()
				c := trimVolume(t)
				onSmallDisk(t, c, "64m")
				l := openVolumeWith(t, c, nfsDefault)
				putTailFiles(t, l, 0, files)
				closeTrimVolume(t, l)
				c.Trim = trim // from now on: no workspace is kept yet
				ballastTo(t, c, free)
				removed, unsure, worked, failed, refused := 0, -1, 0, 0, 0
				for range 4 {
					before := namesIn(t, c.VolumeDir)
					if l, err := openLocalWith(t.Context(), c, nfsDefault); errors.Is(err, errStartRoom) {
						refused++
						if after := namesIn(t, c.VolumeDir); len(after) != len(before) {
							t.Fatal("the refused start changed the volume")
						}
					} else if err == nil { // with trim the workspace is kept now
						closeTrimVolume(t, l)
					}
					tight := c
					tight.tightStart = true
					l, err := openLocalWith(t.Context(), tight, nfsDefault)
					if err != nil {
						failed++
						continue
					}
					worked++
					for n := 0; n < 3 && unsure < 0; n++ {
						name, _ := tailFile(removed)
						switch code := codeOf(t, l, fsapi.Command{Operation: fsapi.Unlink, Parent: l.service.FrontendInfo().Root, Name: name}); code {
						case fsapi.OK:
							removed++
						case fsapi.NoSpace:
							n = 3
						default:
							unsure = removed
						}
					}
					if err := l.close(); err != nil {
						t.Logf("the stop: %.150v", err)
					}
				}
				t.Logf("%d tries worked, %d failed, %d ordinary starts were refused; %d files removed, unsure %d; %d bytes are free", worked, failed, refused, removed, unsure, freeOf(t, c.VolumeDir))
				ballastTo(t, c, 1<<40)
				if err := syscall.Mount("", c.VolumeDir, "", syscall.MS_REMOUNT, "size=256m"); err != nil {
					t.Fatal(err)
				}
				l = openVolumeWith(t, c, nfsDefault)
				for i := range files {
					name, _ := tailFile(i)
					code := codeOf(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: name, Unreferenced: true})
					if i != unsure && (code == fsapi.OK) != (i >= removed) {
						t.Errorf("file %d: %v, %d were removed", i, code, removed)
					}
				}
				putTailFiles(t, l, 0, removed) // back, so that all are read
				if unsure < 0 {
					checkTailFiles(t, l, files)
				}
				closeTrimVolume(t, l)
			})
		}
	}
}

// The text says of a forced start that works: "The volume serves reads and removes". Whoever
// has no more space needs the removes.
func TestReviewEl5G3_NoRemoveAfterAForcedStart(t *testing.T) {
	const files = 100
	c := trimVolume(t)
	onSmallDisk(t, c, "64m")
	l := openVolumeWith(t, c, nfsDefault)
	putTailFiles(t, l, 0, files)
	closeTrimVolume(t, l)
	served, removes := 0, 0
	for free := uint64(1 << 20); ; free += 512 << 10 {
		ballastTo(t, c, free)
		if l, err := openLocalWith(t.Context(), c, nfsDefault); err == nil {
			t.Logf("with %d KiB an ordinary start goes on", free>>10)
			closeTrimVolume(t, l)
			break
		}
		tight := c
		tight.tightStart = true
		l, err := openLocalWith(t.Context(), tight, nfsDefault)
		if err != nil {
			continue
		}
		served++
		name, _ := tailFile(served)
		code := codeOf(t, l, fsapi.Command{Operation: fsapi.Unlink, Parent: l.service.FrontendInfo().Root, Name: name})
		t.Logf("%d KiB: started, %d KiB are left, a remove: %v; the stop: %.100v", free>>10, freeOf(t, c.VolumeDir)>>10, code, l.close())
		if code == fsapi.OK {
			removes++
		}
	}
	if served == 0 || removes < served {
		t.Errorf("%d forced starts worked, and a remove in %d of them", served, removes)
	}
}

// A volume between this build and an older one, by hand: HFS_EL5_DIR is a directory, and
// HFS_EL5_PHASE what to do with the volume in it. "make" and "check" are for this build, "old"
// is for a test binary of an older commit with this file.
func TestEl5ByHandWithAnOlderBuild(t *testing.T) {
	dir, phase := os.Getenv("HFS_EL5_DIR"), os.Getenv("HFS_EL5_PHASE")
	if dir == "" {
		t.Skip("HFS_EL5_DIR names no directory")
	}
	config, acked := filepath.Join(dir, "config.json"), filepath.Join(dir, "acked")
	var c Config
	n := 0
	if phase == "make" {
		c = zfsTailVolume(t, dir, config)
	} else {
		text, err := os.ReadFile(config)
		if err == nil {
			err = json.Unmarshal(text, &c)
		}
		if err != nil {
			t.Fatal(err)
		}
		if text, err = os.ReadFile(acked); err == nil {
			_, err = fmt.Sscan(string(text), &n)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	free := freeOf(t, dir)
	l, err := openLocalWith(t.Context(), c, func(v volumeIdentity) (fsservice.Config, error) { return nfsServiceConfig(v, nfsbudget.Default()) })
	t.Logf("%s: %d files, %d bytes were free, the start: %.250v", phase, n, free, err)
	if err != nil {
		return
	}
	root := l.service.FrontendInfo().Root
	for i := range n { // without a reference, which needs space
		name, data := tailFile(i)
		at := send(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name, Unreferenced: true})
		h := send(t, l, fsapi.Command{Operation: fsapi.Open, Object: at.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}).Handle
		if got := send(t, l, fsapi.Command{Operation: fsapi.Read, Handle: h, Size: 1 << 16}); !bytes.Equal(got.Data, data) {
			t.Fatalf("%s: %d bytes", name, len(got.Data))
		}
		send(t, l, fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
	if phase != "check" {
		name, _ := tailFile(n) // the one that was refused in the middle
		_ = codeOf(t, l, fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: name})
		for ; n < 1000; n++ {
			name, data := tailFile(n)
			info := l.service.FrontendInfo()
			r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
			if err := l.service.Dispatch(t.Context(), r, fsapi.Command{Operation: fsapi.Create, Mount: info.Volume, Parent: info.Root, Name: name, Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}); err != nil {
				t.Fatal(err)
			}
			made, _ := r.Completion().Wait(t.Context())
			code := made.Code
			if code == fsapi.OK {
				code = codeOf(t, l, fsapi.Command{Operation: fsapi.Write, Handle: made.Handle, Generation: info.Generation, Data: data})
			}
			if code != fsapi.OK {
				t.Logf("file %d: %v, %d bytes are free, the service is %v", n, code, freeOf(t, dir), l.service.State())
				break
			}
			_ = codeOf(t, l, fsapi.Command{Operation: fsapi.Release, Handle: made.Handle, Generation: info.Generation})
		}
		if err := os.WriteFile(acked, fmt.Append(nil, n), 0o600); err != nil {
			t.Log("acked: ", n, err)
		}
	}
	t.Logf("the stop: %.200v", l.close())
}
