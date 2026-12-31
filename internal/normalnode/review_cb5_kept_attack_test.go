package normalnode

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// keptAt45 is a view with 45 claims whose first turn published at 45 and kept them all; set: behind a snapshot set.
func keptAt45(t *testing.T, seed uint64, set bool) (*retireWorld, fsapi.ObjectID) {
	w := newRetireWorld(t, seed, 16)
	n, gate := withGate(w.clientWorld, w.p)
	w.p.o.Interval = time.Hour
	file := w.file(roleC, "file")
	w.file(roleB, "of B")
	for range 43 {
		if code := w.write(file); code != fsapi.OK {
			t.Fatal(code)
		}
	}
	w.net.settle()
	w.copies.feedAll()
	if set {
		w.ofASet(n, gate)
		w.p.owes.Store(false)
	}
	w.without(func() {
		if err := w.p.timed(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
	if o := w.p.observed(); !errors.Is(o.Kept, errKept) || len(w.live()) != 45 {
		t.Fatalf("%d claims, %+v", len(w.live()), o)
	}
	return w, file
}

// Attack: an ordinary turn, no set at all, publishes, proves and keeps the claims. Does a view that gets full behind it get room soon?
func TestReviewCb5AnOrdinaryTurnThatKeeps(t *testing.T) {
	w, file := keptAt45(t, 8970, false)
	go w.p.runBeside(w.p.ctx, nil)
	more, code := w.fillAgain(file)
	if !w.roomWithin(6*time.Second, 2*16) {
		serial, low := w.p.unproven()
		t.Fatalf("no room within 6 s; %d writes more, then %v; newest %d, low %v; %+v", more, code, serial, low, w.p.observed())
	}
}

// A turn that proves its checkpoint and then fails counts the same way: the view asks for the next one.
func TestATurnThatFailsBehindItsProofCountsFromBefore(t *testing.T) {
	w := newRetireWorld(t, 8972, 16)
	w.fed(40)
	host := w.hosts[roleA]
	had := host.catchUp.Swap(&CatchUp{round: &catchUpRound{}}) // it knows no copy of the origin: no reason to wait, but a fault
	err := w.p.timed(t.Context())
	host.catchUp.Store(had)
	o := w.p.observed()
	if err == nil || o.ProvenCut < 40 || len(w.live()) != 40 {
		t.Fatalf("%v; %d claims; %+v", err, len(w.live()), o)
	}
	if _, low := w.p.unproven(); !low {
		t.Fatal("the room counts from the new checkpoint, and nothing left the view")
	}
	if err := w.p.timed(t.Context()); err != nil || w.p.unretired || len(w.live()) != 0 {
		t.Fatalf("the next turn: %v, the mark %v, %d claims", err, w.p.unretired, len(w.live()))
	}
}

// Attack: every turn behind the set keeps the claims, while a client writes slowly. The turns are at most one for each new slot, and a full
// view, which makes none, asks for no more of them. Then the reason goes away, and one more turn clears the mark.
func TestReviewCb5TurnsWhileTheClaimsStay(t *testing.T) {
	w, file := keptAt45(t, 8971, true)
	host := w.hosts[roleA]
	had := host.catchUp.Swap(nil)
	for range 11 {
		if code := w.write(file); code != fsapi.OK {
			t.Fatal(code)
		}
	}
	go w.p.runBeside(w.p.ctx, nil)
	first, writes := w.p.observed().Passes, 0
	for code := fsapi.OK; code == fsapi.OK && writes < 64; {
		if code = w.write(file); code == fsapi.OK {
			writes++
		}
		w.net.settle()
		w.copies.feedAll()
		time.Sleep(1100 * time.Millisecond)
	}
	time.Sleep(1500 * time.Millisecond)
	full := w.p.observed().Passes
	time.Sleep(2500 * time.Millisecond)
	o := w.p.observed()
	t.Logf("%d writes, %d turns, then %d; %d claims; %v", writes, full-first, o.Passes-full, len(w.live()), o.Kept)
	if o.Passes != full || full-first > uint64(writes)+2 || full == first {
		t.Error("the loop spins")
	}
	host.catchUp.Store(had)
	w.p.cancel()
	<-w.p.done
	if err := w.p.timed(t.Context()); err != nil {
		t.Fatal(err)
	}
	if w.p.unretired || len(w.live()) >= 16 { // what is above the last checkpoint stays
		t.Fatalf("the mark stays: %v, %d claims", w.p.unretired, len(w.live()))
	}
	if _, low := w.p.unproven(); low {
		t.Fatal("low behind a turn that took all")
	}
}
