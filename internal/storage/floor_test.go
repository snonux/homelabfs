package storage

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

type fixedHolder struct {
	need Need
	err  error
}

func (fixedHolder) Name() string { return "fixed" }
func (h fixedHolder) Keep(context.Context, index.Mark) (Need, error) {
	return h.need, h.err
}

func markAt(seq uint64) index.Mark {
	m := index.Mark{Slots: seq}
	m.Frame.StreamKind = 1
	m.Frame.Position.Sequence = seq
	return m
}

func from(seq uint64) Need {
	var f index.FrameRef
	f.Position.Sequence = seq
	return Need{From: f}
}

// TestChooseFloor is plan 2's table (S6, B1): C3 raises the floor to next
// only if every holder answers None or a From above next.
func TestChooseFloor(t *testing.T) {
	old, next := markAt(10), markAt(20)
	cases := []struct {
		name    string
		old     index.Mark
		next    index.Mark
		holders []FloorHolder
		want    uint64
		blocked int
	}{
		{"no holders", old, next, nil, 20, 0},
		{"none", old, next, []FloorHolder{fixedHolder{need: Need{None: true}}}, 20, 0},
		{"above", old, next, []FloorHolder{fixedHolder{need: from(21)}}, 20, 0},
		{"at", old, next, []FloorHolder{fixedHolder{need: from(20)}}, 10, 1},
		{"below", old, next, []FloorHolder{fixedHolder{need: from(5)}}, 10, 1},
		{"unknown", old, next, []FloorHolder{fixedHolder{need: Need{Unknown: true}}}, 10, 1},
		{"error", old, next, []FloorHolder{fixedHolder{err: errors.New("cannot read")}}, 10, 1},
		{"mixed", old, next, []FloorHolder{fixedHolder{need: Need{None: true}}, fixedHolder{need: from(30)}, fixedHolder{need: Need{Unknown: true}}}, 10, 1},
		{"next none", old, index.Mark{}, []FloorHolder{fixedHolder{need: Need{None: true}}}, 10, 0},
		{"next not above", old, markAt(10), nil, 10, 0},
		{"from none", index.Mark{}, next, nil, 20, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, blocked := ChooseFloor(context.Background(), c.old, c.next, c.holders)
			if MarkSequence(got) != c.want || len(blocked) != c.blocked {
				t.Fatalf("floor %d, %d blocked (%v); want %d, %d", MarkSequence(got), len(blocked), blocked, c.want, c.blocked)
			}
		})
	}
}

// TestTrimRequiresReuse: the store refuses Trim without Reuse (K2).
func TestTrimRequiresReuse(t *testing.T) {
	f, _ := reuseFixture(t, true)
	if _, err := newStore(f.data, f.journal, Config{Volume: uuid(1), Root: objectID(1), Trim: true}); err == nil {
		t.Fatal("Trim without Reuse accepted")
	}
}

// sealMark is a SEAL frame mark at seq (a test value).
func sealMark(f *fixture, seq, slots uint64) index.Mark {
	m := journalMark(f, seq, slots)
	m.History[1] = 0x5e
	return m
}

// commitObject is the object commitAt writes. Its L0 key starts with 1, as an
// acceptance key does (m65 B1), so every floored redo fixture has one.
var commitObject = objectID(firstByte(1, 20))

