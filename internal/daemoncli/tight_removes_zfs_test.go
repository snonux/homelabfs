package daemoncli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// tightRemoves is a case of TestZFSFullDatasets (task gl5, G3): something else took the space, the
// start is refused, --start-with-less-space lets it through, and files are removed until there
// is no room for a remove. Then the last block goes, the daemon stops, and with the space back an
// ordinary start has exactly what was not removed.
func tightRemoves(t *testing.T, dir string, tc smallCase, settle time.Duration) {
	t.Helper()
	const files = 120
	v := &smallVolume{smallCase: tc, t: t, c: zfsTailVolume(t, dir, filepath.Join(dir, "config.json")), settle: settle}
	l := v.open()
	for i := range files { // the small ones first: their removes give back least
		if v.size = 100; i >= files/2 {
			v.size = 24 << 10
		}
		if code := v.create(l, i); code != fsapi.OK {
			t.Fatalf("file %d: %v: take a larger quota", i, code)
		}
	}
	v.close(l)

	l = v.tightStart()
	left := v.free()
	removed, code := v.removeFrom(l, 0, files/4)
	t.Logf("%d files removed with %d bytes free before and %d after: %v", removed, left, v.free(), code)
	if removed == 0 {
		t.Error("no remove after the forced start")
	}
	stopped := code != fsapi.OK && code != fsapi.NoSpace
	for _, free := range []uint64{600 << 10, 320 << 10} { // a remove must leave 286 KiB
		if stopped {
			break
		}
		v.leave(free)
		before := v.free()
		var n int
		n, code = v.removeFrom(l, removed, files/4)
		removed += n
		t.Logf("%d more removed from %d bytes free to %d: %v", n, before, v.free(), code)
		stopped = code != fsapi.OK && code != fsapi.NoSpace
	}
	if !stopped {
		v.fillToTheLastBlock(dir)
		_, code = v.removeFrom(l, removed, 1)
		t.Logf("a remove with %d bytes free: %v", v.free(), code)
		if code != fsapi.NoSpace {
			t.Errorf("a remove without a free block: %v, want NO_SPACE", code)
		}
	}
	t.Logf("the stop with %d bytes free: %v", v.free(), l.close())
	v.exactlyTheRest(dir, removed, stopped)
}

// tightStart takes space until the ordinary start is refused, and starts with the flag. A start that
// ends in the middle leaves a part of a workspace, so each further one gets more room.
func (v *smallVolume) tightStart() *localService {
	v.t.Helper()
	for _, part := range []int64{70, 85, 97} {
		look := v.look()
		need := look.StartDisk
		v.leave(uint64(need * part / 100))
		l, err := v.tryOpen()
		if err == nil {
			v.close(l)
			v.t.Fatal("the ordinary start was not refused")
		}
		if !errors.Is(err, errStartRoom) {
			v.t.Fatal(err)
		}
		tight := *v
		tight.c.tightStart = true
		before := v.settled()
		low, stop := v.watch()
		l, err = tight.tryOpen()
		stop()
		v.t.Logf("a forced start with %d bytes free of the %d of its bound: %v", before, need, err)
		if err == nil {
			index := v.blocks(v.newest(), "index.db")
			v.margin(look, index/look.Frames, look.Index/look.Frames, int64(before)-int64(*low))
			return l
		}
	}
	v.t.Fatal("no forced start worked")
	return nil
}

// leave has something else take the space but for so many bytes.
func (v *smallVolume) leave(free uint64) {
	v.t.Helper()
	if err := os.Remove(v.others()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		v.t.Fatal(err)
	}
	if have := v.settled(); have > free {
		v.writeOthers(have - free)
	}
	v.settled()
}

// removeFrom removes up to n files and stops at the first that is refused.
func (v *smallVolume) removeFrom(l *localService, first, n int) (removed int, code fsapi.Errno) {
	v.t.Helper()
	for i := range min(n, v.made-first) {
		if code = v.ask(l, fsapi.Command{Operation: fsapi.Unlink, Parent: l.service.FrontendInfo().Root, Name: v.file(first + i)}).Code; code != fsapi.OK {
			return i, code
		}
	}
	return min(n, v.made-first), fsapi.OK
}

// exactlyTheRest gives the space back and starts as usual. With unsure the next remove failed in the
// middle and may have been done.
func (v *smallVolume) exactlyTheRest(dir string, removed int, unsure bool) {
	v.t.Helper()
	for _, name := range []string{v.others(), filepath.Join(dir, "ballast")} {
		if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			v.t.Fatal(err)
		}
	}
	v.t.Logf("%d bytes are free for the last start", v.settled())
	l := v.open()
	defer v.close(l)
	if removed == v.made {
		v.t.Error("no file is left to compare")
	}
	for i := range v.made {
		code := v.ask(l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: v.file(i), Unreferenced: true}).Code
		if gone := code == fsapi.NotFound; gone != (i < removed) && (!unsure || i != removed) {
			v.t.Errorf("file %d after %d removes: %v", i, removed, code)
		}
	}
	first := removed
	if unsure {
		first++
	}
	for i := first; i < v.made; i++ {
		data, _ := v.readFile(l, v.file(i))
		want := make([]byte, v.files[i])
		_, _ = v.data(i).Read(want)
		if string(data) != string(want) {
			v.t.Fatalf("file %d has other data than was acknowledged", i)
		}
	}
	v.t.Logf("%d files are gone and the other %d are as they were acknowledged", removed, v.made-removed)
}
