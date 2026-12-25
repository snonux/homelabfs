//go:build linux

package daemoncli

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// After a forced start all files can be removed, or the volume stops for want of space. In both
// cases the next start has exactly what was not removed (task gl5, G3).
func TestRemovesAfterAForcedStart(t *testing.T) {
	const files = 40
	forced := 0
	for free := uint64(500 << 10); free < 3<<20; free += 500 << 10 {
		c := trimVolume(t)
		onSmallDisk(t, c, "64m")
		l := openVolumeWith(t, c, nfsDefault)
		putTailFiles(t, l, 0, files)
		closeTrimVolume(t, l)
		ballastTo(t, c, free)
		tight := c
		tight.tightStart = true
		l, err := openLocalWith(t.Context(), tight, nfsDefault) // the last ones have just enough room
		if err != nil {
			continue
		}
		forced++
		root, removed := l.service.FrontendInfo().Root, 0
		code := fsapi.OK
		for ; removed < files; removed++ {
			name, _ := tailFile(removed)
			if code = codeOf(t, l, fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: name}); code != fsapi.OK {
				break
			}
		}
		left := freeOf(t, c.VolumeDir)
		t.Logf("%d KiB: %d files removed, then %v and %d KiB free; the stop: %.100v", free>>10, removed, code, left>>10, l.close())
		if removed == 0 {
			t.Errorf("%d KiB: no remove", free>>10)
		}
		ballastTo(t, c, 32<<20)
		l = openVolumeWith(t, c, nfsDefault)
		root = l.service.FrontendInfo().Root
		for i := range files {
			name, _ := tailFile(i)
			got := codeOf(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name, Unreferenced: true})
			// A remove that failed in the middle may be in the journal.
			if gone := got == fsapi.NotFound; gone != (i < removed) && i != removed {
				t.Errorf("%d KiB: %s after %d removes: %v", free>>10, name, removed, got)
			}
		}
		closeTrimVolume(t, l)
	}
	if forced == 0 {
		t.Fatal("no forced start worked")
	}
}

// Without the flag the commit and the stop keep their room, and with it a remove may use that,
// also when the start had enough.
func TestOnlyTheFlagGivesTheStopsRoom(t *testing.T) {
	for _, flag := range []bool{false, true} {
		c := trimVolume(t)
		onSmallDisk(t, c, "64m")
		l := openVolumeWith(t, c, nfsDefault)
		putTailFiles(t, l, 0, 2)
		closeTrimVolume(t, l)
		c.tightStart = flag
		l = openVolumeWith(t, c, nfsDefault)
		ballastTo(t, c, 1<<20)
		want := map[bool]fsapi.Errno{false: fsapi.NoSpace, true: fsapi.OK}[flag]
		name, _ := tailFile(0)
		if code := codeOf(t, l, fsapi.Command{Operation: fsapi.Unlink, Parent: l.service.FrontendInfo().Root, Name: name}); code != want {
			t.Errorf("with the flag %v: a remove: %v, want %v", flag, code, want)
		}
		closeTrimVolume(t, l)
	}
}

// What a person can do with a volume that no longer starts on its disk though all its files are gone,
// since the bound of a start counts the whole history (docs/spec/Durability/05-full-dataset.md, "A volume
// that no longer starts"). Without trim; the last stop had 1.2 MiB, or no room, so that it failed.
func TestTheWaysOutOfAVolumeWithoutFiles(t *testing.T) {
	for _, left := range []uint64{1200 << 10, 0} {
		t.Run(fmt.Sprint(left>>10, " KiB"), func(t *testing.T) {
			t.Parallel()
			c := emptiedByForce(t, left)
			if _, err := openLocalWith(t.Context(), c, nfsDefault); !errors.Is(err, errStartRoom) {
				t.Fatalf("an ordinary start on the same disk: %v", err)
			}
			other := copyVolume(t, c) // a disk with room
			takesFiles(t, other)

			remove := c
			remove.RemoveOldWorkspaces = true
			l, err := openLocalWith(t.Context(), remove, nfsDefault)
			t.Logf("with remove_old_workspaces on the same disk: %.200v", err)
			if (err == nil) != (left != 0) {
				t.Errorf("a start with remove_old_workspaces after a stop with %d bytes: %v", left, err)
			}
			if err == nil {
				closeTrimVolume(t, l)
			}
			ballastTo(t, c, 40<<20) // a larger quota
			takesFiles(t, c)
		})
	}
}

const goneFiles = 40

// emptiedByForce removes all files of a volume after a forced start, and stops it with so much left.
func emptiedByForce(t *testing.T, left uint64) Config {
	t.Helper()
	c := trimVolume(t)
	onSmallDisk(t, c, "64m")
	l := openVolumeWith(t, c, nfsDefault)
	putTailFiles(t, l, 0, goneFiles)
	closeTrimVolume(t, l)
	tight := c
	tight.tightStart = true
	l = openVolumeWith(t, tight, nfsDefault)
	for i := range goneFiles {
		name, _ := tailFile(i)
		send(t, l, fsapi.Command{Operation: fsapi.Unlink, Parent: l.service.FrontendInfo().Root, Name: name})
	}
	ballastTo(t, c, left)
	t.Logf("the stop with %d bytes: %.100v", left, l.close())
	ballastTo(t, c, left)
	return c
}

// takesFiles: no removed file is back, and new ones can be made.
func takesFiles(t *testing.T, c Config) {
	t.Helper()
	l := openVolumeWith(t, c, nfsDefault)
	defer closeTrimVolume(t, l)
	for i := range goneFiles {
		name, _ := tailFile(i)
		if code := codeOf(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: name, Unreferenced: true}); code != fsapi.NotFound {
			t.Errorf("%s: %v", name, code)
		}
	}
	putTailFiles(t, l, goneFiles, 2)
}
