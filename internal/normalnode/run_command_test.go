package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// Each number that the command takes can be given up with one call, and a farther one is refused before it takes one of the 256 places.
func TestTransactionNumbersStayInReach(t *testing.T) {
	r := ready9i(t, 905)
	far := func(q admin.TransactionRequest) {
		t.Helper()
		if got := r.command9i(long9i, q); got.State != admin.TransactionRefused || got.Reason != "number_too_far" || got.Claimed {
			t.Fatalf("%+v: %+v", q, got)
		}
	}
	far(rename9i(transactAhead+1, "/one", "/two"))
	far(do9i(transactAhead+1, admin.TransactRetire))
	if got := r.command9i(long9i, do9i(transactAhead+1, admin.TransactStatus)); got.Reason != "never_asked" {
		t.Fatalf("status: %+v", got)
	}
	for n := uint64(transactAhead); n <= 2*transactAhead; n += transactAhead {
		from, to := "/one", "/two"
		if n > transactAhead {
			from, to = to, from
		}
		if got := r.command9i(long9i, rename9i(n, from, to)); got.State != admin.TransactionCommitted {
			t.Fatalf("%d: %+v", n, got)
		}
		if got := r.command9i(long9i, do9i(n, admin.TransactRetire)); got.State != admin.TransactionRetired || got.RetiredThrough != n {
			t.Fatalf("retire %d: %+v", n, got)
		}
	}
	// What was given up is not too far, whatever comes later.
	if got := r.command9i(long9i, rename9i(1, "/one", "/two")); got.State != admin.TransactionRetired || r.names() != "one" {
		t.Fatalf("%+v, %s", got, r.names())
	}
}
