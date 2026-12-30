package normalnode

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// These are the tests of A's end of an own write, part 2
// (docs/spec/Transactions/08-one-order-own-writes.md, item 6). Nothing is carried by hand:
// A's origin is ownAsk as a client path asks it, and all of the write goes through the
// product, the messages of A to itself through the carrier's hand-over.

// ownAsk is one write that A's origin was asked for.
type ownAsk struct {
	operation record.UUID
	origin    *origin.Origin
	err       error // of Submit
}

// asks asks A's own origin for the create of name, and waits until all is quiet.
func (r *runWorld) asks(name string) ownAsk {
	r.t.Helper()
	r.a.handsOver.Store(true)
	q, p := r.net.b.claim(roleA, name)
	q.Document.Internal.Intent = createIntent(p)
	r.net.mu.Lock()
	r.net.plans[q.Operation] = p
	r.net.mu.Unlock()
	o, err := r.nodes[roleA].r.Origin()
	if err != nil {
		r.t.Fatal(err)
	}
	_, err = o.Submit(r.t.Context(), q)
	r.net.settle()
	return ownAsk{operation: q.Operation, origin: o, err: err}
}

func (w ownAsk) status() origin.Status {
	s, _ := w.origin.Status(w.operation)
	return s
}

// published reports that the write went the whole way: A's origin was told PUBLISHED and
// has its result, A's view shows the entry, and B holds the slot with its three acceptances.
func (r *runWorld) published(w ownAsk, name string) error {
	r.t.Helper()
	s := w.status()
	if w.err != nil || s.State != origin.Replied || s.Result == nil || s.Grant == nil {
		return fmt.Errorf("A's origin is %+v after %v; carriers %v, %v", s, w.err, r.net.carriers[roleA].LastError(), r.net.carriers[roleB].LastError())
	}
	if !r.shows(name) {
		return fmt.Errorf("A's view does not show %q", name)
	}
	h, held := r.partner().Writes().Holding(*s.Grant)
	if !held || len(h.Accepted) != 3 {
		return fmt.Errorf("B holds the slot %v with %d acceptances", held, len(h.Accepted))
	}
	return nil
}

// An own write of A goes the whole way: request, grant, B's three acceptances, A's
// certificate and PUBLISHED. T1 of the review of part 1 with it: B gives RESULT_ACCEPT, for
// which it needs A's certificate, which goes directly before the result.
func TestAnOwnWriteOfAIsPublished(t *testing.T) {
	r := newRunWorld(t, 151)
	r.ready()
	sent := r.data()
	w := r.asks("own")
	if err := r.published(w, "own"); err != nil {
		t.Fatal(err)
	}
	toB, fromB := sent()
	var kinds []uint16
	for _, f := range toB {
		ref, err := record.NormalReference(f)
		if err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, ref.Kind)
	}
	n := len(kinds)
	if n < 4 || kinds[n-2] != record.NormalSelectionKind || kinds[n-1] != record.NormalResultKind {
		t.Fatalf("to B went the kinds %v: the certificate is not directly before the result", kinds)
	}
	if len(fromB) != 3 {
		t.Fatalf("B answered %d times", len(fromB))
	}
	r.carriersWell()
}

// An own write of A, a write of C and a joined run, in each order of the three: one order,
// each there once.
func TestAnOwnWriteOfAAWriteOfCAndARunInOneOrder(t *testing.T) {
	steps := map[string]func(r *runWorld) error{
		"own": func(r *runWorld) error { return r.published(r.asks("own"), "own") },
		"C":   func(r *runWorld) error { r.create("three"); return nil },
		"run": func(r *runWorld) error {
			if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed {
				return fmt.Errorf("the run: %+v", out)
			}
			return nil
		},
	}
	for _, order := range [][]string{{"own", "C", "run"}, {"C", "own", "run"}, {"run", "own", "C"}, {"run", "C", "own"}, {"C", "run", "own"}, {"own", "run", "C"}} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			r := newRunWorld(t, 152)
			r.ready()
			for _, step := range order {
				if err := steps[step](r); err != nil {
					t.Fatalf("%s: %v", step, err)
				}
			}
			if got := r.names(); got != "two three" || !r.shows("own") {
				t.Fatalf("the view has %q, own %v", got, r.shows("own"))
			}
			r.carriersWell()
		})
	}
}