// commitAt applies one write, notes a SEAL at seal (0: none) and the
// selected frame at seq, and commits; it returns the record.
func commitAt(t *testing.T, f *fixture, seal, seq, slots uint64) index.Checkpoint {
	t.Helper()
	f.apply(f.write(commitObject, 0, []byte{byte(seq)}))
	if seal != 0 {
		f.store.NoteSeal(sealMark(f, seal, slots-1))
	}
	f.store.Note(journalMark(f, seq, slots))
	if err := f.store.flushLayer(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	rec, ok := readRecord(t, f.store.idx)
	if !ok {
		t.Fatal("no record")
	}
	return rec
}

// TestTrimFloorTrailsByOne (S6, B1, C3; design 5.5 and D4): with Trim on,
// record K+1's next_floor is the last SEAL at or below record K's mark and
// its floor is record K's next_floor, so the floor of every record is a
// next_floor some earlier committed record already named. A blocking
// holder keeps the floor; Trim off carries the floor and the next_floor
// and names no new one; the redo commit raises nothing.
func TestTrimFloorTrailsByOne(t *testing.T) {
	f, _ := reuseFixture(t, true)
	f.store.config.Trim = true
	f.apply(f.create("a", fsapi.Regular, commitObject))
	var recs []index.Checkpoint
	for k := uint64(1); k <= 5; k++ {
		recs = append(recs, commitAt(t, f, 10*k, 10*k+5, k+1))
	}
	for k, rec := range recs {
		var wantNext, wantFloor uint64
		if k >= 1 {
			wantNext = 10 * uint64(k) // the SEAL before the previous record's mark
		}
		if k >= 2 {
			wantFloor = recs[k-1].NextFloor.Frame.Position.Sequence
		}
		if got := MarkSequence(rec.NextFloor); got != wantNext {
			t.Fatalf("record %d next_floor %d, want %d", rec.Epoch, got, wantNext)
		}
		if got := MarkSequence(rec.Floor); got != wantFloor {
			t.Fatalf("record %d floor %d, want %d", rec.Epoch, got, wantFloor)
		}
		if k >= 1 && MarkSequence(rec.Floor) != MarkSequence(recs[k-1].Floor) && MarkSequence(rec.Floor) != MarkSequence(recs[k-1].NextFloor) {
			t.Fatalf("record %d floor %d is neither floor nor next_floor of record %d", rec.Epoch, MarkSequence(rec.Floor), recs[k-1].Epoch)
		}
	}
	if MarkSequence(recs[4].Floor) == 0 || recs[4].Floor.History != sealMark(f, 30, 0).History {
		t.Fatalf("floor %+v does not carry the SEAL's chain digest", recs[4].Floor)
	}

	// A holder that cannot tell keeps the floor (negative).
	last := recs[4]
	f.store.config.Holders = []FloorHolder{fixedHolder{need: Need{Unknown: true}}}
	rec := commitAt(t, f, 60, 65, 7)
	if MarkSequence(rec.Floor) != MarkSequence(last.Floor) {
		t.Fatalf("an unknown holder let the floor rise to %d", MarkSequence(rec.Floor))
	}
	f.store.config.Holders = nil

	// Trim off: both are carried, however many records follow, and no new SEAL
	// is named (review of rc5, B1).
	f.store.config.Trim = false
	for k := uint64(0); k < 3; k++ {
		off := commitAt(t, f, 70+2*k, 71+2*k, 8+k)
		if off.Floor != rec.Floor || off.NextFloor != rec.NextFloor {
			t.Fatalf("Trim off: floor %d next_floor %d, want %d and %d", MarkSequence(off.Floor), MarkSequence(off.NextFloor), MarkSequence(rec.Floor), MarkSequence(rec.NextFloor))
		}
	}

	// Trim on again raises the floor to the carried next_floor, no further.
	// The redo commit (R8) raises nothing and keeps next_floor.
	f.store.config.Trim = true
	on := commitAt(t, f, 80, 85, 11)
	if MarkSequence(on.Floor) != MarkSequence(rec.NextFloor) {
		t.Fatalf("Trim on again: floor %d, want %d", MarkSequence(on.Floor), MarkSequence(rec.NextFloor))
	}
	f.store.mu.Lock()
	f.store.redoCommit = true
	f.store.mu.Unlock()
	redo := commitAt(t, f, 90, 95, 12)
	if MarkSequence(redo.Floor) != MarkSequence(on.Floor) || MarkSequence(redo.NextFloor) != MarkSequence(on.NextFloor) {
		t.Fatalf("redo commit moved floor %d->%d, next %d->%d", MarkSequence(on.Floor), MarkSequence(redo.Floor), MarkSequence(on.NextFloor), MarkSequence(redo.NextFloor))
	}
}

// trimLog records T2 calls and committer points in order.
type trimLog struct {
	mu     sync.Mutex
	events []string
	floors []uint64
}

func (l *trimLog) add(e string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

func (l *trimLog) Trim(_ context.Context, floor index.Mark) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, "trim")
	l.floors = append(l.floors, MarkSequence(floor))
	return nil
}

