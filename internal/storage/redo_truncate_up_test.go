package storage

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// growOp is one suffix op on x: a write of n bytes c at off, or, with n 0,
// a Truncate to off.
type growOp struct {
	off int64
	n   int
	c   byte
}

func (g growOp) build(f *fixture, x fsapi.ObjectID) Operation {
	if g.n == 0 {
		return f.truncate(x, g.off)
	}
	return f.write(x, g.off, bytes.Repeat([]byte{g.c}, g.n))
}

func (g growOp) model(m []byte) []byte {
	end := g.off + int64(g.n)
	if g.n == 0 {
		m = m[:min(g.off, int64(len(m)))]
	}
	if grow := end - int64(len(m)); grow > 0 {
		m = append(m, make([]byte, grow)...)
	}
	copy(m[g.off:], bytes.Repeat([]byte{g.c}, g.n))
	return m
}

// TestRedoTruncateUpOverTheKilledRunsState (task db5; plan section 1,
// "Growth and cut in the redo"): x has 100 bytes at P and the suffix
// starts with a Truncate up. The killed run, or an earlier pass, left x's
// file or sums ahead of the redo. No byte is lost, so the redo must open and
// serve the journal's state. Before the fix the Truncate up kept the stale
// sums and still counted as this pass's cut at the old size, so a later
// partial write of the suffix was refused, in this and every later pass.
func TestRedoTruncateUpOverTheKilledRunsState(t *testing.T) {
	x := commitObject
	const at = 36
	cut := func(size int64) func(string) { return func(p string) { _ = os.Truncate(p, size) } }
	cases := []struct {
		name    string
		ops     []growOp
		applied int      // ops the killed run applied, sums included
		ahead   []growOp // applied after them, and not in the suffix
		plant   func(path string)
		want    string // a refusal
	}{
		{name: "pass 1 killed between the cut and its sums", applied: 2, plant: cut(185),
			ops: []growOp{{off: 185}, {171, 1557, 'B'}}},
		{name: "one kill, torn write below the old size", applied: 1,
			plant: func(p string) { writeAt(t, p, 20, bytes.Repeat([]byte("B"), 10)) },
			ops:   []growOp{{off: 185}, {20, 10, 'B'}}},
		{name: "one kill, torn write in the grown range", applied: 2,
			plant: func(p string) { writeAt(t, p, 6000, bytes.Repeat([]byte("C"), 10)) },
			ops:   []growOp{{off: 9000}, {5000, 10, 'B'}, {6000, 10, 'C'}}},
		{name: "power cut, the grown range lost and its sums durable", applied: 3, plant: cut(100),
			ops: []growOp{{off: 9000}, {5000, 10, 'B'}, {6000, 10, 'C'}}},
		{name: "sums above the cut, then a second Truncate up", applied: 4, plant: cut(185),
			ops: []growOp{{off: 185}, {off: 8000}, {4200, 10, 'B'}, {4300, 10, 'C'}}},
		{name: "sums above the cut in a later group", applied: 4, plant: cut(185),
			ops: []growOp{{off: 185}, {off: 600 << 10}, {300<<10 + 7, 10, 'B'}, {300<<10 + 99, 10, 'C'}}},
		// The reviewer's sequence (m65 round 3, B2).
		{name: "pass 1 killed between the cut and its sums, round 3", applied: 2, plant: cut(191),
			ops: []growOp{{off: 191}, {142, 4829, 'B'}}},
		// No kill leaves sums that no op of the suffix writes again, so this
		// state is planted: the killed run also applied ahead, which the
		// redo does not have. An extension and a read must see zeros.
		{name: "stale sums above the cut and no later write", applied: 1, plant: cut(185),
			ahead: []growOp{{5000, 10, 'B'}}, ops: []growOp{{off: 185}, {off: 9000}}},
		{name: "stale sums above the cut in a later group and no later write", applied: 1, plant: cut(185),
			ahead: []growOp{{300 << 10, 10, 'B'}}, ops: []growOp{{off: 185}, {off: 600 << 10}}},
		// One op grows over the stale group: its cached digest must go too.
		{name: "stale sums in a later group inside the grown range", applied: 0, plant: cut(100),
			ahead: []growOp{{300 << 10, 10, 'B'}}, ops: []growOp{{off: 600 << 10}}},
		// A write past the end grows the file as a Truncate up does.
		{name: "power cut, a gap write's grown range lost and its sums durable", applied: 3, plant: cut(100),
			ops: []growOp{{9000, 10, 'B'}, {5000, 10, 'C'}, {6000, 10, 'D'}}},
		{name: "pass 1 of a gap write killed after its reset", applied: 3, plant: cut(9000),
			ops: []growOp{{9000, 10, 'B'}, {5000, 10, 'C'}, {6000, 10, 'D'}}},
		// The killed run applied the write whole and nothing is lost, so the
		// file reaches past the offset the redo cuts it to: the write's block
		// must be read with that offset as its length (review round 4, B3).
		{name: "one kill, a gap write in the block of the old size applied whole", applied: 1, plant: func(string) {},
			ops: []growOp{{1653, 46, 'B'}, {off: 7489}}},
		{name: "one kill, a gap write and a Truncate up applied whole", applied: 2, plant: func(string) {},
			ops: []growOp{{1653, 46, 'B'}, {off: 7489}}},
		{name: "power cut, a gap write in the block of the old size", applied: 3, plant: cut(100),
			ops: []growOp{{300, 10, 'B'}, {150, 10, 'C'}, {200, 10, 'D'}}},
		{name: "stale sums in a gap and no later write", applied: 0, plant: cut(100),
			ahead: []growOp{{5000, 10, 'B'}}, ops: []growOp{{9000, 10, 'C'}}},
		{name: "file cut outside the store before a gap write", applied: 0, plant: cut(30),
			ops: []growOp{{5000, 10, 'B'}}, want: "not below L0"},
		// Bytes below the old size lost outside the store stay refused (T1).
		{name: "file cut outside the store", applied: 0, plant: cut(30),
			ops: []growOp{{off: 185}, {171, 10, 'B'}}, want: "not below L0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var ops []Operation
			model := append([]byte{35}, bytes.Repeat([]byte("A"), 99)...)
			f, s, _ := tornFixture(t, func(f *fixture) Operation {
				for i, g := range c.ops[:c.applied] {
					o := g.build(f, x)
					if err := f.store.ApplyAt(t.Context(), o, journalMark(f, at+uint64(i), 5)); err != nil {
						t.Fatal(err)
					}
					ops = append(ops, o)
				}
				for i, g := range c.ahead {
					if err := f.store.ApplyAt(t.Context(), g.build(f, x), journalMark(f, at+uint64(c.applied+i), 5)); err != nil {
						t.Fatal(err)
					}
				}
				return Operation{}
			}, c.plant)
			o := PlanObject{Create: -1, Reclaim: -1}
			for i, g := range c.ops {
				if g.n == 0 {
					o.Truncates = append(o.Truncates, PlanTruncate{Op: at + i, Size: uint64(g.off)})
				}
			}
			plan := RedoPlan{Frames: len(c.ops), End: RedoEnd{Sequence: at + uint64(len(c.ops)) - 1}, Objects: map[fsapi.ObjectID]*PlanObject{x: &o}}
			if err := s.BeginRedo(t.Context(), plan); err != nil {
				t.Fatal(err)
			}
			f.store = s // later ops are built on the reopened store's state
			for i, g := range c.ops {
				if i >= len(ops) {
					ops = append(ops, g.build(f, x))
				}
				err := s.ApplyAt(t.Context(), ops[i], journalMark(f, at+uint64(i), 5))
				if c.want != "" && errors.Is(err, ErrIntegrity) && strings.Contains(err.Error(), c.want) {
					return
				}
				if err != nil {
					t.Fatalf("redo op %d: %v", i, err)
				}
				model = g.model(model)
			}
			if c.want != "" {
				t.Fatalf("the redo went through, want a refusal %q", c.want)
			}
			got := make([]byte, len(model)+1)
			n, err := s.Read(t.Context(), x, got, 0)
			if err != nil && !errors.Is(err, io.EOF) || !bytes.Equal(got[:n], model) {
				t.Fatalf("read %d bytes, want %d of the journal's state: %v", n, len(model), err)
			}
			info, err := os.Stat(filepath.Join(f.dataDir, objectPath(x), "payload"))
			if err != nil || info.Size() != int64(len(model)) {
				t.Fatalf("payload file: %v, %v; want %d bytes", info, err, len(model))
			}
			// The digest cache follows the dropped sums.
			obj, _ := s.object(x)
			if d := s.objectDigest(obj); d.SHA256 != PayloadDigest(model) {
				t.Fatal("the cached payload digest is not the content's")
			}
		})
	}
}

