package normalnode

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Review of the design of 9d5 slice 6c5. These tests use the view and the producer of
// today and retire by hand, as the design describes the turn. They pin facts of the code
// that the design rests on, or that contradict it.

// r9Turn is the turn of the design: both marks at k, then the claims of these slots.
func (w *claimWorld) r9Turn(k record.SelectedRef, slots ...uint64) (err error) {
	w.t.Helper()
	var ids []fsapi.UUID
	for _, c := range w.claims() {
		for _, s := range slots {
			if c.Stage.Slot.Serial == s {
				ids = append(ids, c.Stage.Claim)
			}
		}
	}
	w.machine(func(cl *closure) {
		ctx := w.t.Context()
		err = errors.Join(cl.view.MarkBacking(ctx, k, false, []byte("installed")), cl.view.MarkBacking(ctx, k, true, []byte("durable")),
			cl.view.Retire(ctx, k, ids, []byte("replacement")))
	})
	return err
}

// r9Writes makes up to n slots with small writes to one file and returns the last code.
func (w *claimWorld) r9Writes(file fsapi.ObjectID, n int) (made int, code fsapi.Errno) {
	w.t.Helper()
	for ; made < n; made++ {
		c := fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(fmt.Sprint("write ", made))}
		if code = w.done([]int{roleB, roleC}[made%2], c).Code; code != fsapi.OK {
			return made, code
		}
		claims := w.claims()
		w.ledger = append(w.ledger, claims[len(claims)-1])
	}
	return made, fsapi.OK
}

func (w *claimWorld) r9Cut(serial uint64) record.SelectedRef {
	return w.ledger[serial-1].Evidence.Selected
}

// A turn that retires a part of the claims drops the version at K, if a newer one is
// visible. The rest can then never go through K: "a later pass retires it without a new
// checkpoint" does not hold. With the usual distance of 16 slots the view fills up before
// the next checkpoint is due, and every write is refused for good.
func TestR9D56C5LeftoverClaims(t *testing.T) {
	w := newClaimWorld(t, 9950, 256)
	stopProducer(t, w.p)
	w.p = w.producerAt(roleA, w.disk, 16)
	file := w.file(roleC, "file")
	w.ledger = w.claims()
	if made, code := w.r9Writes(file, 4); made != 4 {
		t.Fatal(made, code)
	}
	copies := copiesFor(w.clientWorld)
	copies.feedAll() // the memory role lets 1 to 5 go; then the delivery is behind
	copies.releases("first", false)
	if made, code := w.r9Writes(file, 55); made != 55 {
		t.Fatal(made, code)
	}
	w.mustPass(w.p)
	w.provenAt(w.p, w.disk, 60)
	if made, code := w.r9Writes(file, 2); made != 2 { // clients go on while the pass reads
		t.Fatal(made, code)
	}
	k := w.r9Cut(60)
	if err := w.r9Turn(k, 1, 2, 3, 4, 5); err != nil {
		t.Fatal(err)
	}
	copies.feedAll()
	copies.releases("then", false) // a moment later the role has released all of them
	var rest []uint64
	for s := uint64(6); s <= 60; s++ {
		rest = append(rest, s)
	}
	err := w.r9Turn(k, rest...)
	t.Logf("the rest, in a later pass: %v", err)
	if !errors.Is(err, fsapi.Stale) {
		t.Fatalf("the rest went: %v", err)
	}
	n, code := w.r9Writes(file, 64)
	t.Logf("%d more slots, then %v", n, code)
	if code != fsapi.Unavailable { // no pass has seen the full view yet; NoSpace before 6c5e
		t.Fatal(code)
	}
	for range 3 {
		if err := w.p.pass(t.Context()); err != nil && !errors.Is(err, errCheckpointIdle) {
			t.Fatal(err)
		}
		if _, code := w.r9Writes(file, 1); code != fsapi.NoSpace {
			t.Fatal(code)
		}
	}
	newest, _ := w.closureOfA().published.Newest()
	t.Logf("newest slot %d, claims %d, checkpoint at %d", newest.Slot.Serial, len(w.claims()), w.p.observed().ProvenCut)
	if w.p.observed().ProvenCut != 60 {
		t.Fatal("a new checkpoint came after all")
	}
	// Until 2026-12-31 the producer did not see that the room is low: it counted from 60. Now a turn that kept the claims does not move that.
	if _, low := w.p.unproven(); !low {
		t.Fatal("the producer does not see that the room is low")
	}
}

