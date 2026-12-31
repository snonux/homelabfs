package normalnode

import (
	"context"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// A cancel that ended the waiting of a rename is over. A retire of the same number behind it waits for room as any other does, and is not
// "cancelled", for nobody cancelled it.
func TestReview9kARetireBehindACancel(t *testing.T) {
	r, full := full9j(t, 941)
	n := &Node{repl: r.nodes[roleA].r}
	full.Store(true)
	rename := r.begins9j(n, rename9i(1, "/one", "/two"))
	for n.transactTrying.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	if got := r.ends9i(r.begins9j(n, do9i(1, admin.TransactCancel))); got.Reason != "never_asked" {
		t.Fatalf("cancel: %+v", got)
	}
	if got := r.ends9i(rename); got.Reason != "cancelled" || got.Claimed {
		t.Fatalf("the rename: %+v", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), short9i)
	defer cancel()
	retire := make(chan said9i, 1)
	go func() {
		got, err := n.AdminTransaction(ctx, admin.Peer{UID: roleOwner.UID, GID: roleOwner.GID}, do9i(1, admin.TransactRetire))
		retire <- said9i{got, err}
	}()
	if got := r.ends9i(retire); got.State != admin.TransactionRefused || got.Reason != "unavailable" || ctx.Err() == nil && time.Until(deadline9k(ctx)) > transactMargin {
		t.Errorf("retire without room: %+v, with %v left", got, time.Until(deadline9k(ctx)))
	}
	full.Store(false)
	if got := r.ends9i(r.begins9j(n, do9i(1, admin.TransactRetire))); got.State != admin.TransactionRetired {
		t.Errorf("retire: %+v", got)
	}
}

func deadline9k(ctx context.Context) time.Time {
	end, _ := ctx.Deadline()
	return end
}
