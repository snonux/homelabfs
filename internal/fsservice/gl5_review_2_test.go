//go:build linux

package fsservice

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// Attacks of the second look at gl5 (4fe8fc69). TestReviewGl5bK<N>_* are its findings, red until
// settled; the others are guards.

// A model of the largest size that each file ever had, beside a volume that is stopped, killed,
// built anew from the journal, and whose files are renamed, linked and removed on the way. Both the
// running volume and a reading of the journal count exactly what the model does.
func TestReviewGl5bTheLargestSizeEver(t *testing.T) {
	type file struct {
		id         fsapi.ObjectID
		size, most int64
	}
	for seed := range uint64(2) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(seed, 61))
			first := newFilled(t, smallDisk(t, 160<<20))
			first.start()
			f, root := first.fixture, first.c.Storage.Root
			files, next, starts := map[string]*file{}, 0, 0
			compare := func(when string) {
				t.Helper()
				want := int64(0)
				for _, x := range files {
					want += storage.PayloadKept(x.size, x.most)
				}
				look, err := ReadJournal(t.Context(), f.c)
				if err != nil {
					t.Fatal(err)
				}
				if got := f.service.disk.payload; got.now != want || look.PayloadNow != want || got.peak != look.PayloadPeak {
					t.Fatalf("%s: the volume counts %d, the journal %d, the model %d; at their most %d and %d", when, got.now, look.PayloadNow, want, got.peak, look.PayloadPeak)
				}
			}
			pick := func() (string, *file) {
				for name, x := range files {
					return name, x
				}
				return "", nil
			}
			for i := range 300 {
				name, x := pick()
				switch k := r.IntN(12); {
				case k < 3 || x == nil:
					name = fmt.Sprint("f", next)
					next++
					o := f.create(root, name)
					files[name] = &file{id: o.Attr.Object}
					f.ok(fsapi.Command{Operation: fsapi.Release, Handle: o.Handle})
					f.ok(fsapi.Command{Operation: fsapi.Forget, Object: o.Attr.Object, Count: 1})
				case k < 6:
					h := f.ok(fsapi.Command{Operation: fsapi.Open, Object: x.id, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
					off, n := r.Int64N(x.size+1), 1+r.Int64N([]int64{10, 5000, 64 << 10}[r.IntN(3)])
					f.ok(fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: off, Data: make([]byte, n)})
					f.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
					x.size = max(x.size, off+n)
				case k < 9:
					x.size = []int64{0, 1, r.Int64N(x.size + 1), x.size + r.Int64N(200<<10)}[r.IntN(4)]
					f.ok(fsapi.Command{Operation: fsapi.Truncate, Object: x.id, Size: x.size})
				case k == 9: // over another one or to a new name
					to := fmt.Sprint("g", r.IntN(4))
					f.ok(fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: name, Destination: root, NewName: to})
					delete(files, name)
					files[to] = x
				case k == 10 && r.IntN(3) == 0:
					f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: name})
					delete(files, name)
				case i%4 == 0:
					starts++
					if r.IntN(2) == 0 {
						f = f.killed(false)
						f.c.DiskReserve, f.c.Limits.LogicalBytes = true, 64<<20
					} else if err := f.service.Close(); err != nil {
						t.Fatal(err)
					}
					f.workspace() // a new one, whose index is built from the journal
					f.start()
					running := f.service
					t.Cleanup(func() { _ = running.Close() })
				}
				if x != nil {
					x.most = max(x.most, x.size)
				}
				if i%10 == 0 {
					compare(fmt.Sprintf("step %d, start %d", i, starts))
				}
			}
			compare("the end")
			t.Logf("%d files, %d starts", next, starts)
			if starts < 3 {
				t.Error("this shows little")
			}
		})
	}
}

// With trim the journal forgets how large a file was. ZFS without compression does not: files of
// 128 KiB that were cut to nothing take the whole record again with the first byte. The disk here
// behaves like that. After a restart the count is too small for such a write, and it may not matter:
// the volume serves, says NO_SPACE in time, stops and starts.
func TestReviewGl5bForgottenSizesWithTrim(t *testing.T) {
	const files, size = 250, 128 << 10
	f := newFilled(t, smallDisk(t, 96<<20))
	trimOn(&f.c)
	f.start()
	for i := range files {
		if code := f.write(fmt.Sprint(i), size); code != fsapi.OK {
			t.Fatalf("%d: %v", i, code)
		}
		f.ok(fsapi.Command{Operation: fsapi.Truncate, Object: f.id(fmt.Sprint(i)), Size: 0})
	}
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	forgotten := 0
	for i := range files {
		if f.service.disk.payload.files[f.id(fmt.Sprint(i))].most == 0 {
			forgotten++
		}
	}
	leaveIn(t, f.base, 24<<20)
	taken, err := os.Create(filepath.Join(f.base, "records"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	written, code := 0, fsapi.OK
	for ; written < files; written++ {
		h := f.request(fsapi.Command{Operation: fsapi.Open, Object: f.id(fmt.Sprint(written)), Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}})
		if code = h.Code; code != fsapi.OK {
			break
		}
		code = f.request(fsapi.Command{Operation: fsapi.Write, Handle: h.Handle, Data: []byte{1}}).Code
		f.ok(fsapi.Command{Operation: fsapi.Release, Handle: h.Handle})
		if code != fsapi.OK {
			break
		}
		if _, err := taken.Write(make([]byte, size-4<<10)); err != nil {
			t.Fatalf("after %d writes the disk itself is full: %v", written, err)
		}
	}
	t.Logf("%d of %d sizes forgotten; %d writes, then %v with %d KiB free", forgotten, files, written, code, freeIn(t, f.base)>>10)
	if code != fsapi.NoSpace || f.service.State() != Serving {
		t.Errorf("%v, the service is %v", code, f.service.State())
	}
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.start()
	for i := range files {
		if code := f.request(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: fmt.Sprint(i)}).Code; code != fsapi.OK {
			t.Fatalf("remove %d: %v", i, code)
		}
	}
}

