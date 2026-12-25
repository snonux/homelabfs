package normalnode

import (
	"context"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Review of the cure of A1 and H1 (r15-one-order-4d4g2-a1h1, 0fbd3715), my own attacks.
// Report: REVIEW-r15-4d4g.md, part 2c.

// H1's cure drops a handed-over grant of a session that ended. This is what comes of it: A's
// Machine gave the grant, so the slot is open, and A's origin never got it. The test makes
// that state as the drop would: the request reaches the Machine under the session of now,
// the grant is not handed over, and the session ends. On the next session the origin must
// come to the grant by another way, or the slot stays open for good.
func TestLook4d4g2cAGrantThatWasDroppedWithItsSession(t *testing.T) {
	r := newRunWorldWith(t, 190, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
	r.readyChecked()
	a := r.nodes[roleA].r
	header, err := a.ownHeader()
	if err != nil {
		t.Fatal(err)
	}
	// The origin asks; the request is not handed over by the carrier, but given to the
	// Machine here with the session that the hand-over would name. The grant stays here.
	r.a.handsOver.Store(false)
	q, p := r.net.b.claim(roleA, "own")
	q.Document.Internal.Intent = createIntent(p)
	r.net.mu.Lock()
	r.net.plans[q.Operation] = p
	r.net.mu.Unlock()
	o, err := a.Origin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Submit(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	cl, before := r.closure(), len(r.a.grants)
	err = cl.sequence(t.Context(), func(ctx context.Context) error {
		if err := cl.machine.Submit(sequencer.Request{Wire: q, Launch: header.Sender, Session: header.Session, Command: p.Command, Cred: p.Cred, Allocation: p.Allocation}); err != nil {
			return err
		}
		_, err := cl.pump(ctx, q.Operation)
		return err
	})
	if err != nil || len(r.a.grants) != before+1 {
		t.Fatalf("the Machine gave %d grants: %v", len(r.a.grants)-before, err)
	}
	r.a.handsOver.Store(true)
	r.reopen()
	w := ownAsk{operation: q.Operation, origin: o}
	s := w.status()
	if err := cl.checkHolder(time.Now, time.Hour); err != nil {
		t.Fatal(err)
	}
	next := r.asks("next")
	r.create("of C")
	went := next.status().State == origin.Replied && r.shows("next") && r.shows("of C")
	t.Logf("the write whose grant was dropped is %+v, shown %v; the next own write is %v, a write of C is shown %v; A's wait: %v", s, r.shows("own"), next.status().State, r.shows("of C"), a.RestartWait())
	if !went {
		t.Fatalf("FINDING: behind a grant that was dropped with its session A stands still, and RestartWait says %v", a.RestartWait())
	}
	// The origin cancelled what it had no grant for; A declined the slot. So the write ends
	// once: with its reply, and with an effect exactly if it is shown.
	if s := w.status(); s.State != origin.Replied || s.NoEffect == r.shows("own") {
		t.Fatalf("the write is %+v and shown %v", s, r.shows("own"))
	}
}

// Installs of the same authority again and again in the middle of an own write: twice on A,
// then on B, then on A, with new sessions between. The write ends once, the next one and a
// write of C go through, B's roles and A's origin are the same as before.
func TestLook4d4g2cInstallsOnAAndBInTurn(t *testing.T) {
	t.Parallel()
	for cut := 0; ; cut++ {
		r := newRunWorldWith(t, 191, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
		r.readyChecked()
		_, lost := r.cutAfter(cut)
		w := r.asks("own")
		wasLost := lost()
		r.net.lose.set(nil)
		role := r.partner()
		a, b := r.nodes[roleA].r, r.nodes[roleB].r
		if err := a.Install(r.authority); err != nil { // twice on A with nothing between
			t.Fatal(err)
		}
		r.installAgain(t)
		if err := b.Install(r.authority); err != nil {
			t.Fatal(err)
		}
		r.net.settle()
		r.installAgain(t)
		now, err := a.Origin()
		if err != nil || now != w.origin || r.partner() != role {
			t.Fatalf("cut %d: A's origin is the same %v (%v), B's roles are the same %v", cut, now == w.origin, err, r.partner() == role)
		}
		switch s := w.status(); {
		case s.State == origin.Replied && r.shows("own"):
		case s.Grant == nil && !r.shows("own"):
		default:
			t.Fatalf("cut %d: behind the installs the write is %+v, shown %v, its origin says %v; carriers %v, %v", cut, s, r.shows("own"), w.origin.Blocked(), r.net.carriers[roleA].LastError(), r.net.carriers[roleB].LastError())
		}
		if err := r.published(r.asks("next"), "next"); err != nil {
			t.Fatalf("cut %d: the next own write: %v", cut, err)
		}
		r.create("of C")
		if !r.shows("of C") || a.RestartWait() != nil {
			t.Fatalf("cut %d: a write of C is shown %v; A's wait %v", cut, r.shows("of C"), a.RestartWait())
		}
		if wasLost == 0 {
			t.Logf("%d cuts", cut)
			return
		}
	}
}

// A path to an own slot that nobody here can end, which the text says is not known: a
// takeover stops A's right to choose (OriginChoice) in the middle of an own write. The origin
// is then gated for good. What RestartWait says of it, at each number of frames, is logged
// and held: it names the slot only while the Machine has it open, and never before the stop.
func TestLook4d4g2cAStopOfTheOriginInTheMiddleOfAnOwnWrite(t *testing.T) {
	named, quiet := 0, 0
	for cut := 0; ; cut++ {
		r := newRunWorldWith(t, 192, func(_ int, c *RoleConfig) { c.planner = resumingPlanner; withRunRights(c) })
		r.readyChecked()
		_, lost := r.cutAfter(cut)
		w := r.asks("own")
		wasLost := lost()
		r.net.lose.set(nil)
		a, cl := r.nodes[roleA].r, r.closure()
		look := func() error {
			if err := cl.checkHolder(time.Now, time.Hour); err != nil {
				t.Fatalf("cut %d: %v", cut, err)
			}
			return a.RestartWait()
		}
		if err := look(); err != nil {
			t.Fatalf("cut %d: before the stop A names a wait: %v", cut, err)
		}
		stopAll(t, a, fence.OriginChoice)
		r.reopen()
		s, err := w.status(), look()
		_, open := cl.machine.Holder()
		switch {
		case err != nil && !open:
			t.Fatalf("cut %d: A names a wait and no slot is open: %v", cut, err)
		case err != nil:
			named++
			if cut == 0 {
				t.Logf("cut 0: the write is %v, its origin says %q; A says: %v", s.State, fmt.Sprint(w.origin.Blocked()), err)
			}
		case open:
			t.Fatalf("cut %d: a slot of A's own is open behind a stopped origin (%v, %q), and A names no wait", cut, s.State, fmt.Sprint(w.origin.Blocked()))
		default:
			quiet++
		}
		if wasLost == 0 {
			t.Logf("%d cuts: behind %d A names the slot, behind %d no slot is open", cut+1, named, quiet)
			return
		}
	}
}
