package normalnode

// The end result of S1 to S5 (task ad5, T8b): A's disk is gone, and each living node builds the view of the next authority
// from its own disk alone.

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

// givesUpA is S4 for a lost A. No client was at A, whose client path refuses each call; B lost its RAM with its power, so without
// that word there is no proof.
func (p *pairOf) givesUpA(authority record.NormalAuthority) {
	p.t.Helper()
	gone := authority.Sequencer
	a := survey.Attempt{Authority: authority, Promise: p.promise, Excluded: []record.Launch{gone}}
	said := slices.Concat(p.sets[0].Records, p.sets[1].Records)
	if _, err := survey.LostSequencer(a, []record.Launch{gone}, said); !errors.Is(err, survey.ErrOwnWrites) {
		p.t.Fatalf("without a word about A's own clients: %v", err)
	}
	a.NoOwnWrites = true
	proven, err := survey.LostSequencer(a, []record.Launch{gone}, said)
	if err != nil {
		p.t.Fatal(err)
	}
	p.basis = survey.BasisOf(proven)
}

// view is what node r builds from its own disk, which has to be what both had at S5.
func (w *lastWorld) view(r *nodeReport, promise record.TransitionPromise, agreed record.Hash) (*nextview.View, nextview.Input) {
	w.t.Helper()
	both, err := r.pair(w.t.Context(), agreed)
	if err != nil {
		w.t.Fatal(err)
	}
	disks := both.Disks
	if len(disks) != 2 || disks[0].Reporter.Node == w.nodes[roleA].launch.Node || disks[1].Reporter.Node == w.nodes[roleA].launch.Node {
		w.t.Fatalf("%d disks", len(disks))
	}
	cfg := w.nodes[roleA].r.roles.cfg
	in := nextview.Input{Old: w.authority, NamelessEnd: cfg.NamelessEnd, Limits: cfg.Limits, Verifier: allowChecks{}}
	empty, _, err := cfg.Committed.(AuthorityCommitted).BaselineFor(w.t.Context(), w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	in.Empty = &empty
	// What S4 proved comes with the survey, and nobody here is asked for it again.
	if in.Survey, err = survey.InputOf(both.Attempt(w.authority, promise), both.Reports); err == nil {
		in.Grants, err = nextview.FromDisks(disks)
	}
	if err != nil {
		w.t.Fatal(err)
	}
	v, err := nextview.Build(w.t.Context(), in)
	if err != nil {
		w.t.Fatal(err)
	}
	return v, in
}

// reported are B and C of a world whose power was cut, each started again.
func (w *lastWorld) reported() (b, c *reported) {
	w.t.Helper()
	_ = w.p.closeStore()
	var out [2]*reported
	for i, role := range []int{roleB, roleC} {
		w.journals[role].Crash()
		out[i] = newReported(w.t, w.authority, w.journals[role], w.nodes[role].launch)
	}
	return out[0], out[1]
}

// Two clients write while A dies at any point, and then all nodes lose their power. A's disk is never read. B and C
// exchange their reports and frames, and each builds the same view alone: with every write that a client was told of. A grant that was open then has no
// effect: the whole disk of its origin shows that it was never chosen.
func TestTheSuccessorWithoutTheDiskOfA(t *testing.T) {
	doubts, open, slots := 0, 0, uint64(0)
	for seed := uint64(0); seed < 12 || seed < 60 && open == 0; seed++ { // a grant that is open is rare, and the clients run as they like
		w := newLastWorld(t, 700+seed)
		w.diesAt(int64(seed%12*23 + seed/12*7)) // 0 is never
		w.works(6)
		b, c := w.reported()
		p := pairOfNodes(t, b, c)
		if _, err := p.exchange(b, c); err != nil {
			t.Fatal(err)
		}
		p.givesUpA(w.authority)
		agreed, err := p.agrees(b, c)
		if err != nil {
			t.Fatal(err)
		}
		b.crash()
		c.crash()
		atB, in := w.view(p.nodes[b.starts[0].Node], p.promise, agreed)
		atC, _ := w.view(c.launchAgain(), p.promise, agreed)
		for _, slot := range selection.Select(in.Survey).Cut {
			if slot.Basis == selection.BasisClosedAbsence {
				open++
			}
		}
		if atB.Digest() != atC.Digest() {
			t.Fatalf("seed %d: the views of B and C differ", seed)
		}
		through, _ := atB.Through()
		slots += through
		w.tells(contents(atB.Inherited().Files))
		w.remembers(atB, in)
		w.succeeds(atB, in)
		for _, u := range w.users {
			if u.doubt != nil {
				doubts++
			}
		}
		if t.Failed() {
			t.Fatalf("seed %d", seed)
		}
	}
	t.Logf("%d calls in doubt, %d slots, %d open grants without effect", doubts, slots, open)
	if doubts == 0 || slots < 30 || open == 0 {
		t.Fatal("too few")
	}
}

// launchAgain is a later launch, which has nothing but the disk. It is the reporter no more, and gives the same.
func (r *reported) launchAgain() *nodeReport {
	return r.launch(func(s *vfs.Simulator) segment.Backend { return s })
}

// Before S2 no node has the survey of both, whichever part is missing.
func TestNoPairBeforeS2(t *testing.T) {
	nodes, _ := servedClosure(t, 45)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	atB := p.nodes[b.starts[0].Node]
	if _, _, err := made(t.Context(), atB); !errors.Is(err, ErrReportEarly) {
		t.Fatalf("before S1: %v", err)
	}
	way := p.courier()
	if _, err := way.Report(t.Context(), b.auth, p.promise, p.self(b)); err != nil {
		t.Fatal(err)
	}
	ofC, err := way.Report(t.Context(), c.auth, p.promise, p.self(c))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := made(t.Context(), atB); !errors.Is(err, ErrReportEarly) {
		t.Fatalf("before S2: %v", err)
	}
	if _, err := way.Keep(t.Context(), ofC, p.self(b)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := made(t.Context(), atB); !errors.Is(err, survey.ErrPair) {
		t.Fatalf("with the report and without the frames: %v", err)
	}
	if err := way.Bring(t.Context(), ofC, p.self(c), p.self(b)); err != nil {
		t.Fatal(err)
	}
	disks, _, err := made(t.Context(), atB)
	if err != nil || len(disks) != 2 {
		t.Fatal(len(disks), err)
	}
	if _, err := atB.pair(t.Context(), record.Hash{1}); !errors.Is(err, ErrReportEarly) {
		t.Fatalf("before S5: %v", err)
	}
}

// The power of one node goes at every second sync of the whole exchange in turn. Its next launch goes on, and both nodes have the
// same survey. (That launch would be of the next attempt; what the disk has is the same.)
func TestThePairAfterACut(t *testing.T) {
	for victim := range 2 {
		for at := 1 + victim; ; at += 2 {
			nodes, _ := servedClosure(t, 46)
			pair := []*reported{nodes[roleB], nodes[roleC]}
			p := pairOfNodes(t, pair...)
			p.copiesOf(nodes[roleA], pair[0], 5)
			gone := &power{at: at}
			p.nodes[pair[victim].starts[0].Node] = pair[victim].launch(func(d *vfs.Simulator) segment.Backend {
				if d == pair[victim].control {
					return d
				}
				gone.Simulator = d
				return gone
			})
			_, first := p.exchange(pair[0], pair[1])
			if first == nil {
				_, first = p.agrees(pair[0], pair[1])
			}
			if first == nil {
				if at < 6 {
					t.Fatalf("only %d syncs", at-1)
				}
				break
			}
			pair[victim].crash()
			next := pairOfNodes(t, pair...)
			if _, err := next.exchange(pair[0], pair[1]); err != nil {
				t.Fatalf("node %d, sync %d (%v), and then: %v", victim, at, first, err)
			}
			agreed, err := next.agrees(pair[0], pair[1])
			if err != nil {
				t.Fatalf("node %d, sync %d (%v), and then S5: %v", victim, at, first, err)
			}
			var disks [2][]survey.Disk
			for i, n := range pair {
				n.crash()
				both, err := n.launch(nil).pair(t.Context(), agreed)
				if err != nil {
					t.Fatalf("node %d, sync %d: %v", victim, at, err)
				}
				disks[i] = both.Disks
			}
			if !reflect.DeepEqual(disks[0], disks[1]) {
				t.Fatalf("node %d, sync %d: the nodes have two surveys", victim, at)
			}
		}
	}
}
