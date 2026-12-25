package normalnode

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

func attackAnswers(seed uint64) []any {
	id := transactionAsks(seed)[1].(record.TransactionCancel).ID
	return []any{
		record.TransactionAnswer{Ask: sim.UUID(seed, "ask/execute"), ID: id, State: uint8(fsapi.Rejected), Code: uint8(fsapi.ResourceLimit)},
		record.TransactionSessionAnswer{Ask: sim.UUID(seed, "ask/session"), Session: id.Session, State: uint8(fsapi.SessionClosed)},
		record.TransactionRefusal{Ask: sim.UUID(seed, "ask/execute"), Kind: 40, Reason: record.TransactionNoService},
	}
}

// Any transaction kind on a session of today (features 3), forged past the
// sender's own checks, from every node to every other: no answer, nothing told to
// the waiting side, and that session ends.
func TestAttackForgedKindsOnASessionOfToday(t *testing.T) {
	for _, pair := range [][2]int{{roleC, roleA}, {roleA, roleC}, {roleB, roleA}, {roleA, roleB}} {
		for i, payload := range append(transactionAsks(61), attackAnswers(61)...) {
			w, n := newCarrierWorld(t, 61, true)
			w.install()
			from, to := pair[0], pair[1]
			s := n.open(from, to)
			if err := n.carriers[to].Deliver(transport.Live, n.forge(s, from, to, payload)); err != nil {
				t.Fatal(err)
			}
			n.settle()
			if len(n.observed()) != 0 || w.nodes[to].r.SessionReady(s) || n.carriers[to].LastError() == nil {
				t.Fatalf("%d to %d, body %d (%T): observed %v, error %v", from, to, i, payload, n.observed(), n.carriers[to].LastError())
			}
		}
	}
}

// With the feature the roles still hold: asks only to A, answers only from A.
func TestAttackRolesWithTheFeature(t *testing.T) {
	asks, answers := transactionAsks(62), attackAnswers(62)
	for _, c := range []struct {
		from, to int
		payloads []any
	}{{roleA, roleC, asks}, {roleC, roleA, answers}, {roleB, roleA, answers}, {roleA, roleB, asks}} {
		for _, payload := range c.payloads {
			w, n := newCarrierWorld(t, 62, true)
			w.install()
			admitTransactions(w, roleA, roleB, roleC)
			s := n.open(c.from, c.to)
			if err := n.send(c.from, c.to, payload); !errors.Is(err, origin.ErrNotSent) {
				t.Fatalf("%d sent %T: %v", c.from, payload, err)
			}
			if err := n.carriers[c.to].Deliver(transport.Live, n.forge(s, c.from, c.to, payload)); err != nil {
				t.Fatal(err)
			}
			n.settle()
			if len(n.observed()) != 0 || w.nodes[c.to].r.SessionReady(s) {
				t.Fatalf("%d to %d: %T passed", c.from, c.to, payload)
			}
		}
	}
}

// An ask that overtakes C's READY waits. With the feature it is refused by name
// after READY and never before; without it the session ends.
func TestAttackAskOvertakesReady(t *testing.T) {
	for _, on := range []bool{true, false} {
		w, n := newCarrierWorld(t, 63, true)
		w.install()
		if on {
			admitTransactions(w, roleA, roleB, roleC)
		}
		n.open(roleA, roleB)
		n.holdReady = true
		ac := n.open(roleA, roleC)
		if w.nodes[roleA].r.SessionReady(ac) || len(n.readies) != 1 {
			t.Fatal("C's READY did not stay behind")
		}
		if err := n.carriers[roleA].Deliver(transport.Live, n.forge(ac, roleC, roleA, transactionAsks(63)[0])); err != nil {
			t.Fatal(err)
		}
		n.settle()
		if len(n.observed()) != 0 {
			t.Fatal("answered before READY")
		}
		if err := n.readies[0](); err != nil {
			t.Fatal(err)
		}
		n.settle()
		if got := len(n.observed()); on && got != 1 || !on && got != 0 || w.nodes[roleA].r.SessionReady(ac) != on {
			t.Fatalf("feature %v: %d answers, READY %v", on, got, w.nodes[roleA].r.SessionReady(ac))
		}
	}
}

