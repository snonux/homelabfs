package origintxn

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// V1 of part 10, item 3, for a mix of A's own writes and another's behind an open
// transaction. After a successor's first run is taken back, both may stand under the
// later authority. Same-authority writes and a COMMIT without a result stay refused.
// Hand-built Recovered values, as the other order tests: no harness makes these frames.

func v1Open(commit bool) *RecoveredTransaction {
	txn := txnAt(7, place{1, 4}, place{}, 0)
	txn.Commit = commit
	if commit {
		txn.Plan.Source = record.ObjectID{Allocation: record.UUID{1}}
	}
	return txn
}

func v1Close(own, others []OwnWrite, commit bool) error {
	r := &Recovered{sessions: []recoveredSession{{}}, transactions: []*RecoveredTransaction{v1Open(commit)}, own: own, others: others}
	return r.close()
}

func v1Want(t *testing.T, name string, err error, want string) {
	t.Helper()
	if want == "" && err != nil || want != "" && (!errors.Is(err, ErrUnsupported) || err.Error() != want) {
		t.Fatalf("%s: %v", name, err)
	}
}

// The permitted mix: A's own write and C's, both under a later authority, behind a
// transaction without a COMMIT decision. The next recovery must keep both.
func TestAnOwnWriteMixedWithCsBehindAnOpenTransactionStands(t *testing.T) {
	err := v1Close([]OwnWrite{ownAt(2, 1, true)}, []OwnWrite{ownAt(2, 2, true)}, false)
	v1Want(t, "A's own write mixed with C's under a later authority", err, "")
}

// Negatives that V1 keeps: same authority, and a COMMIT decision without a result.
func TestAnOwnWriteMixedWithCsBehindAnOpenTransactionKeepsTheNegatives(t *testing.T) {
	ownSame := fmt.Sprintf("%v: an own write of A behind the open transaction of request 7", ErrUnsupported)
	otherSame := fmt.Sprintf("%v: an ordinary write of another origin behind the open transaction of request 7", ErrUnsupported)
	ownDecided := fmt.Sprintf("%v: an own write of A behind the transaction of request 7, which has a COMMIT decision and no result", ErrUnsupported)
	otherDecided := fmt.Sprintf("%v: an ordinary write of another origin behind the transaction of request 7, which has a COMMIT decision and no result", ErrUnsupported)
	for _, c := range []struct {
		name          string
		own, others   []OwnWrite
		commit        bool
		want          string
	}{
		{"own under the claim's authority, mixed", []OwnWrite{ownAt(1, 5, true)}, []OwnWrite{ownAt(1, 6, true)}, false, ownSame},
		{"C under the claim's authority, mixed", []OwnWrite{ownAt(2, 1, true)}, []OwnWrite{ownAt(1, 5, true)}, false, otherSame},
		{"own behind a COMMIT without a result, mixed", []OwnWrite{ownAt(2, 1, true)}, []OwnWrite{ownAt(2, 2, true)}, true, ownDecided},
		{"C behind a COMMIT without a result, mixed", []OwnWrite{ownAt(1, 3, true)}, []OwnWrite{ownAt(2, 1, true)}, true, otherDecided},
		{"own DECLINE under the claim's authority", []OwnWrite{ownAt(1, 5, false)}, nil, false, ownSame},
	} {
		v1Want(t, c.name, v1Close(c.own, c.others, c.commit), c.want)
	}
}
