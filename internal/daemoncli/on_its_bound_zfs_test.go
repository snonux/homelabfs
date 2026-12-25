package daemoncli

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// boundHistory is a history whose frames in place leave much more in the index than a receipt (review
// of gl5, J1 and J2). It returns what checks that all of it is there.
type boundHistory func(v *smallVolume, l *localService) (check func(l *localService))

// onItsBound makes a case of TestZFSFullDatasets of such a history: the stop has just what the reserve
// keeps for it, and the start after it just what it asks for.
func onItsBound(do boundHistory) func(*testing.T, string, smallCase, time.Duration) {
	return func(t *testing.T, dir string, tc smallCase, settle time.Duration) {
		t.Helper()
		tc.copies = 1
		v := &smallVolume{smallCase: tc, t: t, c: zfsTailVolume(t, dir, filepath.Join(dir, "config.json")), settle: settle}
		l := v.open()
		check := do(v, l)
		const slack = 4 << 20 // of the stop, beside the index
		stop := uint64(slack + v.look().Index)
		v.leave(stop)
		before := v.free()
		if err := l.close(); err != nil {
			t.Fatalf("the stop with %d bytes free: %v", before, err)
		}
		t.Logf("the stop took %d of the %d bytes that were free", int64(before)-int64(v.settled()), before)

		look := v.look()
		v.leave(uint64(look.StartDisk))
		before = v.settled()
		tight := *v
		tight.c.tightStart = true // a few bytes less are free than were left
		low, done := v.watch()
		l, err := tight.tryOpen()
		done()
		if err != nil {
			t.Fatalf("the start with %d bytes free, and its bound is %d: %v", before, look.StartDisk, err)
		}
		check(l)
		index := v.blocks(v.newest(), "index.db")
		t.Logf("the start had %d bytes and took %d; index.db takes %d of its bound of %d", before, int64(before)-int64(*low), index, look.Index)
		if index > look.Index {
			t.Error("index.db takes more than its part")
		}
		v.margin(look, index/look.Frames, look.Index/look.Frames, int64(before)-int64(*low))
		// Its stop has no room of its own: something else goes first.
		v.leave(before + slack)
		v.close(l)
	}
}

// bytesInHoles writes a byte in each group of 64 blocks of files that are otherwise holes, and a
// second one in each, so that every page of the sums is written anew.
func bytesInHoles(v *smallVolume, l *localService) func(*localService) {
	const files, groups, group = 2, 100, 256 << 10
	r := rand.New(rand.NewPCG(7, 5))
	want := make([][]byte, files)
	for i := range want {
		want[i] = make([]byte, groups*group)
		made := send(v.t, l, fsapi.Command{Operation: fsapi.Create, Parent: l.service.FrontendInfo().Root, Name: pastName(i), Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		send(v.t, l, fsapi.Command{Operation: fsapi.Truncate, Object: made.Attr.Object, Size: groups * group})
		for round := range 2 {
			for _, g := range r.Perm(groups) {
				at := g*group + round*(8<<10)
				want[i][at] = byte(1 + round)
				send(v.t, l, fsapi.Command{Operation: fsapi.Write, Handle: made.Handle, Offset: int64(at), Data: want[i][at : at+1]})
			}
		}
	}
	return func(l *localService) {
		v.t.Helper()
		for i := range want {
			if data, _ := v.readFile(l, pastName(i)); !bytes.Equal(data, want[i]) {
				v.t.Fatalf("%s has other data than was acknowledged", pastName(i))
			}
		}
	}
}

// changedSymlinks makes symlinks with the longest names and texts and changes each once.
func changedSymlinks(v *smallVolume, l *localService) func(*localService) {
	const links = 400
	name := func(i int) string { return fmt.Sprintf("%04d%s", i, strings.Repeat("n", 251)) }
	text := func(i int) []byte { return bytes.Repeat([]byte{'a' + byte(i%26)}, 4095) }
	var all []fsapi.ObjectID
	for i := range links {
		made := send(v.t, l, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: l.service.FrontendInfo().Root, Name: name(i), Data: text(i)})
		all = append(all, made.Attr.Object)
	}
	group := uint32(300)
	for _, i := range rand.New(rand.NewPCG(7, 5)).Perm(links) {
		send(v.t, l, fsapi.Command{Operation: fsapi.Setattr, Object: all[i], Attributes: fsapi.Attributes{GID: &group}})
	}
	return func(l *localService) {
		v.t.Helper()
		for i := range links {
			at := send(v.t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: name(i), Unreferenced: true})
			got := send(v.t, l, fsapi.Command{Operation: fsapi.Readlink, Object: at.Attr.Object})
			if at.Attr.GID != group || !bytes.Equal(got.Data, text(i)) {
				v.t.Fatalf("symlink %d has group %d and a text of %d bytes", i, at.Attr.GID, len(got.Data))
			}
		}
	}
}
