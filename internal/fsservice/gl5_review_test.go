//go:build linux

package fsservice

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Attacks of the review of gl5 (2b9b6f87). TestReviewGl5J<N>_* are its findings, red until
// settled; the others are guards.

// onDisk is what the files below dir take, and how much of it is in files called index.db.
func onDisk(t *testing.T, dir string) (all, index int64) {
	t.Helper()
	if err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		var st syscall.Stat_t
		if err := syscall.Lstat(p, &st); err != nil {
			if errors.Is(err, syscall.ENOENT) {
				return nil
			}
			return err
		}
		all += st.Blocks * 512
		if e.Name() == "index.db" {
			index += st.Blocks * 512
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return all, index
}

func (f *filled) indexBound() int64 {
	return f.service.disk.index.disk(f.service.writer.Usage().Frames)
}

// Histories whose frames count 512 bytes and leave as much in the index as they can. After each
// the disk has exactly what the reserve keeps for the commit and the stop, and the volume must
// stop; then exactly what a start asks for, and it must start, twice.
func TestReviewGl5HistoriesThatFillTheIndex(t *testing.T) {
	long := func(i int) string { return fmt.Sprintf("%04d%s", i, strings.Repeat("n", 251)) }
	truncate := func(f *filled, o fsapi.ObjectID, size int64) {
		f.ok(fsapi.Command{Operation: fsapi.Truncate, Object: o, Size: size})
	}
	mode := func(f *filled, o fsapi.ObjectID, i int) {
		m := uint16(0o600 + i%8)
		f.ok(fsapi.Command{Operation: fsapi.Setattr, Object: o, Attributes: fsapi.Attributes{Mode: &m}})
	}
	for _, tc := range []struct {
		name string
		do   func(f *filled, r *rand.Rand)
		wide bool // findings J1 and J2: the index is over its part, and the rest of the reserve has to pay
	}{
		// One byte in each group of 64 blocks makes a record of 2 KiB with 64 sums.
		{"a byte in each group", func(f *filled, r *rand.Rand) {
			for range 3 {
				for j := range 3 {
					o := f.create(f.c.Storage.Root, fmt.Sprint(j, r.Uint64()))
					truncate(f, o.Attr.Object, 20<<20)
					for _, g := range r.Perm(80) {
						f.ok(fsapi.Command{Operation: fsapi.Write, Handle: o.Handle, Offset: int64(g) << 18, Data: []byte{1}})
					}
					truncate(f, o.Attr.Object, 0)
					if j < 2 {
						truncate(f, o.Attr.Object, 1)
					}
				}
			}
		}, false},
		{"a byte in each group of the largest volume", func(f *filled, r *rand.Rand) {
			o := f.create(f.c.Storage.Root, "wide")
			truncate(f, o.Attr.Object, 127<<20)
			for _, g := range r.Perm(508) {
				f.ok(fsapi.Command{Operation: fsapi.Write, Handle: o.Handle, Offset: int64(g) << 18, Data: []byte{1}})
			}
		}, true},
		{"many symlinks, each changed after the last commit", func(f *filled, r *rand.Rand) {
			symlinksChanged(f, r, 1000, true) // 2,200 by hand: 37 of 70 MB for the start
		}, true},
		{"files of a byte with long names", func(f *filled, _ *rand.Rand) {
			for i := range 500 {
				o := f.create(f.c.Storage.Root, long(i))
				f.ok(fsapi.Command{Operation: fsapi.Write, Handle: o.Handle, Data: []byte{1}})
			}
		}, false},
		{"all of many files again, in one commit", func(f *filled, r *rand.Rand) {
			var all []fsapi.ObjectID
			for i := range 400 {
				o := f.create(f.c.Storage.Root, long(i))
				f.ok(fsapi.Command{Operation: fsapi.Write, Handle: o.Handle, Data: []byte{1}})
				all = append(all, o.Attr.Object)
			}
			f.service.applied.Store.RequestCut()
			for round := range 2 {
				for _, i := range r.Perm(len(all)) {
					mode(f, all[i], round)
				}
			}
		}, false},
		{"symlinks with long texts", func(f *filled, r *rand.Rand) {
			var all []fsapi.ObjectID
			for i := range 150 {
				f.ok(fsapi.Command{Operation: fsapi.SymlinkOp, Parent: f.c.Storage.Root, Name: long(i), Data: bytes.Repeat([]byte("t"), 4095)})
				all = append(all, f.id(long(i)))
			}
			for round := range 8 {
				f.service.applied.Store.RequestCut()
				for _, i := range r.Perm(len(all)) {
					uid, gid := uint32(1000), uint32(200+100*(round%2))
					f.ok(fsapi.Command{Operation: fsapi.Setattr, Object: all[i], Attributes: fsapi.Attributes{UID: &uid, GID: &gid}})
				}
			}
		}, false},
		{"many commits", func(f *filled, _ *rand.Rand) {
			o := f.create(f.c.Storage.Root, "one")
			for i := range 1200 {
				if i%20 == 0 {
					f.service.applied.Store.RequestCut()
				}
				mode(f, o.Attr.Object, i)
			}
		}, false},
		{"one commit", func(f *filled, _ *rand.Rand) {
			o := f.create(f.c.Storage.Root, "one")
			for i := range 1500 {
				if i%2 == 0 {
					truncate(f, o.Attr.Object, int64(i))
				} else {
					mode(f, o.Attr.Object, i)
				}
			}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFilled(t, smallDisk(t, 400<<20))
			f.c.Limits.LogicalBytes, f.c.Storage.Limits.Operations = 128<<20, 16384 // as nfsbudget has them
			f.start()
			tc.do(f, rand.New(rand.NewPCG(7, 5)))
			bound := f.indexBound()
			stop, err := f.service.diskNeed(t.Context(), removingLine, diskCost{})
			if err != nil {
				t.Fatal(err)
			}
			leaveIn(t, f.base, uint64(stop))
			if err := f.service.Close(); err != nil {
				t.Fatalf("the stop on %d bytes: %v", stop, err)
			}
			f.service = nil
			stopped := stop - int64(freeIn(t, f.base))
			for n := range 2 {
				leaveIn(t, f.base, 400<<20)
				need := f.startFits("a start")
				leaveIn(t, f.base, uint64(need))
				_, before := onDisk(t, f.base)
				f.again()
				_, after := onDisk(t, f.base)
				t.Logf("start %d: %d of %d; its index %d of %d (%d %%); the stop took %d of %d", n, need-int64(freeIn(t, f.base)), need, after-before, bound, (after-before)*100/bound, stopped, stop)
				if after-before > bound && !tc.wide {
					t.Errorf("the index takes more than its part")
				}
				if err := f.service.Close(); err != nil {
					t.Fatal(err)
				}
				f.service = nil
			}
		})
	}
}

// symlinksChanged makes n symlinks with the longest names and texts, and gives each another group.
func symlinksChanged(f *filled, r *rand.Rand, n int, commit bool) {
	name := func(i int) string { return fmt.Sprintf("%04d%s", i, strings.Repeat("n", 251)) }
	var all []fsapi.ObjectID
	for i := range n {
		f.ok(fsapi.Command{Operation: fsapi.SymlinkOp, Parent: f.c.Storage.Root, Name: name(i), Data: bytes.Repeat([]byte("t"), 4095)})
		all = append(all, f.id(name(i)))
	}
	if commit {
		f.service.applied.Store.RequestCut()
	}
	for _, i := range r.Perm(n) {
		gid := uint32(300)
		f.ok(fsapi.Command{Operation: fsapi.Setattr, Object: all[i], Attributes: fsapi.Attributes{GID: &gid}})
	}
}

// Finding J2: a setattr of a symlink writes its text, up to 4 KiB, anew, and the start commits on
// the way, so the pages of before are still in the file. The frame counts 512 bytes for that. The
// 16 KiB for each object and the text that counts as a payload pay for it.
func TestReviewGl5J2_ChangedSymlinksTakeMoreThanTheirPart(t *testing.T) {
	f := newFilled(t, smallDisk(t, 256<<20))
	f.c.Limits.LogicalBytes, f.c.Storage.Limits.Operations = 128<<20, 16384
	f.c.DiskReserve = false
	f.start()
	symlinksChanged(f, rand.New(rand.NewPCG(7, 5)), 2200, false)
	bound := f.indexBound()
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.service = nil
	if _, index := onDisk(t, f.base); index > bound {
		t.Errorf("the index takes %d bytes, and its part is %d", index, bound)
	}
}

// A model of which blocks have data says how much a cut gives back at least. The volume is killed
// and opened again on the way, with a kept workspace or a new one. What is promised is never more
// than what the file then gives back on the disk, and a second cut to the same size promises nothing.
func TestReviewGl5WhatACutPromises(t *testing.T) {
	for _, trim := range []bool{false, true} {
		for seed := range uint64(2) {
			t.Run(fmt.Sprintf("trim %v %d", trim, seed), func(t *testing.T) {
				t.Parallel()
				r := rand.New(rand.NewPCG(seed, 51))
				// A tmpfs counts exact pages. An ext4 allocates late, and blocks of its own.
				base := smallDisk(t, 128<<20)
				first := newFilled(t, base)
				if trim {
					trimOn(&first.c)
				}
				first.start()
				f := first.fixture
				made := f.create(f.c.Storage.Root, "f")
				id, size := made.Attr.Object, int64(0)
				h := made.Handle
				cuts, promised, freed := 0, int64(0), int64(0)
				exact := true                   // until the kill, whose copy can be on a file system that counts later
				content := make([]byte, 64<<20) // what the file has, zeros behind its end
				for i := range 260 {
					switch k := r.IntN(10); {
					case k < 5:
						off := r.Int64N(2 << 20)
						if r.IntN(2) == 0 {
							off = off &^ (4<<10 - 1)
						}
						data := bytes.Repeat([]byte{byte(r.IntN(3))}, 1+r.IntN(64<<10)) // a third is zeros
						f.ok(fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: off, Data: data})
						copy(content[off:], data)
						size = max(size, off+int64(len(data)))
					case k < 6:
						size += r.Int64N(1 << 20)
						f.ok(fsapi.Command{Operation: fsapi.Truncate, Object: id, Size: size})
					case k < 9 && size > 0:
						to := r.Int64N(size)
						if r.IntN(3) == 0 {
							to = to &^ (128<<10 - 1)
						}
						before, _ := onDisk(t, filepath.Dir(filePath(t, f, id)))
						back, err := f.service.applied.Store.GivesBack(t.Context(), id, to, 1<<40)
						if err != nil {
							t.Fatal(err)
						}
						want := int64(0)
						for at := (to + 128<<10 - 1) &^ (128<<10 - 1); at < size; at += 4 << 10 {
							if len(bytes.Trim(content[at:at+4<<10], "\x00")) != 0 {
								want += 4 << 10
							}
						}
						if back != want {
							t.Fatalf("step %d: a cut from %d to %d promises %d, and %d have data there", i, size, to, back, want)
						}
						clear(content[to:size])
						f.ok(fsapi.Command{Operation: fsapi.Truncate, Object: id, Size: to})
						after, _ := onDisk(t, filepath.Dir(filePath(t, f, id)))
						if exact && back > before-after {
							t.Fatalf("step %d: a cut from %d to %d promised %d and gave %d", i, size, to, back, before-after)
						}
						if again, err := f.service.applied.Store.GivesBack(t.Context(), id, to, 1<<40); err != nil || again != 0 && to != 0 && to%(128<<10) == 0 {
							t.Fatalf("step %d: the same cut again promises %d: %v", i, again, err)
						}
						size = to
						cuts, promised, freed = cuts+1, promised+back, freed+before-after
					case trim && i%20 == 0, !trim && i > 130: // the fixture's bound of a redo is small
						exact = false
						k := f.killed(trim)
						k.c.DiskReserve = true
						if trim {
							trimOn(&k.c)
							k.c.Workspace.ID = uid(uint64(32000 + i))
						} else {
							k.workspace()
						}
						k.start()
						t.Cleanup(func() { _ = k.service.Close() })
						f = k
						o := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "f", Unreferenced: true})
						if o.Attr.Size != size {
							t.Fatalf("size %d, want %d", o.Attr.Size, size)
						}
						h = f.ok(fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
					}
				}
				t.Logf("%d cuts promised %d bytes and gave %d", cuts, promised, freed)
				if cuts < 20 || promised == 0 {
					t.Error("this shows nothing")
				}
			})
		}
	}
}

