package daemoncli

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/oldspace"
)

// reallyFull is a case of TestZFSFullDatasets for a dataset without a single free block (third
// look at fl5, H1), where ZFS refuses each rename and each new file. The volume leaves three
// workspaces with remove_old_workspaces off: the last one, which LAST names, and two that could
// go. Then something else fills the dataset, and a start with the key must begin its removal
// without a rename. With a snapshot nothing comes back, so that start is refused. All the
// same nothing may be taken for what it is not, and with a larger quota the volume opens.
func reallyFull(t *testing.T, dir string, tc smallCase, settle time.Duration) {
	t.Helper()
	c := zfsTailVolume(t, dir, filepath.Join(dir, "config.json"))
	v := &smallVolume{smallCase: tc, t: t, c: c, settle: settle}
	l := v.open()
	for i := range 2 {
		if code := v.create(l, i); code != fsapi.OK {
			t.Fatalf("file %d: %v: take a larger quota", i, code)
		}
	}
	v.close(l)
	for range 2 {
		v.close(v.open())
	}
	old := workspacesOf(t, c)
	if len(old) != 3 {
		t.Fatalf("%q are there, want 3", old)
	}
	whole := map[string]int{}
	for _, id := range old {
		whole[id] = v.names(id)
	}
	if v.snapshot && v.takeSnapshot != nil {
		v.takeSnapshot()
	}
	v.fillToTheLastBlock(dir)

	v.c.RemoveOldWorkspaces = true
	l, err := v.startsUntilRoom()
	v.begunOrWhole(whole)
	switch {
	case err == nil:
		l.old.work.Wait()
	case v.snapshot:
		t.Logf("refused, as a snapshot allows: %v", err)
		if v.moreRoom == nil {
			return
		}
		v.moreRoom()
		v.settled()
		if l, err = v.tryOpen(); err != nil {
			t.Fatalf("with a larger quota: %v", err)
		}
		l.old.work.Wait()
	default:
		t.Fatalf("nothing holds the space of two old workspaces: %v", err)
	}
	v.readAll(l)
	v.close(l)
	if have := workspacesOf(t, c); len(have) != 1 {
		t.Errorf("%q are there in the end, want one", have)
	}
}

// startsUntilRoom starts twice at most: ZFS may give the space of what the first removed back
// only after its limit.
func (v *smallVolume) startsUntilRoom() (l *localService, err error) {
	v.t.Helper()
	for i := range 2 {
		begin, before := time.Now(), v.free()
		l, err = v.tryOpen()
		v.t.Logf("start %d with the key and %d bytes free took %v; %d workspaces are there: %v", i+1, before, time.Since(begin).Round(time.Millisecond), len(workspacesOf(v.t, v.c)), err)
		if err == nil || !errors.Is(err, errStartRoom) {
			return l, err
		}
		v.settled()
	}
	return l, err
}

// names is how many files and directories the workspace id has, while nothing removes it.
func (v *smallVolume) names(id string) int {
	v.t.Helper()
	n, gone := v.namesNow(id)
	if gone != nil {
		v.t.Fatal(gone)
	}
	return n
}

// namesNow is names beside a removal, which goes on after the start that serves: a directory may
// go between its name and the look into it. Such a one does not count, so that the workspace has
// fewer names than before, and the walk goes on; a workspace that is gone as a whole has -1. gone
// is the last error of that kind.
func (v *smallVolume) namesNow(id string) (n int, gone error) {
	v.t.Helper()
	if err := filepath.WalkDir(filepath.Join(workspacesDir(v.c), id), func(_ string, _ os.DirEntry, err error) error {
		switch {
		case err == nil:
			n++
			return nil
		case errors.Is(err, os.ErrNotExist):
			n-- // WalkDir named the directory once before it looked into it
			gone = err
			return nil
		}
		return err
	}); err != nil {
		v.t.Fatal(err)
	}
	return n, gone
}

// begunOrWhole requires that each workspace that is there and was before has all its names, or says
// that its removal began. The names are counted before the look for the mark: a removal that
// begins in between has its mark by then, and one without a mark is found.
func (v *smallVolume) begunOrWhole(whole map[string]int) {
	v.t.Helper()
	for _, id := range workspacesOf(v.t, v.c) {
		dir := filepath.Join(workspacesDir(v.c), id)
		had, old := whole[id]
		have, _ := v.namesNow(id)
		begun := present(filepath.Join(dir, oldspace.Removing)) || !present(filepath.Join(dir, "progress"))
		if old {
			v.t.Logf("workspace %s has %d of %d names, its removal began: %v", id, have, had, begun)
		}
		if old && have != had && !begun && have > 1 {
			v.t.Errorf("a part of %s is gone and nothing says so", id)
		}
	}
}

// fillToTheLastBlock takes all space with a file beside the volume, until twice in turn not a
// byte more is accepted, and tells what such a dataset still allows.
func (v *smallVolume) fillToTheLastBlock(dir string) {
	v.t.Helper()
	probe := filepath.Join(dir, "probe")
	for _, name := range []string{probe, filepath.Join(dir, "unlinked")} {
		if err := os.WriteFile(name, []byte("probe"), 0o600); err != nil {
			v.t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "removed"), 0o700); err != nil {
		v.t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "ballast"))
	if err != nil {
		v.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	fill := func() (all int64) {
		for size := 1 << 20; size >= 512; {
			b := make([]byte, size)
			_, _ = rand.Read(b)
			n, err := f.Write(b)
			all += int64(n)
			if err == nil {
				err = f.Sync()
			}
			if err != nil && !slices.ContainsFunc([]error{syscall.ENOSPC, syscall.EDQUOT}, func(full error) bool { return errors.Is(err, full) }) {
				v.t.Fatal(err)
			}
			if err != nil {
				size /= 2
			}
		}
		return all
	}
	for none, rounds := 0, 0; none < 2; rounds++ {
		if rounds > 20 {
			v.t.Fatal("the dataset does not get full: does something else free space in it?")
		}
		if fill() == 0 {
			none++
		} else {
			none = 0
		}
		v.settled()
	}
	v.t.Logf("%d bytes are free on the full dataset; a rename there: %v; a new file: %v; an unlink: %v; an rmdir: %v", v.free(),
		os.Rename(probe, probe+".new"), os.WriteFile(filepath.Join(dir, "new"), nil, 0o600), os.Remove(filepath.Join(dir, "unlinked")), os.Remove(filepath.Join(dir, "removed")))
	fill() // what the last two gave back
}