// Without a READY session with B, A's origin is away, and an own write is refused before
// anything is written. On the next session one goes through.
func TestAnOwnWriteNeedsTheSessionWithB(t *testing.T) {
	r := newRunWorld(t, 153)
	r.ready()
	a := r.nodes[roleA].r
	header, err := a.ownHeader()
	if err != nil {
		t.Fatal(err)
	}
	id := r.net.b.sessions[[2]int{roleA, roleB}]
	a.CloseSession(id)
	r.nodes[roleB].r.CloseSession(id)
	r.net.settle()
	w := r.asks("own")
	if w.err == nil || r.shows("own") {
		t.Fatalf("without a session with B: %v, shown %v", w.err, r.shows("own"))
	}
	// A message that was handed over before the session ended is not taken behind its end.
	q, p := r.net.b.claim(roleA, "late")
	q.Document.Internal.Intent = createIntent(p)
	if err := a.ownRequest(t.Context(), record.NormalControl{Header: header, Payload: q}, p); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a request of A's own behind the end of the session with B: %v", err)
	}
	r.net.open(roleA, roleB)
	r.net.settle()
	if err := r.published(r.asks("next"), "next"); err != nil {
		t.Fatal(err)
	}
}

// The session with B ends behind each number of frames between A and B. On the next session
// the origin goes on: a request without a grant was cancelled, and what had a grant is
// published, once. Then another own write goes through.
func TestTheSessionWithBEndsInTheMiddleOfAnOwnWrite(t *testing.T) {
	for cut := 0; ; cut++ {
		r := newRunWorldWith(t, 154, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
		r.readyChecked()
		passed, lost := 0, 0
		r.net.lose.set(func(f transport.Frame) bool {
			if !r.lookBetweenAB(f) {
				return false
			}
			if passed < cut {
				passed++
				return false
			}
			lost++
			return true
		})
		w := r.asks("own")
		wasLost := lost
		r.net.lose.set(nil)
		id := r.net.b.sessions[[2]int{roleA, roleB}]
		r.nodes[roleA].r.CloseSession(id)
		r.nodes[roleB].r.CloseSession(id)
		r.net.settle()
		r.net.open(roleA, roleB)
		r.net.settle()
		s := w.status()
		switch {
		case w.err != nil:
			t.Fatalf("cut %d: %v", cut, w.err)
		case s.State == origin.Replied && r.shows("own"):
		case s.Grant == nil && !r.shows("own"): // cancelled before a grant
		default:
			t.Fatalf("cut %d (%d lost): the origin is %+v, shown %v; carriers %v, %v", cut, wasLost, s, r.shows("own"), r.net.carriers[roleA].LastError(), r.net.carriers[roleB].LastError())
		}
		if err := r.published(r.asks("next"), "next"); err != nil {
			t.Fatalf("cut %d: the next write: %v", cut, err)
		}
		if wasLost == 0 {
			t.Logf("%d cuts", cut)
			return
		}
	}
}

// resumingPlanner makes an origin that goes on over a new session.
func resumingPlanner(p *fsservice.LogicalPlanner) sequencer.Planner { return p }

// readyChecked is ready for a world whose origins resume: A has looked for earlier data, and
// so have its peers.
func (r *runWorld) readyChecked() {
	r.t.Helper()
	a := r.nodes[roleA].r
	a.selfChecked(a.hash)
	for _, role := range []int{roleB, roleC} {
		if err := a.peerChecked(r.net.open(roleA, role), earlierRuleClients|earlierRulePhaseSlots); err != nil {
			r.t.Fatal(err)
		}
	}
}

// The limit of what waits at B (T1): a ninth frame of A's own that waits on one session is
// refused, which ends the session, and the next session begins empty.
func TestBKeepsAtMostEightFramesThatWait(t *testing.T) {
	r := newRunWorldWith(t, 155, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
	r.readyChecked()
	held := r.holdBack(true, true)
	w, ok := r.own("own")
	if !ok || w.err != nil {
		t.Fatal(ok, w.err)
	}
	_, choice, _ := held.get(t)
	b, header := r.nodes[roleB].r, r.net.b.header(roleA, roleB)
	rec, err := record.DecodeNormal(choice)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		rec.Sequence += 100
		forged, err := record.EncodeNormal(rec)
		if err != nil {
			t.Fatal(err)
		}
		err = b.Data(t.Context(), header, forged)
		if i < ownWaiting && err != nil {
			t.Fatalf("frame %d that waits: %v", i, err)
		}
		if i == ownWaiting {
			if !errors.Is(err, memory.ErrCapacity) {
				t.Fatalf("the ninth frame that waits: %v", err)
			}
			break
		}
	}
	b.CloseSession(header.Session)
	r.nodes[roleA].r.CloseSession(header.Session)
	r.net.settle()
	r.net.lose.set(nil)
	r.net.open(roleA, roleB)
	r.net.settle()
	if h, held := r.heldAtB(w); !held || len(h.Accepted) != 3 || w.state() != origin.Replied {
		t.Fatalf("on the next session B holds it %v with %d acceptances, and the origin is %v", held, len(h.Accepted), w.state())
	}
	r.carriersWell()
}
