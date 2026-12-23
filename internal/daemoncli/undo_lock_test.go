package daemoncli

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// getStuck gives an open volume a service whose journal is on a disk that can
// get stuck, in a workspace of its own.
func getStuck(t *testing.T, c Config, local *localService) *vfstest.Stuck {
	t.Helper()
	if err := local.service.Close(); err != nil {
		t.Fatal(err)
	}
	v, err := inspectVolume(c)
	if err != nil {
		t.Fatal(err)
	}
	fc, err := serviceConfig(v)
	if err != nil {
		t.Fatal(err)
	}
	id, err := freshID()
	if err != nil {
		t.Fatal(err)
	}
	paths, parents := workspacePaths(c, id.String())
	for _, name := range append(parents, paths[2:]...) {
		if err = createPrivate(name); err != nil {
			t.Fatal(err)
		}
	}
	var fresh []*vfs.OS
	for _, name := range paths[2:] {
		root, err := vfs.NewOS(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		fresh = append(fresh, root)
	}
	disk := &vfstest.Stuck{Disk: local.roots[0], Release: make(chan struct{})}
	fc.Source, fc.Reservations = disk, local.roots[1]
	fc.Workspace = fsservice.Workspace{ID: id, Data: fresh[0], Journal: fresh[1], Progress: fresh[2]}
	local.roots = append(local.roots, fresh...)
	if local.service, err = fsservice.New(t.Context(), fc); err != nil {
		t.Fatal(err)
	}
	return disk
}

func requireKept(t *testing.T, c Config) {
	t.Helper()
	l, err := openLocal(t.Context(), c)
	if err == nil {
		_ = l.close()
		t.Fatal("the volume opens while the truncate still hangs")
	}
	for _, part := range []string{"exclusive volume lifecycle", "a truncate of its journal has not returned"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("%v; want %q", err, part)
		}
	}
	if !volumeHeld(c) {
		t.Error("the supervisor takes the volume for free")
	}
}

func requireFreed(t *testing.T, c Config) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		l, err := openLocal(t.Context(), c)
		if err == nil {
			if err = l.close(); err != nil {
				t.Fatal(err)
			}
			return
		}
		if time.Now().After(end) {
			t.Fatalf("the truncate has returned: %v", err)
		}
	}
}

// TestStuckUndoKeepsTheLifecycleLock (gc5 review R2-B1): the store does not wait
// for the stuck disk, as one that had failed before does not either. The close
// returns, and yet nobody opens the volume before the truncate has returned.
func TestStuckUndoKeepsTheLifecycleLock(t *testing.T) {
	c, _ := fixtureConfig(t)
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	local, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	disk := getStuck(t, c, local)
	disk.Full.Store(true)
	info := local.service.FrontendInfo()
	r := fsapi.NewRequest(fsapi.Cred{})
	if err = local.service.Dispatch(t.Context(), r, fsapi.Command{Operation: fsapi.Mkdir, Mount: info.Volume, Parent: info.Root, Name: "full", Mode: 0o700}); err != nil {
		t.Fatal(err)
	}
	if res, err := r.Completion().Wait(t.Context()); err != nil || res.Code == fsapi.OK {
		t.Fatalf("mkdir on the full disk: %v, %v", res.Code, err)
	}
	if err = local.close(); !errors.Is(err, segment.ErrUndoRunning) {
		t.Fatalf("close: %v, want ErrUndoRunning", err)
	}
	requireKept(t, c)
	close(disk.Release)
	requireFreed(t, c)
}

// TestFailedStartKeepsTheLifecycleLock: the same for a start that failed, and
// beside an error of the store.
func TestFailedStartKeepsTheLifecycleLock(t *testing.T) {
	c, _ := fixtureConfig(t)
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	lock, err := lockVolume(c)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	local := &localService{lock: lock}
	if err = local.closeAfter(fmt.Errorf("recover: %w", errors.Join(fsapi.IO, segment.UndoRunning{Done: done}))); err != nil {
		t.Fatal(err)
	}
	requireKept(t, c)
	close(done)
	requireFreed(t, c)
}
