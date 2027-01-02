package normalnode

// A node that is admitted and keeps no copy of the volume, beside a takeover (docs/design/Fourth-node.md, slice 3b). A is node 3, B is node 4, C is
// node 2, and D is node 5.

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// Any two of A, B and C can be the ones that a takeover leaves, and they have to find the record of D. One of them is not enough, two are. For a
// node with a copy one other is enough, and D is none.
func TestTheFourthNodeNeedsTwoJoinRecords(t *testing.T) {
	for _, pair := range [][2]byte{{2, 3}, {2, 4}, {3, 4}} {
		w := newFenceWorldOf(t, 2, 3, 4, 5)
		w.host(2)
		first := w.start(pair[0])
		d := w.start(5)
		w.waits(d, "")
		w.waits(first, "")
		if got := w.joins(first); !slices.Contains(got, w.joinOf(d, 5)) {
			t.Fatalf("node %d has no record of D: %+v", pair[0], got)
		}
		second := w.start(pair[1])
		w.installs(d)
		w.installs(first)
		for _, n := range []*Node{first, second} {
			if got := w.joins(n); !slices.Contains(got, w.joinOf(d, 5)) {
				t.Fatalf("%+v", got)
			}
		}
	}
}

// Behind the promise of B or C no new launch of D joins, and no controller hears of one. One that it heard of before joins still, as the attempt
// waits for its record. The controller asks D nothing, and D leads nothing.
func TestNoNewLaunchOfTheFourthNodeJoinsBehindThePromise(t *testing.T) {
	w := newFenceWorldOf(t, 2, 3, 4, 5)
	b, c, d := w.start(4), w.start(2), w.start(5)
	for _, n := range []*Node{b, c, d} {
		w.installs(n)
	}
	h := w.hosts[2]
	pair := [2]record.Launch{{Node: id(4), Incarnation: b.lifetime.Identity().Incarnation}, {Node: id(2), Incarnation: c.lifetime.Identity().Incarnation}}
	if _, err := d.TakeoverRuns(w.route(d))(t.Context(), h.auth, pair); err == nil {
		t.Error("D reads the launches for an attempt")
	}
	if err := d.TakeoverSettleFloors(w.route(d))(t.Context(), FloorWords{New: true}); err == nil {
		t.Error("D has a floor")
	}
	w.stop[5]()
	d1, d2 := record.Launch{Node: id(5), Incarnation: id(77)}, record.Launch{Node: id(5), Incarnation: id(78)}
	hears := func(l record.Launch) bool {
		f := planFacts{authority: h.auth, hash: h.hash(), peers: map[record.UUID]record.Launch{l.Node: l}, disk: c.factsDisk(t.Context(), h.auth, h.hash())}
		return slices.Contains(c.factsLaunches(f), l)
	}
	if !hears(d1) {
		t.Fatal("a launch of D that can join")
	}
	w.promises(b, 4)
	w.promises(c, 2)
	if !hears(d1) || hears(d2) {
		t.Fatal(hears(d1), hears(d2))
	}
	if said := w.brings(c, 5, d2); said.State != record.FenceNotSaid {
		t.Fatalf("%+v", said)
	}
	if said := w.brings(c, 5, d1); said.State != record.FenceTold {
		t.Fatalf("the attempt waits for it: %+v", said)
	}
	runs, err := c.TakeoverRuns(w.route(c))(t.Context(), h.auth, pair)
	if err != nil {
		t.Fatal(err)
	}
	of := 0
	for _, r := range runs {
		if r.Daemon.Node == id(5) {
			of++
		}
	}
	if of != 2 { // the one that is over, and d1
		t.Errorf("the attempt excludes %d launches of D: %+v", of, runs)
	}
	w.waits(w.start(5), "JOINS_CLOSED")
}

// By the ordered port without the mesh nothing would have a choice of D wait for a second disk, and no takeover would see that. So with the keys
// of one D has no origin there, and serves nobody.
func TestTheFourthNodeServesOnlyWithTheSecondDisk(t *testing.T) {
	w := newFenceWorldOf(t, 2, 3, 4, 5)
	roles := roleConfig(t)
	w.host(5).cfg.Replication.Roles = &roles
	d := w.start(5)
	w.start(2)
	w.start(4)
	w.installs(d)
	r := d.repl.roles
	if !r.cfg.successors {
		t.Fatal("the daemon has the keys of a takeover")
	}
	h := w.hosts[5]
	if err := r.buildOrigin(h.auth, h.hash(), id(78)); !errors.Is(err, errNoSecondDisk) || r.origin != nil {
		t.Fatal(err)
	}
}

