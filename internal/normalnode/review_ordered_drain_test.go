package normalnode

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Exclusion-only starts use ordered launches without installation rights.
func TestReviewOrderedDrainStartup(t *testing.T) {
	for _, ordered := range []bool{false, true} {
		cfg, _ := setup(t)
		cfg.OrderLaunches = ordered
		cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600), Readiness: &ReadinessOptions{}}
		n, err := Start(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		if n.repl.ordered != ordered || n.Promises() != nil {
			t.Fatalf("ordered launch %v without promises, tracking %v", ordered, n.repl.ordered)
		}
	}
}

// Hold A inside its grant send, after the incoming REQUEST has passed
// both carrier and role admission. Lose the grant when released.
func reviewHoldGrant(t *testing.T, n *memNet, ac record.UUID) func() {
	t.Helper()
	in, out := make(chan struct{}), make(chan struct{})
	arrive := sync.OnceFunc(func() { close(in) })
	release := sync.OnceFunc(func() { close(out) })
	t.Cleanup(release)
	n.lose.set(func(f transport.Frame) bool {
		if f.Session != ac || f.Kind != transport.Data || f.Source != n.b.w.nodes[roleA].launch.Node {
			return false
		}
		ref, err := record.NormalReference(f.Body)
		if err != nil || ref.Kind != record.NormalGrantKind {
			return false
		}
		arrive()
		<-out
		return true
	})
	for _, name := range []string{"active", "queued"} {
		q, p := n.b.claim(roleC, name)
		q.Document.Internal.Intent = createIntent(p)
		n.mu.Lock()
		n.plans[q.Operation] = p
		n.mu.Unlock()
		if err := n.send(roleC, roleA, q); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-in:
	case <-time.After(gcWait):
		t.Fatalf("no grant send, A error %v", n.carriers[roleA].LastError())
	}
	return release
}

func TestReviewOrderedDrainInGrant(t *testing.T) {
	var calls atomic.Int32
	w, n := newCarrierWorldWith(t, 81825, true, func(i int, rc *RoleConfig) {
		c := rc.Carrier.(*SessionCarrier)
		c.repl.ordered = true
		if i == roleA {
			plan := c.planner
			c.planner = func(ctx context.Context, req record.NormalControl) (Planning, error) {
				calls.Add(1)
				return plan(ctx, req)
			}
		}
	})
	w.install()
	n.open(roleA, roleB)
	ac := n.open(roleA, roleC)
	a := n.carriers[roleA]
	s := RestartSessions{Node: &Node{repl: a.repl, carrier: a}}
	desc, err := s.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	next := w.nodes[roleC].identity()
	next.Incarnation = id(184)
	release := reviewHoldGrant(t, n, ac)
	defer release()
	a.repl.CloseSession(ac)
	if _, ok := a.repl.SessionWith(next.Node); ok || a.repl.auth.Ready(ac) {
		t.Fatal("old session still bound")
	}
	if err := s.Negotiate(next, id(185), desc); !errors.Is(err, ErrNotReady) || a.repl.excluding(next.Node) {
		t.Fatalf("confirmed exclusion inside the old dispatch, %v", err)
	}
	release()
	n.settle()
	if calls.Load() != 1 || a.dispatching.Load() != nil {
		t.Fatal("queued request from the dropped session reached planning or stayed in dispatch")
	}
	if err := s.Negotiate(next, id(186), desc); err != nil || !a.repl.excluding(next.Node) {
		t.Fatalf("exclusion still refused after drain, %v", err)
	}
}

func TestReviewOrderedDrainOrdinaryCarrier(t *testing.T) {
	_, n, ac := carried(t, 81826, true)
	release := reviewHoldGrant(t, n, ac)
	defer release()
	if n.carriers[roleA].dispatching.Load() != nil {
		t.Fatal("tracked dispatch on an ordinary carrier")
	}
	release()
	n.settle()
}