// Names of symlinks with the longest texts go, by an unlink and by a rename over them. Each writes its text again, which nothing counts. Nothing comes back, as under a snapshot.
// What a remove takes on the disk and in the bound of the next start is set beside its part; then the
// volume stops on just the stop's part and starts on just its bound.
func TestReviewGl5bRemovesOfSymlinks(t *testing.T) {
	const names = 300
	name := func(i int) string { return fmt.Sprintf("%04d%s", i, strings.Repeat("s", 251)) }
	for _, tc := range []struct {
		kind string
		cuts bool
	}{{"unlink", false}, {"unlink, many commits", true}, {"rename over", false}, {"rename over, many commits", true}} {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()
			f := newFilled(t, smallDisk(t, 400<<20))
			f.c.Limits.LogicalBytes, f.c.Storage.Limits.Operations = 128<<20, 16384
			f.start()
			root := f.c.Storage.Root
			for i := range names {
				f.ok(fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: name(i), Data: bytes.Repeat([]byte("t"), 4095)})
			}
			bound := func() int64 {
				need, err := StartDisk(t.Context(), f.c)
				if err != nil {
					t.Fatal(err)
				}
				return need
			}
			low, before := freeIn(t, f.base), bound()
			first := low
			gone := 0
			for i := range names - 1 {
				c := fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: name(i)}
				if strings.HasPrefix(tc.kind, "rename") {
					c = fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: name(i), Destination: root, NewName: name(i + 1)}
				}
				if tc.cuts && i%10 == 0 {
					f.service.applied.Store.RequestCut()
				}
				f.ok(c)
				gone++
				if free := freeIn(t, f.base); free > low {
					leaveIn(t, f.base, low)
				} else {
					low = free
				}
			}
			disk, more := int64(first-low)/int64(gone), (bound()-before)/int64(gone)
			t.Logf("%s: a remove takes %d bytes on the disk and %d more for the start: %d of %d", tc.kind, disk, more, disk+more, removeDisk)
			stop, err := f.service.diskNeed(t.Context(), removingLine, diskCost{})
			if err != nil {
				t.Fatal(err)
			}
			index := f.indexBound()
			leaveIn(t, f.base, uint64(stop))
			if err := f.service.Close(); err != nil {
				t.Fatalf("the stop on %d: %v", stop, err)
			}
			f.service = nil
			stopped := stop - int64(freeIn(t, f.base))
			leaveIn(t, f.base, 400<<20)
			need := f.startFits("the start")
			leaveIn(t, f.base, uint64(need))
			_, had := onDisk(t, f.base)
			f.again()
			_, has := onDisk(t, f.base)
			t.Logf("%s: the stop took %d of %d, the start %d of %d, its index %d of %d", tc.kind, stopped, stop, need-int64(freeIn(t, f.base)), need, has-had, index)
		})
	}
}

// Finding K2: on a volume that is full of such symlinks each is renamed over the next one, or
// unlinked. The next start has to have its room. A snapshot that keeps every block makes no
// difference (by hand), and the builds before gl5 have the same gap.
func TestReviewGl5bK2_SymlinksGoOnAFullVolume(t *testing.T) {
	name := func(i int) string { return fmt.Sprintf("%04d%s", i, strings.Repeat("s", 251)) }
	for _, over := range []bool{false, true} {
		for _, snapshot := range []bool{false} {
			t.Run(fmt.Sprintf("rename over %v snapshot %v", over, snapshot), func(t *testing.T) {
				t.Parallel()
				f := newFilled(t, smallDisk(t, 80<<20))
				f.c.Limits.LogicalBytes, f.c.Storage.Limits.Operations = 128<<20, 16384
				f.start()
				root, n := f.c.Storage.Root, 0
				for f.request(fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: name(n), Data: bytes.Repeat([]byte("t"), 4095)}).Code == fsapi.OK {
					n++
				}
				need := f.startFits("full")
				spare := int64(freeIn(t, f.base)) - need
				low, gone, short, code := freeIn(t, f.base), 0, -1, fsapi.OK
				for i := range n - 1 {
					c := fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: name(i)}
					if over {
						c = fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: name(i), Destination: root, NewName: name(i + 1)}
					}
					if code = f.request(c).Code; code != fsapi.OK {
						break
					}
					gone++
					if free := freeIn(t, f.base); snapshot && free > low {
						leaveIn(t, f.base, low)
					} else {
						low = min(low, free)
					}
					if short < 0 && i%100 == 0 {
						if look, err := StartDisk(t.Context(), f.c); err != nil {
							t.Fatal(err)
						} else if uint64(look) > freeIn(t, f.base) {
							short = i
						}
					}
				}
				t.Logf("%d symlinks, %d KiB above the bound of a start; %d went, then %v, %v; from %d on a start has no room", n, spare>>10, gone, code, f.service.State(), short)
				if err := f.service.Close(); err != nil {
					t.Fatalf("the stop: %v", err)
				}
				f.service = nil
				f.startFits("the next start")
			})
		}
	}
}
