//go:build linux

package fsservice

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Attacks of the second look at el5 (164e2ad9). TestReviewEl5G<N>_* are its findings, red
// until settled; the others are guards.

func (f *filled) id(name string) fsapi.ObjectID {
	f.t.Helper()
	return f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: name, Unreferenced: true}).Attr.Object
}

// opensAgain stops the volume, asks for the room of a start, and starts it on the same disk.
func (f *filled) opensAgain(when string) {
	f.t.Helper()
	if err := f.service.Close(); err != nil {
		f.t.Fatal(err)
	}
	f.service = nil
	need := f.startFits(when)
	before := freeIn(f.t, f.base)
	f.workspace()
	s, err := New(f.t.Context(), f.c)
	if err != nil {
		f.t.Fatalf("%s: the start itself with %d bytes free: %v", when, before, err)
	}
	f.service = s
	f.t.Logf("%s: %d bytes were free, a start needs up to %d and took %d", when, before, need, int64(before)-int64(freeIn(f.t, f.base)))
}

// A cut in a hole gives back by the count and not on the disk. A client makes sparse files
// until it is refused, and cuts each by 16 KiB at a time.
func TestReviewEl5G1_CutsInHolesEatTheRoomOfTheNextStart(t *testing.T) {
	f := newFilled(t, smallDisk(t, 88<<20))
	f.start()
	const size = 128 << 10
	files := 0
	for ; ; files++ {
		name := fmt.Sprint("sparse", files)
		if code := f.write(name, 0); code != fsapi.OK {
			break
		}
		if code := f.request(fsapi.Command{Operation: fsapi.Truncate, Object: f.id(name), Size: size}).Code; code != fsapi.OK {
			break
		}
	}
	full := freeIn(t, f.base)
	f.startFits("full")
	cuts := 0
	var last fsapi.Errno
	for i := range files {
		id := f.id(fmt.Sprint("sparse", i))
		for left := int64(size - 16<<10); left >= 0; left -= 16 << 10 {
			if last = f.request(fsapi.Command{Operation: fsapi.Truncate, Object: id, Size: left}).Code; last != fsapi.OK {
				break
			}
			cuts++
		}
	}
	t.Logf("%d sparse files, %d cuts, the last answer %v: %d bytes were free, %d are", files, cuts, last, full, freeIn(t, f.base))
	f.startFits("after the cuts of holes")
	removed := 0
	for i := range files {
		if code := f.request(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: fmt.Sprint("sparse", i)}).Code; code != fsapi.OK {
			t.Logf("remove %d: %v", i, code)
			break
		}
		removed++
	}
	t.Logf("%d removes, %d bytes are free", removed, freeIn(t, f.base))
	f.opensAgain("after the cuts of holes and the removes")
}

// Whatever mix a client sends to a full volume, without a hole and without a snapshot, the
// next start has room, at each look.
func TestReviewEl5MixOnAFullVolume(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(seed, 52))
			f := newFilled(t, smallDisk(t, 40<<20))
			f.start()
			f.fill("f", []int{0, 3000, 20 << 10, 140 << 10, 300 << 10, 1 << 20}[seed])
			f.startFits("full")
			root, n := f.c.Storage.Root, len(f.files)
			name := func() string {
				s := fmt.Sprint("f", r.IntN(n+2))
				if r.IntN(4) == 0 {
					s = ".nfs" + s
				}
				return s
			}
			done := map[fsapi.Errno]int{}
			var open []fsapi.OpenHandle
			for i := range 6000 {
				var c fsapi.Command
				at := f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name(), Unreferenced: true})
				size := int64(0)
				if at.Code == fsapi.OK {
					size = at.Attr.Size
				}
				switch k := r.IntN(12); {
				case k < 3:
					c = fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: name(), Destination: root, NewName: name()}
				case k < 5 && size > 0:
					c = fsapi.Command{Operation: fsapi.Truncate, Object: at.Attr.Object, Size: max(0, size-1-r.Int64N(20<<10))}
				case k == 5 && size > 0:
					c = fsapi.Command{Operation: fsapi.Truncate, Object: at.Attr.Object, Size: size + r.Int64N(20<<10)}
				case k == 6 && at.Code == fsapi.OK:
					c = fsapi.Command{Operation: fsapi.LinkOp, Object: at.Attr.Object, Parent: root, NewName: name(), Name: name()}
				case k == 7:
					c = fsapi.Command{Operation: fsapi.Create, Parent: root, Name: name(), Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Truncate: r.IntN(3) == 0}}
				case k == 8 && len(open) > 0:
					c = fsapi.Command{Operation: fsapi.Write, Handle: open[r.IntN(len(open))], Offset: r.Int64N(size + 1), Data: make([]byte, 1+r.IntN(30<<10))}
				case k == 9 && len(open) > 0:
					j := r.IntN(len(open))
					c = fsapi.Command{Operation: fsapi.Release, Handle: open[j]}
					open = append(open[:j], open[j+1:]...)
				case k == 10 && r.IntN(20) == 0:
					c = fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: name()}
				case at.Code == fsapi.OK:
					c = fsapi.Command{Operation: fsapi.Open, Object: at.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}
				default:
					continue
				}
				got := f.request(c)
				done[got.Code]++
				if got.Code == fsapi.OK && (c.Operation == fsapi.Create || c.Operation == fsapi.Open) {
					open = append(open, got.Handle)
				}
				if f.service.State() != Serving {
					t.Fatalf("command %d, operation %d: %v, the service is %v", i, c.Operation, got.Code, f.service.State())
				}
				if i%500 == 499 {
					if f.startFits(fmt.Sprint("command ", i)); t.Failed() {
						t.Fatalf("answers %v", done)
					}
				}
			}
			t.Logf("answers %v", done)
			f.opensAgain("after the mix")
		})
	}
}