// The marks were in the baseline's bytes: at the same cut it had another name after them.
// Since 6c5c they stay out (finding Z4), and the name is the same.
func TestR9D56C5MarksChangeTheBaseline(t *testing.T) {
	w := newClaimWorld(t, 9951, 256)
	w.more(3)
	w.mustPass(w.p)
	state := func() (s logicalview.RecoveryState) {
		w.machine(func(cl *closure) {
			var err error
			if s, err = cl.view.CheckpointState(t.Context(), w.r9Cut(3)); err != nil {
				t.Fatal(err)
			}
		})
		return s
	}
	name := func() string {
		s := state()
		s.Claims = nil
		b, err := baseline.New(w.authority, s)
		if err != nil {
			t.Fatal(err)
		}
		b, err = b.WithRanges(w.newest().whole.Ranges)
		if err != nil {
			t.Fatal(err)
		}
		raw, _, err := b.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return closurestore.Reference(raw).Name
	}
	if err := w.p.closeStore(); err != nil {
		t.Fatal(err)
	}
	before, published := name(), w.newest().manifest.Baseline.Name
	if before != published {
		t.Fatal("not even the same without a mark")
	}
	if err := w.r9Turn(w.r9Cut(3)); err != nil { // no claim at all
		t.Fatal(err)
	}
	if after := name(); after != before {
		t.Fatal("the marks count")
	}
}

// Damage that the healing of 6c5c is for kept the store shut once it was opened again, and
// an uncertain rename asks for exactly that. Since 6c5c the producer knows its checkpoint
// and the store opens (finding Z2). A new lifetime knows nothing: there it stays shut, and
// nothing is published any more, with new slots or without.
func TestR9D56C5DamagedStoreDoesNotReopen(t *testing.T) {
	for _, file := range []string{"manifest", "CURRENT"} {
		t.Run(file, func(t *testing.T) {
			w := newClaimWorld(t, 9952, 256)
			w.more(2)
			w.mustPass(w.p)
			if file == "manifest" {
				file = fmt.Sprintf("manifest-%x", w.p.observed().Current)
			}
			if damage(t, w.disk.Simulator, file, nil) != 1 {
				t.Fatal("no such file")
			}
			if err := w.p.closeStore(); err != nil { // as p.open does after ErrUncertain
				t.Fatal(err)
			}
			w.more(1)
			w.mustPass(w.p)
			w.provenAt(w.p, w.disk, 3)
			if file != "CURRENT" {
				file = fmt.Sprintf("manifest-%x", w.p.observed().Current)
			}
			if damage(t, w.disk.Simulator, "/"+file, nil) != 1 {
				t.Fatal("no such file")
			}
			w.restart()
			for range 2 {
				w.more(1)
				if err := w.p.pass(t.Context()); !errors.Is(err, closurestore.ErrCorrupt) {
					t.Fatal(err)
				}
			}
		})
	}
}

// The manifest before the current one is part of the proof. A new lifetime never read it, so
// there it stays damaged; TestClientCheckpointAgainAtTheSameCut has the healing.
func TestR9D56C5DamagedPredecessor(t *testing.T) {
	w := newClaimWorld(t, 9953, 256)
	w.more(2)
	w.mustPass(w.p)
	first := fmt.Sprintf("manifest-%x", w.p.observed().Current)
	w.more(2)
	w.p.wrote = false
	w.mustPass(w.p)
	if damage(t, w.disk.Simulator, first, nil) != 1 {
		t.Fatal("no such file")
	}
	w.restart() // the proof is asked again, as before a retirement
	err := w.p.pass(t.Context())
	t.Log(err)
	if !errors.Is(err, errNotProven) || !strings.Contains(err.Error(), "the one before it") {
		t.Fatal(err)
	}
}

// Claims need not go in the order of their slots: the next checkpoint is whole.
func TestR9D56C5GapsBetweenRetired(t *testing.T) {
	w := newClaimWorld(t, 9954, 256)
	w.more(6)
	w.mustPass(w.p)
	if err := w.r9Turn(w.r9Cut(6), 1, 2, 4, 6); err != nil {
		t.Fatal(err)
	}
	w.more(2)
	w.mustPass(w.p)
	w.judge(8, 6, 8)
	if err := w.r9Turn(w.r9Cut(8), 3, 5, 7, 8); err != nil {
		t.Fatal(err)
	}
	w.more(1)
	w.mustPass(w.p)
	w.judge(9, 6, 8, 9)
}