// filePath finds the payload of id in the workspace of now.
func filePath(t *testing.T, f *fixture, id fsapi.ObjectID) (found string) {
	t.Helper()
	data := f.paths[len(f.paths)-3]
	key := fmt.Sprintf("%x", id.Allocation[:])
	_ = filepath.WalkDir(data, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && strings.Contains(strings.ReplaceAll(p, "-", ""), key) {
			found = p
		}
		return nil
	})
	if found == "" {
		t.Fatalf("no payload of %s in %s", key, data)
	}
	return found
}

// A client with sparse files on a full volume: writes into holes, cuts, more holes, renames,
// setattrs, removes. At each look the next start has room; now and then the volume is stopped, given
// exactly that room, and started.
func TestReviewGl5MixWithHoles(t *testing.T) {
	for _, seed := range []uint64{1, 3, 5} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(seed, 55))
			f := newFilled(t, smallDisk(t, 56<<20))
			f.start()
			f.fill("f", []int{0, 1, 5000, 140 << 10, 300 << 10, 900 << 10}[seed])
			n, root := len(f.files), f.c.Storage.Root
			answers, starts := map[string]int{}, 0
			for i := range 1000 {
				name := fmt.Sprint("f", r.IntN(n+1))
				at := f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name, Unreferenced: true})
				if at.Code != fsapi.OK {
					continue
				}
				size := at.Attr.Size
				c := fsapi.Command{Operation: fsapi.Truncate, Object: at.Attr.Object}
				what := "cut"
				switch k := r.IntN(12); {
				case k < 3:
					c.Size, what = size+r.Int64N(2<<20), "grow"
				case k < 7:
					c.Size = max(0, size-1-r.Int64N([]int64{100, 20 << 10, 1 << 20}[r.IntN(3)]))
				case k < 10 && size > 0:
					h := f.request(fsapi.Command{Operation: fsapi.Open, Object: at.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}})
					if h.Code != fsapi.OK {
						continue
					}
					off := r.Int64N(size)
					got := f.request(fsapi.Command{Operation: fsapi.Write, Handle: h.Handle, Offset: off, Data: bytes.Repeat([]byte{byte(i)}, int(min(size-off, 1+r.Int64N(60<<10))))})
					answers[fmt.Sprint("write ", got.Code)]++
					c, what = fsapi.Command{Operation: fsapi.Release, Handle: h.Handle}, "release"
				case k == 10 && r.IntN(30) == 0:
					c, what = fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: name}, "unlink"
				default:
					m := uint16(0o600 + i%8)
					c.Operation, c.Attributes, what = fsapi.Setattr, fsapi.Attributes{Mode: &m}, "setattr"
				}
				answers[fmt.Sprint(what, " ", f.request(c).Code)]++
				if f.service.State() != Serving {
					t.Fatalf("command %d, %s: the service is %v", i, what, f.service.State())
				}
				if i%200 == 199 {
					if f.startFits(fmt.Sprint("command ", i)); t.Failed() {
						t.Fatal(answers)
					}
				}
				if i == 500 || i == 999 {
					f.opensAgain(fmt.Sprint("command ", i))
					starts++
					leaveIn(t, f.base, 1<<40) // the old workspace stays: the rest is what is left of the disk
				}
			}
			t.Logf("%d starts, %v", starts, answers)
		})
	}
}

// Finding J1: a frame in place is said to leave its receipt and 1/32 of its data. The first byte
// in a hole of 256 KiB leaves a record of 2 KiB, mostly in a page of its own, so the index is over
// three times its part. What the size of the file counts pays for it in a start, and the fixed
// 4 MiB in a stop.
func TestReviewGl5J1_AByteInAHoleTakesMoreThanItsPart(t *testing.T) {
	f := newFilled(t, smallDisk(t, 64<<20))
	f.c.Limits.LogicalBytes = 128 << 20
	f.c.DiskReserve = false
	f.start()
	o := f.create(f.c.Storage.Root, "wide")
	f.ok(fsapi.Command{Operation: fsapi.Truncate, Object: o.Attr.Object, Size: 127 << 20})
	for g := range 508 {
		f.ok(fsapi.Command{Operation: fsapi.Write, Handle: o.Handle, Offset: int64(g) << 18, Data: []byte{1}})
	}
	bound := f.indexBound()
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.service = nil
	if _, index := onDisk(t, f.base); index > bound {
		t.Errorf("the index takes %d bytes, and its part is %d", index, bound)
	}
}