// TestTrimRunsAfterTheRereadOnly (S6, B2; plan 6.1 items 1, 2 and 7): T2
// runs only after a commit's record was reread (C5) and its layer dropped,
// with exactly the record's floor, never for a record without a floor,
// never for the redo commit (I7), never with Trim off, and never after
// StopTrim.
func TestTrimRunsAfterTheRereadOnly(t *testing.T) {
	f, _ := reuseFixture(t, true)
	log := &trimLog{}
	f.store.config.Trim, f.store.config.Trimmer = true, log
	setHook(f.store, log.add)
	f.apply(f.create("a", fsapi.Regular, commitObject))
	wait := func() { f.store.trims.Wait() }
	var recs []index.Checkpoint
	for k := uint64(1); k <= 5; k++ {
		recs = append(recs, commitAt(t, f, 10*k, 10*k+5, k+1))
		wait()
	}
	var want []uint64
	for _, r := range recs {
		if MarkSequence(r.Floor) != 0 {
			want = append(want, MarkSequence(r.Floor))
		}
	}
	if len(want) == 0 || !slices.Equal(log.floors, want) {
		t.Fatalf("trims at floors %v, want %v", log.floors, want)
	}
	last := ""
	for _, e := range log.events {
		if e == "trim" && last != "layer-dropped" {
			t.Fatalf("T2 ran after %q, not after the reread and layer drop: %v", last, log.events)
		}
		if e != "trim" {
			last = e
		}
	}
	if !slices.Contains(log.events, "commit-reread") {
		t.Fatalf("no reread point: %v", log.events)
	}
	n := len(log.floors)
	f.store.mu.Lock()
	f.store.redoCommit = true
	f.store.mu.Unlock()
	commitAt(t, f, 60, 65, 7)
	wait()
	f.store.config.Trim = false
	commitAt(t, f, 70, 75, 8)
	wait()
	f.store.config.Trim = true
	f.store.StopTrim()
	if r := commitAt(t, f, 80, 85, 9); MarkSequence(r.Floor) == 0 {
		t.Fatal("fixture: no floor after StopTrim")
	}
	wait()
	if len(log.floors) != n {
		t.Fatalf("T2 ran for the redo commit, with Trim off or after StopTrim: %v", log.floors[n:])
	}
}

