package normalnode

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// These are the tests of A1 and H1 of the review of 4d-4g part 2
// (docs/spec/Transactions/08-one-order-own-writes.md, item 6).

// installAgain installs the same authority on A a second time and opens A's sessions again.
func (r *runWorld) installAgain(t *testing.T) {
	t.Helper()
	a := r.nodes[roleA].r
	if err := a.Install(r.authority); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	a.selfChecked(a.hash)
	for _, role := range []int{roleB, roleC} {
		if err := a.peerChecked(r.net.open(roleA, role)); err != nil {
			t.Fatal(err)
		}
	}
	r.net.settle()
}

// A1: a second install of the same authority on A, behind each number of frames between A
// and B of an own write. The slot does not stay open: the write that began before has its
// reply and is shown, or it has no grant and is not shown; the next own write and a write
// of C go through; and A names no wait for a new start. Before, the install built a new
// origin, the slot stayed open for good, and A granted nothing more to anybody.
func TestASecondInstallOnAInTheMiddleOfAnOwnWriteEndsIt(t *testing.T) {
	t.Parallel()
	for cut := 0; ; cut++ {
		r := newRunWorldWith(t, 181, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
		r.readyChecked()
		_, lost := r.cutAfter(cut)
		w := r.asks("own")
		wasLost := lost()
		r.net.lose.set(nil)
		r.installAgain(t)
		a := r.nodes[roleA].r
		switch s := w.status(); {
		case s.State == origin.Replied && r.shows("own"):
		case s.Grant == nil && !r.shows("own"):
		default:
			t.Fatalf("cut %d: behind the install the write is %+v, shown %v, its origin says %v; carriers %v, %v", cut, s, r.shows("own"),
				w.origin.Blocked(), r.net.carriers[roleA].LastError(), r.net.carriers[roleB].LastError())
		}
		if err := a.RestartWait(); err != nil {
			t.Fatalf("cut %d: A names a wait: %v", cut, err)
		}
		if err := r.published(r.asks("next"), "next"); err != nil {
			t.Fatalf("cut %d: the next own write: %v", cut, err)
		}
		r.create("of C")
		if !r.shows("of C") {
			t.Fatalf("cut %d: a write of C is not shown", cut)
		}
		r.carriersWell()
		if wasLost == 0 {
			if cut < 6 {
				t.Fatalf("only %d cuts go through an own write", cut)
			}
			return
		}
	}
}

// staleOwn hands a control message of the session before to A's worker behind a new session
// of A's origin with B, and returns the session of now.
func (r *runWorld) staleOwn(t *testing.T, payload any) record.UUID {
	t.Helper()
	a := r.nodes[roleA].r
	old, err := a.ownHeader()
	if err != nil {
		t.Fatal(err)
	}
	r.reopen()
	now, err := a.ownHeader()
	if err != nil || now.Session == old.Session {
		t.Fatalf("A's origin is not bound to the next session: %v", err)
	}
	stale := record.NormalControl{Header: old, Payload: payload}
	if err := r.net.carriers[roleA].handOver(ownMessage{control: &stale}); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	return now.Session
}

func (r *runWorld) sessionReady(id record.UUID) bool {
	a := r.nodes[roleA].r
	a.mu.Lock()
	defer a.mu.Unlock()
	s, open := a.sessions[id]
	return open && s.ready
}

// H1: a handed-over control message of a session that ended is dropped. It ends no session:
// its own has ended, and the one of now did nothing. Before, it ended the session of now.
func TestAHandedOverControlOfAnEndedSessionEndsNoSession(t *testing.T) {
	for _, payload := range []any{record.Published{}, record.CancelReply{}, record.RequestReply{}} {
		t.Run(fmt.Sprintf("%T", payload), func(t *testing.T) {
			r := newRunWorldWith(t, 182, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
			r.readyChecked()
			if err := r.published(r.asks("own"), "own"); err != nil {
				t.Fatal(err)
			}
			now := r.staleOwn(t, payload)
			if !r.sessionReady(now) {
				t.Fatalf("a message of the ended session ended the new one: %v", r.net.carriers[roleA].LastError())
			}
			r.carriersWell()
			if err := r.published(r.asks("next"), "next"); err != nil {
				t.Fatal(err)
			}
		})
	}
}
