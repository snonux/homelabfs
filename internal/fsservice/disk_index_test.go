//go:build linux

package fsservice

import (
	"bytes"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Commands in place, small and large, on small and large files (task gl5, G2): what the start
// counts from the journal is what the volume has counted, also after another start, and a start
// on a disk with just that much free works.
func TestCommandsInPlace(t *testing.T) {
	const files = 8
	for _, tc := range []struct {
		name string
		n    int
		do   func(i int, o fsapi.ObjectID) fsapi.Command
	}{
		{"a byte", 3000, func(i int, _ fsapi.ObjectID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.Write, Offset: int64(i*4099) % (1 << 20), Data: []byte{1}}
		}},
		{"8 KiB", 1500, func(i int, _ fsapi.ObjectID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.Write, Offset: int64(i%128) << 13, Data: bytes.Repeat([]byte{byte(i), 1}, 4<<10)}
		}},
		{"64 KiB", 400, func(i int, _ fsapi.ObjectID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.Write, Offset: int64(i%16) << 16, Data: bytes.Repeat([]byte{byte(i), 1}, 32<<10)}
		}},
		{"setattr and truncate", 3000, func(i int, o fsapi.ObjectID) fsapi.Command {
			if i%2 == 0 {
				return fsapi.Command{Operation: fsapi.Truncate, Object: o, Size: int64(i) % (1 << 20)}
			}
			mode := uint16(0o600 + i%8)
			return fsapi.Command{Operation: fsapi.Setattr, Object: o, Attributes: fsapi.Attributes{Mode: &mode}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFilled(t, smallDisk(t, 256<<20))
			f.start()
			var open []fsapi.Result
			for i := range files {
				open = append(open, f.create(f.c.Storage.Root, fmt.Sprint(i)))
			}
			index := func() int64 { return f.service.disk.index.disk(f.service.writer.Usage().Frames) }
			before := index()
			for i := range tc.n {
				c := tc.do(i, open[i%files].Attr.Object)
				if c.Operation == fsapi.Write {
					c.Handle = open[i%files].Handle
				}
				f.ok(c)
			}
			t.Logf("%d commands take %d bytes each of the index's bound", tc.n, (index()-before)/int64(tc.n))
			f.sameBound("after the commands")
			f.startsOnItsBound()
		})
	}
}

// startsOnItsBound: the bound is also enough for what a start takes on the way, not only at its end.
func (f *filled) startsOnItsBound() {
	t := f.t
	t.Helper()
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.service = nil
	need := f.startFits("after the stop")
	leaveIn(t, f.base, uint64(need))
	f.again()
	t.Logf("a start on %d bytes took %d", need, uint64(need)-freeIn(t, f.base))
	f.sameBound("after the start")
}

// sameBound compares the part for the start in the running volume with what a start says.
func (f *filled) sameBound(when string) {
	f.t.Helper()
	totals, err := f.service.applied.Store.Totals(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	runs := startSlack + startDisk(f.service.disk.index.disk(f.service.writer.Usage().Frames), int64(totals.Objects+totals.Retired), f.service.disk.payload.peak)
	starts, err := StartDisk(f.t.Context(), f.c)
	if err != nil {
		f.t.Fatal(err)
	}
	if starts != runs {
		f.t.Errorf("%s: a start needs %d by the journal and %d by the running volume", when, starts, runs)
	}
}