// receiptSlots lists the slots of the receipts the index holds.
func receiptSlots(t *testing.T, s *Store) []uint64 {
	t.Helper()
	var slots []uint64
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.eachReceipt(func(r Receipt) error {
		if _, ok, err := s.cat.operationSlot(r.ID); !ok || err != nil {
			t.Fatalf("receipt %d has no opid: %v", r.Sequence, err)
		}
		slots = append(slots, r.Sequence)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return slots
}

// TestReceiptWindow (S6, B5, D3): with Trim on, each commit deletes the
// receipts and operation IDs at or below the floor slot of the last
// committed record, so the index keeps receipts only in (floor, slots];
// every record's slots minus receipts stays at or below its floor slot.
// Trim off and the redo commit delete none; Export refuses an image with
// a receipt floor (catalog image 3.0 is not built, K9 callers refuse).
func TestReceiptWindow(t *testing.T) {
	f, _ := reuseFixture(t, true)
	f.store.config.Trim = false
	f.apply(f.create("a", fsapi.Regular, commitObject))
	for k := uint64(1); k <= 5; k++ {
		commitAt(t, f, 10*k, 10*k+5, k+1)
	}
	if got := receiptSlots(t, f.store); len(got) != 6 || got[0] != 1 {
		t.Fatalf("Trim off: receipts %v", got)
	}
	f.store.config.Trim = true
	var recs []index.Checkpoint
	for k := uint64(6); k <= 10; k++ {
		recs = append(recs, commitAt(t, f, 10*k, 10*k+5, k+1))
	}
	last := recs[len(recs)-1]
	prev := recs[len(recs)-2]
	if MarkSequence(prev.Floor) == 0 || prev.Floor.Slots == 0 {
		t.Fatalf("fixture: no floor slot %+v", prev.Floor)
	}
	got := receiptSlots(t, f.store)
	if len(got) == 0 || got[0] != prev.Floor.Slots+1 || got[len(got)-1] != last.Through.Slots {
		t.Fatalf("receipts %v, want (%d, %d]", got, prev.Floor.Slots, last.Through.Slots)
	}
	for _, r := range recs {
		if r.Totals.Receipts > r.Through.Slots || r.Through.Slots-r.Totals.Receipts > r.Floor.Slots {
			t.Fatalf("record %d: %d slots, %d receipts, floor slot %d", r.Epoch, r.Through.Slots, r.Totals.Receipts, r.Floor.Slots)
		}
	}
	// A repeat of an operation whose receipt was deleted is refused, not
	// taken as a duplicate no-op.
	old := f.write(commitObject, 0, []byte{1})
	old.Position.Sequence = 2
	if err := f.store.Apply(t.Context(), old); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("repeat below the receipt floor: %v", err)
	}
	if _, err := f.store.Export(t.Context()); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("Export below a receipt floor: %v", err)
	}
	f.store.mu.Lock()
	f.store.redoCommit = true
	f.store.mu.Unlock()
	before := len(receiptSlots(t, f.store))
	redo := commitAt(t, f, 110, 115, 12)
	if n := len(receiptSlots(t, f.store)); n != before+1 || redo.Totals.Receipts != uint64(n) {
		t.Fatalf("redo commit deleted receipts: %d -> %d", before, n)
	}
}

// TestNoTrimAfterAFailedCommit (S6, plan 6.1 item 1; review k55s6 round 1
// point 4, mutant T16): a commit that fails at C5 (its record reads back
// different) runs no T2, although its record names a floor; only a
// commit whose reread succeeded may trim.
func TestNoTrimAfterAFailedCommit(t *testing.T) {
	f, _ := reuseFixture(t, true)
	log := &trimLog{}
	f.store.config.Trim, f.store.config.Trimmer = true, log
	var fail atomic.Bool
	setHook(f.store, func(e string) {
		log.add(e)
		if e == "commit-meta" && fail.Load() {
			// C5's reread then finds another record than C4 wrote.
			if err := f.store.idx.Update(func(w index.Writer) error {
				return w.Put(index.Meta, index.StateKey, []byte("not the record"))
			}); err != nil {
				t.Error(err)
			}
		}
	})
	f.apply(f.create("a", fsapi.Regular, commitObject))
	var last index.Checkpoint
	for k := uint64(1); k <= 3; k++ {
		last = commitAt(t, f, 10*k, 10*k+5, k+1)
		f.store.trims.Wait()
	}
	n := len(log.floors)
	if n == 0 || MarkSequence(last.NextFloor) == 0 {
		t.Fatalf("fixture: trims %v, next_floor %d", log.floors, MarkSequence(last.NextFloor))
	}
	fail.Store(true)
	f.apply(f.write(commitObject, 0, []byte{40}))
	f.store.NoteSeal(sealMark(f, 40, 4))
	f.store.Note(journalMark(f, 45, 5))
	if err := f.store.flushLayer(t.Context(), false); err == nil {
		t.Fatal("fixture: the commit did not fail at C5")
	}
	f.store.trims.Wait()
	if len(log.floors) != n {
		t.Fatalf("T2 ran after a failed commit: floors %v", log.floors[n:])
	}
}
