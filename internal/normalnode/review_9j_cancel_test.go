package normalnode

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Status and cancel beside a rename of the command that still runs (428682f8d).

// begins9j is begins9i on one node for all commands, as in the daemon.
func (r *runWorld) begins9j(n *Node, q admin.TransactionRequest) chan said9i {
	out := make(chan said9i, 1)
	ctx, cancel := context.WithTimeout(r.t.Context(), long9i)
	go func() {
		defer cancel()
		got, err := n.AdminTransaction(ctx, admin.Peer{UID: roleOwner.UID, GID: roleOwner.GID}, q)
		out <- said9i{got, err}
	}()
	return out
}

// full9j is a world whose A has no room for a run while full is set, so that Execute says "unavailable".
func full9j(t *testing.T, seed uint64) (*runWorld, *atomic.Bool) {
	t.Helper()
	full := &atomic.Bool{}
	r := newRunWorldWith(t, seed, func(_ int, c *RoleConfig) {
		c.room = newDiskRoom(func(context.Context) (vfs.Space, error) {
			if full.Load() {
				return vfs.Space{}, nil
			}
			return vfs.Space{Free: 1 << 40}, nil
		}, c.Limits)
	})
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	r.create("one")
	if got := r.command9i(long9i, do9i(1, admin.TransactStatus)); got.Reason != "never_asked" {
		t.Fatalf("%+v", got)
	}
	return r, full
}

// The rename heard "unavailable" and tries again. A cancel meanwhile must not say that nothing was done, for the rename goes on and does it.
func TestReview9jCancelBetweenTwoTries(t *testing.T) {
	for _, do := range []string{admin.TransactCancel, admin.TransactStatus} {
		t.Run(do, func(t *testing.T) {
			r, full := full9j(t, 911)
			n := &Node{repl: r.nodes[roleA].r}
			full.Store(true)
			rename := r.begins9j(n, rename9i(1, "/one", "/two"))
			for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(time.Millisecond) {
				r.net.settle()
			}
			select {
			case s := <-rename:
				t.Fatalf("the rename does not try again: %+v", s)
			default:
			}
			said := r.ends9i(r.begins9j(n, do9i(1, do)))
			full.Store(false)
			got := r.ends9i(rename)
			t.Logf("%s: %+v; the rename: %+v; %s", do, said, got, r.names())
			if said.State == admin.TransactionRefused && got.State == admin.TransactionCommitted {
				t.Errorf("%s says %q, %q while the rename runs, and then it is done", do, said.State, said.Reason)
			}
		})
	}
}

// A cancel beside an Execute under way: both hear the same end, and the names agree with it.
func TestReview9jCancelBesideAnExecute(t *testing.T) {
	ends := map[string]int{}
	for step := range 14 {
		r, _ := full9j(t, 920+uint64(step))
		n := &Node{repl: r.nodes[roleA].r}
		if step == 0 { // B hears nothing until the cancel is there
			r.silentB9i()
		}
		rename := r.begins9j(n, rename9i(1, "/one", "/two"))
		for range step {
			r.net.settle()
			time.Sleep(50 * time.Microsecond)
		}
		cancel := r.begins9j(n, do9i(1, admin.TransactCancel))
		time.Sleep(20 * time.Millisecond)
		r.net.lose.set(nil)
		a, b := r.ends9i(cancel), r.ends9i(rename)
		ends[a.State+" "+a.Reason]++
		names := map[string]string{admin.TransactionCommitted: "two", admin.TransactionAborted: "one"}[b.State]
		if a.Reason != "never_asked" && a.State != admin.TransactionPending && a != b || names == "" || r.names() != names {
			t.Errorf("step %d: cancel %+v, rename %+v, %s", step, a, b, r.names())
		}
		if got := r.command9i(long9i, rename9i(1, "/one", "/two")); got != b {
			t.Errorf("step %d: again %+v, it was %+v", step, got, b)
		}
		r.carriersWell()
	}
	t.Log(ends)
}
