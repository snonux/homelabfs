package fsservice

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestUsedBytesByHand counts the sizes by hand: with holes, with names that share a file,
// with files that were renamed over or removed while they are open.
func TestUsedBytesByHand(t *testing.T) {
	f := setup(t, "sim")
	f.c.Limits.LogicalBytes = 1 << 20
	f.c.Reclamation = localPolicy(t, f)
	f.start()
	root := f.c.Storage.Root
	base, known := f.service.UsedBytes()
	if !known {
		t.Fatal("not known after the start")
	}
	want := func(when string, n uint64) {
		t.Helper()
		if got, _ := f.service.UsedBytes(); got != base+n {
			t.Fatalf("%s: %d, want %d", when, got-base, n)
		}
	}
	write := func(h fsapi.OpenHandle, at int64, n int) fsapi.Errno {
		return f.request(fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: at, Data: make([]byte, n)}).Code
	}
	wrote := func(h fsapi.OpenHandle, at int64, n int) {
		t.Helper()
		assertCode(t, fsapi.Result{Code: write(h, at, n)}, fsapi.OK)
	}
	gone := func(r fsapi.Result) {
		f.release(r.Handle)
		f.ok(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
	}
	a, b := f.create(root, "a"), f.create(root, "b")
	want("empty files", 0)
	wrote(a.Handle, 0, 1000)
	wrote(b.Handle, 0, 500)
	want("two writes", 1500)
	wrote(a.Handle, 200, 100)
	want("a write inside", 1500)
	wrote(a.Handle, 1<<16, 10)
	want("a write behind a hole", 1<<16+10+500)
	f.ok(fsapi.Command{Operation: fsapi.Truncate, Handle: a.Handle, Size: 1 << 19})
	want("a longer file", 1<<19+500)
	f.ok(fsapi.Command{Operation: fsapi.Truncate, Handle: a.Handle, Size: 700})
	want("a shorter file", 1200)
	f.ok(fsapi.Command{Operation: fsapi.LinkOp, Object: a.Attr.Object, Destination: root, NewName: "a2"})
	want("a second name", 1200)

	f.ok(fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: "a", Destination: root, NewName: "b"})
	want("renamed over an open file", 1200)
	wrote(b.Handle, 0, 600)
	want("a write to the file without a name", 1300)
	gone(b)
	want("that file is reclaimed", 700)

	if code := write(a.Handle, 1<<20-10, 100); code != fsapi.NoSpace && code != fsapi.Quota {
		t.Fatalf("a write over the limit: %v", code)
	}
	want("a write over the limit", 700)
	if code := f.request(fsapi.Command{Operation: fsapi.Truncate, Handle: a.Handle, Size: 1 << 21}).Code; code == fsapi.OK {
		t.Fatal("a truncate over the limit")
	}
	want("a truncate over the limit", 700)

	f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: "b"})
	want("one of two names removed", 700)
	f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: "a2"})
	want("no name, but open", 700)
	gone(a)
	want("all reclaimed", 0)
}

// TestUsedBytesInRandomVolumes holds the sum to STATFS after every random command of small
// volumes, whose disk refuses writes and is cut, also inside a commit, and after each start.
func TestUsedBytesInRandomVolumes(t *testing.T) {
	for i := range 4 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			m := newVolumeModel(100 + 3*i)
			m.setup(t)
			same := func() {
				t.Helper()
				got, known := m.service.UsedBytes()
				if want := m.usedBytes(); !known || int64(got) != want {
					m.fail("used %d (%v), statfs %d", got, known, want)
				}
			}
			same()
			for range 6 {
				m.disk.refuse([]int{0, 10, 60}[m.r.IntN(3)])
				for range 120 {
					m.steps(1, false)
					if m.disk.dead() {
						break
					}
					same()
				}
				m.stop(m.r.IntN(2) == 0)
				same()
			}
		})
	}
}

// TestUsedBytesOfABlockedVolume: every point of the journal at which a write can fail. The
// number stays one of the two that the volume can have, and a start says which.
func TestUsedBytesOfABlockedVolume(t *testing.T) {
	for at := 1; ; at++ {
		f := setup(t, "sim")
		n := 0
		f.c.Segment.Failpoint = func(string) error {
			if n++; n == at {
				return fsapi.IO
			}
			return nil
		}
		s, err := New(t.Context(), f.c)
		if err != nil {
			continue
		}
		f.service = s
		armed := n
		h := f.request(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: "a", Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		before, _ := s.UsedBytes()
		if h.Code != fsapi.OK {
			if before != 0 {
				t.Errorf("point %d: %d bytes without a file", at, before)
			}
			continue
		}
		code := f.request(fsapi.Command{Operation: fsapi.Write, Handle: h.Handle, Data: make([]byte, 300)}).Code
		if after, known := s.UsedBytes(); !known || after != before && after != before+300 || code == fsapi.OK && after != before+300 {
			t.Errorf("point %d: %v, %d and then %d", at, code, before, after)
		}
		if n < at {
			t.Logf("%d points, %d of them in the start", at-1, armed)
			return
		}
	}
}
