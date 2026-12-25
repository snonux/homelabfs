//go:build linux

package fsservice

import (
	"bytes"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// What a cut gives back is what is stored in whole records behind the new end (task gl5, G1).
func TestWhatACutGivesBack(t *testing.T) {
	const block, record = 4 << 10, 128 << 10
	f := newFilled(t, smallDisk(t, 64<<20))
	f.start()
	// A mebibyte with data in the first record, in blocks 100 to 109 (record 3) and in the last block.
	made := f.create(f.c.Storage.Root, "f")
	for _, at := range []struct{ block, blocks int }{{0, 16}, {100, 10}, {255, 1}} {
		f.ok(fsapi.Command{Operation: fsapi.Write, Handle: made.Handle, Offset: int64(at.block) * block, Data: bytes.Repeat([]byte{1}, at.blocks*block)})
	}
	f.ok(fsapi.Command{Operation: fsapi.Write, Handle: made.Handle, Offset: 200 * block, Data: make([]byte, 5*block)}) // zeros
	for _, tc := range []struct{ size, blocks int64 }{
		{0, 27}, {1, 11}, {block, 11}, {record, 11}, {3 * record, 11}, {3*record + 1, 1}, {4 * record, 1}, {7 * record, 1}, {7*record + 1, 0},
	} {
		if back, err := f.service.applied.Store.GivesBack(t.Context(), made.Attr.Object, tc.size, 1<<40); err != nil || back != tc.blocks*block {
			t.Errorf("a cut to %d gives back %d (%v), want %d blocks", tc.size, back, err, tc.blocks)
		}
	}
}

// On a full disk the cuts of holes stop at the line of what frees nothing, and cuts that give
// something back, removes and cuts to nothing go on.
func TestCutsOnAFullDisk(t *testing.T) {
	f := newFilled(t, smallDisk(t, 48<<20))
	f.start()
	size := func(name string, to int64) fsapi.Errno {
		return f.request(fsapi.Command{Operation: fsapi.Truncate, Object: f.id(name), Size: to}).Code
	}
	if code := f.write("holes", 0); code != fsapi.OK {
		t.Fatal(code)
	}
	if code := size("holes", 10<<20); code != fsapi.OK {
		t.Fatal(code)
	}
	f.fill("data", 300<<10)
	to, cuts := int64(10<<20), 0
	for ; to >= 16<<10; cuts++ {
		if size("holes", to-16<<10) != fsapi.OK {
			break
		}
		to -= 16 << 10
	}
	for i := 0; ; i++ { // what else frees nothing uses up the part for that
		mode := uint16(0o600 + i%8)
		if f.request(fsapi.Command{Operation: fsapi.Setattr, Object: f.id("holes"), Attributes: fsapi.Attributes{Mode: &mode}}).Code != fsapi.OK {
			break
		}
	}
	t.Logf("%d cuts of holes", cuts)
	if code := size("holes", to-16<<10); code != fsapi.NoSpace {
		t.Errorf("a cut of a hole: %v", code)
	}
	for i, to := range []int64{128 << 10, 0} {
		if code := size(fmt.Sprint("data", i), to); code != fsapi.OK {
			t.Errorf("a cut of data to %d: %v", to, code)
		}
	}
	if code := f.remove("data2"); code != fsapi.OK {
		t.Errorf("a remove: %v", code)
	}
	f.startFits("after the cuts")
}