// After a reconnect the old session is dead for asks and answers of either side,
// as an envelope of its own and as a header inside the new session.
func TestAttackOldSessionAfterReconnect(t *testing.T) {
	w, n := newCarrierWorld(t, 64, true)
	w.install()
	admitTransactions(w, roleA, roleB, roleC)
	n.open(roleA, roleB)
	old := n.open(roleA, roleC)
	ask, answer := transactionAsks(64)[0], attackAnswers(64)[0]
	oldAsk, oldAnswer := n.forge(old, roleC, roleA, ask), n.forge(old, roleA, roleC, answer)
	oldHeader := n.b.header(roleC, roleA)
	now := n.open(roleA, roleC)
	if n.carriers[roleA].Deliver(transport.Live, oldAsk) == nil || n.carriers[roleC].Deliver(transport.Live, oldAnswer) == nil {
		t.Fatal("an envelope of the old session was taken")
	}
	err := n.carriers[roleC].Control(t.Context(), w.nodes[roleA].launch, record.NormalControl{Header: oldHeader, Payload: ask})
	if !errors.Is(err, origin.ErrNotSent) {
		t.Fatalf("an ask built for the old session left: %v", err)
	}
	n.settle()
	if len(n.observed()) != 0 || !w.nodes[roleA].r.SessionReady(now) || !w.nodes[roleC].r.SessionReady(now) {
		t.Fatal("the old session reached the new one")
	}
}

// A cannot send its refusal: the session ends and C hears nothing at all. So the
// waiting side must read the end of a session as "unknown". C's next session
// works again.
func TestAttackRefusalThatCannotLeave(t *testing.T) {
	w, n := newCarrierWorld(t, 65, true)
	w.install()
	admitTransactions(w, roleA, roleB, roleC)
	n.open(roleA, roleB)
	ac := n.open(roleA, roleC)
	n.refuse.set(func(f transport.Frame) error {
		if c, err := record.DecodeControl(f.Body); err == nil {
			if _, is := c.Payload.(record.TransactionRefusal); is {
				return fsapi.Busy
			}
		}
		return nil
	})
	if err := n.send(roleC, roleA, transactionAsks(65)[0]); err != nil {
		t.Fatal(err)
	}
	n.settle()
	if len(n.observed()) != 0 || w.nodes[roleA].r.SessionReady(ac) {
		t.Fatalf("observed %v, READY %v", n.observed(), w.nodes[roleA].r.SessionReady(ac))
	}
	n.refuse.set(nil)
	n.open(roleA, roleC)
	if err := n.send(roleC, roleA, transactionAsks(65)[0]); err != nil {
		t.Fatal(err)
	}
	n.settle()
	if len(n.observed()) != 1 {
		t.Fatal("no refusal on the next session")
	}
}

// Documents a duty of the future waiting side: an answer that nobody asked for
// reaches Observe, so only CheckTransactionAnswer against a remembered ask stands
// between A's stray answer and a caller.
func TestAttackUnaskedAnswerReachesObserve(t *testing.T) {
	w, n := newCarrierWorld(t, 66, true)
	w.install()
	admitTransactions(w, roleA, roleB, roleC)
	n.open(roleA, roleB)
	n.open(roleA, roleC)
	for i, payload := range attackAnswers(66) {
		if err := n.send(roleA, roleC, payload); err != nil {
			t.Fatal(err)
		}
		n.settle()
		if len(n.observed()) != i+1 {
			t.Fatalf("%T did not reach Observe: change this test", payload)
		}
	}
}