// What B and C confirmed of D's journal is all that D's clients rest on. So a disk with such a word and without the frames is no witness, whether
// nothing of D is here or too little. The survey itself cannot see that: a frame of A also names frames of D that D had alone.
func TestAWordAboutTheFourthNodeStays(t *testing.T) {
	u := newUnopened(t)
	u.auth.Admitted = append(slices.Clone(u.auth.Admitted), id(5))
	s := record.OriginStream{Origin: id(5), Journal: id(222)}
	if got := withoutCopy(u.auth, u.c.self.Node, map[record.UUID]bool{id(2): true, id(3): true, id(4): true}); len(got) != 0 {
		t.Errorf("without a word nothing of D has to be here: %+v", got)
	}
	d := planDisk{words: map[record.OriginStream][]record.NormalRef{s: {{Stream: s, Sequence: 3}}}}
	u.c.compareWords(t.Context(), u.auth, &d)
	if !slices.ContainsFunc(d.streams, func(p planStream) bool { return p.stream == s && p.err != nil }) {
		t.Errorf("%+v", d.streams)
	}
}

// Behind a takeover D had no right. If it stayed away, the next survey knows no launch of it, and still nobody waits for its word.
func TestNobodyWaitsForTheFourthNodeBehindATakeover(t *testing.T) {
	a := newFenceWorldOf(t, 2, 3, 4, 5).host(2).auth
	launch := func(n byte) record.Launch { return record.Launch{Node: id(n), Incarnation: id(n + 90)} }
	for _, c := range []struct {
		gone []record.Launch
		want []record.UUID
	}{{nil, []record.UUID{id(5)}}, {[]record.Launch{launch(5), launch(2)}, []record.UUID{id(5), id(2)}}, {[]record.Launch{launch(4)}, []record.UUID{id(5)}}} {
		if got := goneOf(a, a, c.gone); !slices.Equal(got, c.want) {
			t.Errorf("behind %v nobody waits for %v, want %v", c.gone, got, c.want)
		}
	}
	moved := a // the copy of 3 goes to 5, which an earlier takeover stopped or which never ran
	moved.Volumes = slices.Clone(a.Volumes)
	moved.Volumes[0].Replicas = []record.UUID{id(2), id(4), id(5)}
	for _, gone := range [][]record.Launch{nil, {launch(3)}, {launch(3), launch(5)}} {
		if got := goneOf(a, moved, gone); !slices.Equal(got, []record.UUID{id(3), id(5)}) {
			t.Errorf("behind %v and with a new copy nobody waits for %v", gone, got)
		}
	}
	a.Admitted = a.Admitted[:3]
	if got := goneOf(a, a, nil); len(got) != 0 {
		t.Errorf("of three nodes: %v", got)
	}
}

func TestWhichCopiesATakeoverKnows(t *testing.T) {
	four := newFenceWorldOf(t, 2, 3, 4, 5).host(2).auth
	if err := takeover.KnowsCopies(four); err != nil {
		t.Fatal(err)
	}
	if got := keptByLost(four, four.OwnerPartner.Node); !slices.Equal(got, []record.UUID{id(5), id(4)}) {
		t.Errorf("A brings the journals of %v to its disk", got)
	}
	for name, change := range map[string]func(*record.NormalAuthority){
		"five nodes":            func(a *record.NormalAuthority) { a.Admitted = append(slices.Clone(a.Admitted), id(6)) },
		"four copies":           func(a *record.NormalAuthority) { a.Volumes[0].Replicas = a.Admitted },
		"two copies":            func(a *record.NormalAuthority) { a.Volumes[0].Replicas = a.Volumes[0].Replicas[:2] },
		"two volumes":           func(a *record.NormalAuthority) { a.Volumes = append(a.Volumes, a.Volumes[0]) },
		"B keeps no copy":       func(a *record.NormalAuthority) { a.OwnerPartner.Node = id(5) },
		"a copy at nobody":      func(a *record.NormalAuthority) { a.Volumes[0].Replicas = []record.UUID{id(3), id(4), id(6)} },
		"D beside transactions": func(a *record.NormalAuthority) { a.ManifestSHA256 = record.RunsManifest() },
	} {
		a := four
		a.Volumes = slices.Clone(four.Volumes)
		change(&a)
		if err := takeover.KnowsCopies(a); err == nil {
			t.Error(name)
		}
	}
}
