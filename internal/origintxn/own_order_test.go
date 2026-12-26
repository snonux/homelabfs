package origintxn

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Z1 of the review of slice 3b of part 9 of the transactions: the order of the effects and
// the refusal of an own write behind an open transaction, in this package. No harness makes
// frames of an own slot behind the claim of an open transaction that the selection lets
// through, for a run holds the closure. So these tests build by hand what the recovery
// holds once it has read the evidence (the transactions and own writes with their places),
// and ask Effects and close, which decide on nothing else.

func ownAt(chain int, serial uint64, commit bool) OwnWrite {
	return OwnWrite{Serial: serial, Commit: commit, Operation: record.UUID{byte(chain), byte(serial)}, at: place{chain, serial}}
}

func txnAt(number uint64, claimed, result place, outcome uint8) *RecoveredTransaction {
	t := &RecoveredTransaction{claimed: claimed, at: result, Action: selection.TxnContinue}
	t.ID.Request.Number = number
	if outcome != 0 {
		t.Outcome = &record.TxnOutcome{Outcome: outcome}
	}
	return t
}

// Own slots before, between and behind the results of transactions, under two authorities:
// Effects gives the COMMITs of OwnWrites and the committed transactions in the one order of
// the closure, by authority and then by serial, a transaction where its result stands. A
// DECLINE and an aborted transaction are no effect.
func TestEffectsAreInTheOneOrderOfTheClosure(t *testing.T) {
	r := &Recovered{
		sessions: []recoveredSession{{}}, // of every claim here
		transactions: []*RecoveredTransaction{
			txnAt(1, place{0, 2}, place{0, 5}, record.TxnCommitted),
			txnAt(2, place{0, 7}, place{0, 9}, record.TxnAborted),
			txnAt(3, place{0, 11}, place{1, 3}, record.TxnCommitted), // decided under the first, finished under the second
		},
		own: []OwnWrite{ownAt(0, 1, true), ownAt(0, 6, true), ownAt(0, 10, false), ownAt(1, 2, true), ownAt(1, 4, true)},
	}
	if err := r.close(); err != nil {
		t.Fatalf("every transaction ended: %v", err)
	}
	if own := r.OwnWrites(); len(own) != 5 {
		t.Fatalf("OwnWrites has %d of 5", len(own))
	}
	var got []string
	for _, e := range r.Effects() {
		switch {
		case (e.Own == nil) == (e.Transaction == nil):
			t.Fatalf("an effect is both or neither: %+v", e)
		case e.Own != nil:
			got = append(got, fmt.Sprintf("own %d/%d", e.Own.at.chain, e.Own.Serial))
		default:
			got = append(got, fmt.Sprintf("txn %d", e.Transaction.ID.Request.Number))
		}
	}
	want := []string{"own 0/1", "txn 1", "own 0/6", "own 1/2", "txn 3", "own 1/4"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("the effects are %v, want %v", got, want)
	}
}

// An own write of A behind the claim of a transaction that is still open follows V1 of
// part 10, item 3, as a write of another origin does:
//   - under the authority of the claim it is refused, UNSUPPORTED, by its name: a run
//     holds the closure, so no such write is granted, and evidence that shows one is not
//     built over;
//   - under a later authority, behind a transaction without a COMMIT decision, it stands:
//     that successor adopted the transaction as an ABORT and granted the write after its
//     first run was taken back (part 6, item 3);
//   - behind a COMMIT decision without a result it is refused under every authority.
//
// One before the claim, and any one beside a transaction that ended, is not refused.
// (Until V1 every own write behind an open transaction was refused: "under the authority
// behind" below changed its answer.)
func TestAnOwnWriteBehindAnOpenTransactionIsRefused(t *testing.T) {
	open := func() *RecoveredTransaction { return txnAt(7, place{1, 4}, place{}, 0) }
	same := fmt.Sprintf("%v: an own write of A behind the open transaction of request 7", ErrUnsupported)
	decided := fmt.Sprintf("%v: an own write of A behind the transaction of request 7, which has a COMMIT decision and no result", ErrUnsupported)
	for _, c := range []struct {
		name   string
		own    OwnWrite
		commit bool
		want   string
	}{
		{"before the claim, under the same authority", ownAt(1, 3, true), false, ""},
		{"under the authority before", ownAt(0, 9, true), false, ""},
		{"behind the claim", ownAt(1, 5, true), false, same},
		{"a DECLINE behind the claim", ownAt(1, 5, false), false, same},
		{"under the authority behind", ownAt(2, 1, true), false, ""},
		{"behind the claim, with a COMMIT decision", ownAt(1, 5, true), true, decided},
		{"under the authority behind, with a COMMIT decision", ownAt(2, 1, true), true, decided},
	} {
		txn := open()
		txn.Commit = c.commit
		if c.commit {
			txn.Plan.Source = record.ObjectID{Allocation: record.UUID{1}}
		}
		r := &Recovered{sessions: []recoveredSession{{}}, transactions: []*RecoveredTransaction{txn}, own: []OwnWrite{c.own}}
		err := r.close()
		if c.want == "" && err != nil || c.want != "" && (!errors.Is(err, ErrUnsupported) || err.Error() != c.want) {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	ended := &Recovered{sessions: []recoveredSession{{}}, transactions: []*RecoveredTransaction{txnAt(7, place{1, 4}, place{1, 6}, record.TxnAborted)}, own: []OwnWrite{ownAt(1, 5, true)}}
	if err := ended.close(); err != nil {
		t.Fatalf("beside a transaction that ended: %v", err)
	}
}