// Every way to switch some of the three nodes and not the others: a pair gets a
// session exactly if both sides offer the same, in either dial direction, and
// the pairs that agree reach READY.
func TestAttackHalfSwitchedCluster(t *testing.T) {
	for set := range 8 {
		w, mem := newCarrierWorld(t, 67, true)
		on := func(m int) bool { return set>>m&1 == 1 }
		for m := range roles {
			if on(m) {
				admitTransactions(w, m)
			}
		}
		s := newSocketNetOver(t, w, mem, true, func(int, *transport.Config) {})
		for _, p := range [][2]int{{roleA, roleB}, {roleC, roleA}, {roleB, roleC}} {
			if on(p[0]) == on(p[1]) {
				s.open(p[0], p[1])
				continue
			}
			for _, d := range [][2]int{p, {p[1], p[0]}} {
				if _, _, err := s.dial(d[0], d[1]); err == nil {
					t.Fatalf("switched %03b: %d got a session with %d", set, d[0], d[1])
				}
			}
		}
	}
}

// A node that switches while it runs keeps its sessions as they are, without the
// kinds, and gets no new one with a node that did not switch: the pair ends at
// the next reconnect, not at the switch.
func TestAttackSwitchWhileRunning(t *testing.T) {
	w, mem := newCarrierWorld(t, 68, true)
	s := newSocketNetOver(t, w, mem, true, func(int, *transport.Config) {})
	id, _ := s.open(roleC, roleA)
	admitTransactions(w, roleA, roleC)
	if err := mem.carriers[roleC].Control(t.Context(), w.nodes[roleA].launch, record.NormalControl{Header: attackHeader(t, w, id), Payload: transactionAsks(68)[0]}); !errors.Is(err, origin.ErrNotSent) {
		t.Fatalf("an ask on a session of before the switch: %v", err)
	}
	if !w.nodes[roleA].r.SessionReady(id) || !w.nodes[roleC].r.SessionReady(id) {
		t.Fatal("the switch ended a session")
	}
	if _, _, err := s.dial(roleB, roleA); err == nil {
		t.Fatal("B, not switched, got a session with A")
	}
}

func attackHeader(t *testing.T, w *simWorld, id fsapi.UUID) record.ControlHeader {
	t.Helper()
	h, err := w.nodes[roleC].r.sessionHeader(id)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// The largest request against a session whose message limit is smaller: it must
// not leave, say so, and keep the session.
func TestAttackAskOverTheMessageLimit(t *testing.T) {
	w, mem := newCarrierWorld(t, 69, true)
	admitTransactions(w, roleA, roleB, roleC)
	s := newSocketNetOver(t, w, mem, true, func(_ int, c *transport.Config) { c.Limits.Message = 16 << 10 })
	id, _ := s.open(roleC, roleA)
	ask := transactionAsks(69)[0].(record.TransactionExecute)
	long := make([]string, 64)
	for i := range long {
		long[i] = strings.Repeat("n", 255)
	}
	ask.Original.Source.Components, ask.Original.Destination.Components = long, long
	err := mem.carriers[roleC].Control(t.Context(), w.nodes[roleA].launch, record.NormalControl{Header: attackHeader(t, w, id), Payload: ask})
	t.Logf("the send says: %v (not sent: %v); READY at C %v, at A %v", err, errors.Is(err, origin.ErrNotSent), w.nodes[roleC].r.SessionReady(id), w.nodes[roleA].r.SessionReady(id))
	if err == nil {
		t.Fatal("sent over the limit")
	}
	if !w.nodes[roleC].r.SessionReady(id) || !w.nodes[roleA].r.SessionReady(id) {
		t.Fatal("the session ended")
	}
	if err := mem.carriers[roleC].Control(t.Context(), w.nodes[roleA].launch, record.NormalControl{Header: attackHeader(t, w, id), Payload: transactionAsks(69)[0]}); err != nil {
		t.Fatal(err)
	}
	s.await("A's refusal", func() bool { return len(mem.observed()) == 1 })
}