// What one remove of each name takes when nothing comes back, for the largest names, texts and
// second names, against its part of the reserve.
func TestReviewEl5TheDearestRemoves(t *testing.T) {
	const n = 300
	long := func(i int) string { return fmt.Sprintf("%04d%s", i, strings.Repeat("x", 251)) }
	for _, kind := range []string{"symlink", "link", "rename over", "directory"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := newFilled(t, smallDisk(t, 96<<20))
			f.start()
			root := f.c.Storage.Root
			for i := range n {
				switch kind {
				case "symlink":
					f.ok(fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: long(i), Data: []byte(strings.Repeat("t", 4095))})
				case "link":
					if i == 0 {
						_ = f.write(long(0), 100)
						continue
					}
					f.ok(fsapi.Command{Operation: fsapi.LinkOp, Object: f.id(long(0)), Parent: root, Name: long(i), Destination: root, NewName: long(i)})
				case "directory":
					f.ok(fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: long(i), Mode: 0o700})
				default:
					_ = f.write(long(i), 100)
				}
			}
			low := freeIn(t, f.base)
			leaveIn(t, f.base, low)
			first, frames := low, f.service.writer.Usage().Frames
			for i := range n - 1 {
				c := fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: long(i)}
				switch kind {
				case "directory":
					c.Operation = fsapi.Rmdir
				case "rename over":
					c = fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: long(i), Destination: root, NewName: long(i + 1)}
				}
				f.ok(c)
				if free := freeIn(t, f.base); free > low {
					leaveIn(t, f.base, low)
				} else {
					low = free
				}
			}
			frames = f.service.writer.Usage().Frames - frames
			// The next start then needs 2 KiB more for each new frame as well.
			took := int64(first-low)/(n-1) + frames*indexPerFrame/(n-1)
			t.Logf("%s: %d bytes on the disk and %d frames for %d removes, so %d of %d for each", kind, first-low, frames, n-1, took, removeDisk)
			// Symlinks with the longest text were 184 bytes over it; the fixed 4 MiB have room for that.
			if took > removeDisk+1<<10 {
				t.Error("a remove takes more than its part")
			}
		})
	}
}

// A small volume with one file of 4 KiB that is written over in place. Each write is two
// frames, and the reserve takes 4 KiB for each: so growth, and then every write, ends while
// nearly all of the disk is free.
func TestReviewEl5G2_ALongHistoryEndsASmallVolume(t *testing.T) {
	const disk = 48 << 20
	f := newFilled(t, smallDisk(t, disk))
	f.start()
	h := f.create(f.c.Storage.Root, "one").Handle
	n, code := 0, fsapi.OK
	for ; n < 6000 && code == fsapi.OK; n++ {
		code = f.request(fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: int64(n % 4096), Data: []byte{byte(n)}}).Code
	}
	free := freeIn(t, f.base)
	reserve, _ := f.service.DiskReserve()
	frames := f.service.writer.Usage().Frames
	t.Logf("write %d: %v; %d of %d bytes are free, %d frames, the reserve is %d and would be %d with 1 KiB for each frame", n, code, free, disk, frames, reserve, int64(reserve)-2*frames<<10)
	f.opensAgain("then")
	if code != fsapi.OK && free > disk/2 {
		t.Errorf("a write of one byte in place: %v with %d %% of the disk free", code, free*100/disk)
	}
}
