package nfsdev

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// stuckVolume is an open volume whose journal is on a disk that can get stuck.
func stuckVolume(t *testing.T, dir string) (*Volume, *vfstest.Stuck) {
	t.Helper()
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := serviceConfig(m)
	if err != nil {
		t.Fatal(err)
	}
	v := &Volume{}
	if err = v.lockVolume(dir); err != nil {
		t.Fatal(err)
	}
	id, err := freshID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = v.openRoots(t.Context(), dir, id, ""); err != nil {
		t.Fatal(err)
	}
	disk := &vfstest.Stuck{Disk: v.roots[0], Release: make(chan struct{})}
	c.Source, c.Reservations = disk, v.roots[1]
	c.Workspace = fsservice.Workspace{ID: id, Data: v.roots[2], Journal: v.roots[3], Progress: v.roots[4]}
	if v.Service, err = fsservice.New(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	v.Info = v.Service.FrontendInfo()
	return v, disk
}

func requireKept(t *testing.T, dir string) {
	t.Helper()
	v, err := Open(t.Context(), dir)
	if err == nil {
		_ = v.Close()
		t.Fatal("the volume opens while the truncate still hangs")
	}
	for _, part := range []string{"volume in use", "a truncate of its journal has not returned"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("%v; want %q", err, part)
		}
	}
}

func requireFreed(t *testing.T, dir string) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		v, err := Open(t.Context(), dir)
		if err == nil {
			if err = v.Close(); err != nil {
				t.Fatal(err)
			}
			return
		}
		if time.Now().After(end) {
			t.Fatalf("the truncate has returned: %v", err)
		}
	}
}

func newVolumeDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "volume")
	if err := Init(t.Context(), dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestStuckUndoKeepsTheLock (gc5 review R2-B1): the store does not wait for the
// stuck disk, as one that had failed before does not either. Close returns, and
// yet nobody opens the volume before the truncate has returned.
func TestStuckUndoKeepsTheLock(t *testing.T) {
	t.Parallel()
	dir := newVolumeDir(t)
	v, disk := stuckVolume(t, dir)
	disk.Full.Store(true)
	r := fsapi.NewRequest(fsapi.Cred{})
	if err := v.Service.Dispatch(t.Context(), r, fsapi.Command{Operation: fsapi.Mkdir, Mount: v.Info.Volume, Parent: v.Info.Root, Name: "full", Mode: 0o700}); err != nil {
		t.Fatal(err)
	}
	if res, err := r.Completion().Wait(t.Context()); err != nil || res.Code == fsapi.OK {
		t.Fatalf("mkdir on the full disk: %v, %v", res.Code, err)
	}
	if err := v.Close(); !errors.Is(err, segment.ErrUndoRunning) {
		t.Fatalf("close: %v, want ErrUndoRunning", err)
	}
	requireKept(t, dir)
	close(disk.Release)
	requireFreed(t, dir)
}

// TestFailedOpenKeepsTheLock: the same for an open that failed, and beside an
// error of the store. Any other error frees the lock at once.
func TestFailedOpenKeepsTheLock(t *testing.T) {
	t.Parallel()
	dir := newVolumeDir(t)
	v := &Volume{}
	if err := v.lockVolume(dir); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	if err := v.closeAfter(fmt.Errorf("replay: %w", errors.Join(fsapi.IO, segment.UndoRunning{Done: done}))); err != nil {
		t.Fatal(err)
	}
	requireKept(t, dir)
	close(done)
	requireFreed(t, dir)
	if err := v.lockVolume(dir); err != nil {
		t.Fatal(err)
	}
	if err := v.closeAfter(fsapi.IO); err != nil {
		t.Fatal(err)
	}
	if err := v.lockVolume(dir); err != nil {
		t.Fatalf("after another error: %v", err)
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
}