// TestRedoRefusesMismatchAboveAGrowthsCut is T4 after a growth (review round
// 4, B3): a redone Truncate up, and a redone Write past the end, count as
// this pass's cut at the size before them (100). The next op sums block 1 in
// this pass, then a byte of it is damaged. The byte is below L0 and Lpass,
// because the killed run applied the whole suffix, but above the cut: no
// kill explains it, so the next partial write into the block must refuse it
// and not sum over it.
func TestRedoRefusesMismatchAboveAGrowthsCut(t *testing.T) {
	x := commitObject
	const at = 36
	for name, grow := range map[string]growOp{
		"Truncate up":          {off: 9000},
		"Write past the end":   {5000, 10, 'B'},
		"Write in a new block": {4096, 10, 'B'},
	} {
		for _, damaged := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/damaged=%v", name, damaged), func(t *testing.T) {
				ops := []growOp{grow, {4200, 10, 'C'}, {4400, 10, 'D'}}
				var built []Operation
				f, s, _ := tornFixture(t, func(f *fixture) Operation {
					for i, g := range ops {
						o := g.build(f, x)
						if err := f.store.ApplyAt(t.Context(), o, journalMark(f, at+uint64(i), 5)); err != nil {
							t.Fatal(err)
						}
						built = append(built, o)
					}
					return Operation{}
				}, func(string) {})
				o := PlanObject{Create: -1, Reclaim: -1}
				if grow.n == 0 {
					o.Truncates = []PlanTruncate{{Op: at, Size: uint64(grow.off)}}
				}
				plan := RedoPlan{Frames: len(ops), End: RedoEnd{Sequence: at + uint64(len(ops)) - 1}, Objects: map[fsapi.ObjectID]*PlanObject{x: &o}}
				if err := s.BeginRedo(t.Context(), plan); err != nil {
					t.Fatal(err)
				}
				for i := range 2 {
					if err := s.ApplyAt(t.Context(), built[i], journalMark(f, at+uint64(i), 5)); err != nil {
						t.Fatalf("redo op %d: %v", i, err)
					}
				}
				if damaged {
					writeAt(t, filepath.Join(f.dataDir, objectPath(x), "payload"), 4300, []byte{0xff})
				}
				err := s.ApplyAt(t.Context(), built[2], journalMark(f, at+2, 5))
				if !damaged {
					if err != nil {
						t.Fatalf("the undamaged redo: %v", err)
					}
					return
				}
				if !errors.Is(err, ErrIntegrity) || !strings.Contains(err.Error(), "this pass's cut (100)") {
					t.Fatalf("got %v, want a refusal at this pass's cut", err)
				}
				if n := redoRecords(t, s); n != 0 {
					t.Fatalf("a refused merge left %d acceptance records", n)
				}
			})
		}
	}
}
