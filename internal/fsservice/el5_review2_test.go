//go:build linux

package fsservice

import (
	"fmt"
	"math/rand/v2"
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
