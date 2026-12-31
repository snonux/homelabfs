package normalnode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// tampered is a node's store of starts that knows no later agreed start than held, and that reads none if bad.
type tampered struct {
	*keepstore.Starts
	held *keepstore.KeptStart
	bad  error
}

func (s *tampered) Agreed() (keepstore.KeptStart, bool) {
	if s.held != nil {
		return *s.held, true
	}
	return s.Starts.Agreed()
}

func (s *tampered) LoadDigest(ctx context.Context, d record.Hash) (*origintxn.Start, []storage.Snapshot, bool, error) {
	if s.bad != nil {
		return nil, nil, false, s.bad
	}
	return s.Starts.LoadDigest(ctx, d)
}

// passes has n rounds of trims of all nodes, each after a step of the services. It returns what stopped each node last,
// and how much is gone from each journal and copy.
func (w *cutWorld) passes(n int) (stopped [roles]error, gone [roles]map[int]uint64) {
	w.t.Helper()
	for range n {
		for _, svc := range w.svc {
			svc.step(w.t.Context())
		}
		w.carry()
		for m := range w.nodes {
			stopped[m] = w.trim(m)
		}
	}
	for m := range w.nodes {
		gone[m] = w.gone(m)
	}
	return stopped, gone
}

// What holds a trim below a start: no start on which all agree, a pin of the survey, a category that
// nobody surveyed, a start that this node cannot read any more, one of another authority, a node that nobody hears. One that
// learns of no later start trims below the one that it knows. Behind all that, the recovery has the whole history.
func TestWhatHoldsATrimBelowAStart(t *testing.T) {
	w := newCutWorld(t, 692, vfs.Lose)
	var stores [roles]*tampered
	surveyed := restSurveyed()
	w.options = func(m int, o *CatchUpOptions) {
		stores[m] = &tampered{Starts: w.stores[m]}
		o.Retention = &CatchUpRetention{Leases: &startLeaser{starts: stores[m], holds: gcNoHolds{}, survey: func(context.Context, record.UUID) ([]retention.Pin, []retention.Category, error) {
			return w.pins, surveyed, nil
		}}}
	}
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.rounds()
	none := func(what string, stopped [roles]error, gone [roles]map[int]uint64) {
		t.Helper()
		for m := range roles {
			if len(gone[m]) != 0 {
				t.Fatalf("%s: node %d trimmed %v (%v)", what, m, gone[m], stopped[m])
			}
		}
	}

	for m := range w.nodes {
		if err := w.trim(m); !errors.Is(err, errTrimNoStart) {
			t.Fatalf("node %d without an agreed start: %v", m, err)
		}
	}
	w.known(4)

	surveyed = nil
	stopped, gone := w.passes(6)
	none("nobody surveyed the rest", stopped, gone)
	surveyed = restSurveyed()

	for _, s := range stores {
		s.held = &keepstore.KeptStart{Authority: record.Hash{1}, Serial: 9}
	}
	stopped, gone = w.passes(6)
	none("another authority's start", stopped, gone)
	for m, err := range stopped {
		if !errors.Is(err, errTrimNoStart) {
			t.Fatalf("node %d under another authority's start: %v", m, err)
		}
		stores[m].held = nil
	}

	lost := errors.New("a bad block")
	for _, s := range stores {
		s.bad = lost
	}
	stopped, gone = w.passes(6)
	none("a start that nobody can read", stopped, gone)
	for m, err := range stopped {
		if !errors.Is(err, lost) {
			t.Fatalf("node %d with a start that it cannot read: %v", m, err)
		}
		stores[m].bad = nil
	}

	ofC := w.svc[roleC].current().own.Stream()
	w.pins = []retention.Pin{{Category: retention.CategorySnapshot, Stream: ofC, From: 1, ID: "a snapshot"}}
	stopped, gone = w.passes(6)
	for m := range roles {
		if stopped[m] != nil || gone[m][roleC] != 0 || gone[m][roleA] == 0 {
			t.Fatalf("node %d under a pin on C's journal: %v, %v", m, gone[m], stopped[m])
		}
	}
	w.pins = nil
	w.trimmedAll(nil)

	one, _ := w.stores[roleB].Agreed()
	stores[roleB].held = &one
	_, before := w.passes(4)
	w.known(4)
	_, gone = w.passes(6)
	if gone[roleB][roleA] != before[roleB][roleA] || gone[roleA][roleA] <= before[roleA][roleA] || gone[roleC][roleA] <= before[roleC][roleA] {
		t.Fatalf("B knows no later start: before %v, now %v", before, gone)
	}
	if last := one.At(w.svc[roleA].current().own.Stream()); gone[roleB][roleA] >= last.Sequence {
		t.Fatalf("B trimmed %d of A's frames, and its start cuts at %d", gone[roleB][roleA], last.Sequence)
	}

	stores[roleB].held = nil

	_, before = w.passes(6)
	w.silent = roleC // it hears the others, so it may trim
	w.known(3)
	_, gone = w.passes(6)
	if !maps.Equal(gone[roleA], before[roleA]) || !maps.Equal(gone[roleB], before[roleB]) || gone[roleC][roleA] <= before[roleC][roleA] {
		t.Fatalf("nobody hears C: before %v, now %v", before, gone)
	}

	w.stop2()
	w.cut(false)
	got, whole := w.recovered()
	sameHistory(t, "behind all that held", got, whole)
}

