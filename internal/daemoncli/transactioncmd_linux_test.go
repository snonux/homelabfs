package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// A is lost behind a rename by command. At B, which is A now, the same command says what the lost one said and does nothing again, and the
// numbers go on.
func TestTheTransactionCommandBehindATakeover(t *testing.T) {
	l := newTxnLab(t)
	x := l.x
	x.file(1, "a", "of B")
	first := x.did(0, admin.TransactionCommitted, "", 1, "rename", "/a", "/b")
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	l.takenOver(attempt)
	x.file(2, "a", "of C")
	if again := x.did(1, admin.TransactionCommitted, "", 1, "rename", "/a", "/b"); again != first {
		t.Fatalf("%+v, and it was %+v", again, first)
	}
	x.did(1, admin.TransactionRefused, "exists", 2, "rename", "/a", "/b")
	x.did(1, admin.TransactionCommitted, "", 3, "rename", "--replace", "/a", "/b")
	x.shows(2, "b", "of C")
}