// A has so much work that a new start is agreed between each two passes. A release takes two passes under one start,
// so the second goes on under the start of the first, and frames do go.
func TestATrimGoesOnUnderTheStartOfItsRelease(t *testing.T) {
	w := newCutWorld(t, 693, vfs.Lose)
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	last := w.known(3)
	for range 8 {
		for m := range w.nodes {
			if err := w.trim(m); err != nil {
				t.Fatal(m, err)
			}
		}
		w.more()
		last = w.agreed(last.Serial)
		w.everyone(last)
	}
	for m := range w.nodes {
		if g := w.gone(m); g[roleA] == 0 || g[roleC] == 0 {
			t.Errorf("node %d never carried a release out: %v", m, g)
		}
	}
	w.stop2()
	w.cut(true)
	got, whole := w.recovered()
	sameHistory(t, "starts between the passes", got, whole)
}

// B lets own writes of A go once they are on its disk, and pins its copy of A's journal from the oldest of them on. The
// pin ends at the last start of which B knows that all agree, and at no start that B only keeps.
func TestAnAgreedStartEndsBsPin(t *testing.T) {
	var w *startsWorld
	w = newStartsWorld(t, 695, func(m int, _ *startsConfig) {
		if m == roleB {
			w.nodes[m].r.roles.cfg.holds = func(ctx context.Context, frames []record.NormalRef) error { return w.svc[m].holds(ctx, frames) }
		}
	})
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.write("theirs", "own")
	w.rounds()
	released := func() (from uint64) {
		w.until("release of an own write of A", func() bool {
			from, _, _ = w.pinnedFrom(roleB)
			return from != 0
		})
		return from
	}
	one := w.agreed(0)
	oldest := released()
	for n := range 3 {
		w.write(fmt.Sprint("theirs ", n), fmt.Sprint("own ", n))
		one = w.agreed(one.Serial)
	}
	w.until("agreed start behind the oldest of them", func() bool {
		at, _ := w.stores[roleB].Agreed()
		return at.At(w.streamOfA()).Sequence > oldest
	})
	released()

	s := w.nodes[roleB].r.roles
	ends, err := pinEnds(nil).withStart(w.authority, s.cfg.runs.starts)
	at, _ := w.stores[roleB].Agreed()
	if err != nil || ends.covered(w.streamOfA()) != at.At(w.streamOfA()).Sequence {
		t.Fatal(ends, err)
	}
	last, _ := w.stores[roleB].Last()
	if last.Serial <= at.Serial {
		t.Fatalf("B keeps no start behind the agreed one: %d and %d", last.Serial, at.Serial)
	}
	starts, cut := s.cfg.runs.starts, at.At(w.streamOfA()).Sequence
	with, _, _ := w.pinnedFrom(roleB)
	s.cfg.runs.starts = nil
	without, _, held := w.pinnedFrom(roleB)
	if s.cfg.runs.starts = starts; !held || without != 1 || with > cut+1 || with < cut-3 { // the cut can lie within a slot. What B forgot by a start is pinned from the agreed one on, and from the first frame if there is none
		t.Fatalf("the agreed start cuts at %d; the pin is at %d, and without starts at %d", cut, with, without)
	}
	next := w.authority
	next.RegistryRevision++
	if ends, err := pinEnds(nil).withStart(next, starts); err != nil || len(ends) != 0 {
		t.Fatal("the start of another authority ended the pin:", ends, err)
	}
}
