package origintxn

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Slice 5a of r15 (part 10 of the transactions, item 3, V1): an ordinary write of another
// origin behind the claim of a transaction that is still open. As for A's own writes no
// harness makes such frames, so these tests build by hand what the recovery holds once it
// has read the evidence, and ask close.

// V1 as slice 5b makes it: a write of another origin behind the claim of a transaction that
// is still open.
//   - Under the same authority as the claim it is refused, UNSUPPORTED, as before: a run
//     holds the closure, so no such write is granted, and evidence that shows one is not
//     built over.
//   - Under a later authority, behind a transaction without a COMMIT decision, it stands:
//     that successor adopted the transaction as an ABORT, and it granted the write, so its
//     first run was taken back (part 6, item 3). The ABORT has no effect, whenever it is
//     published.
//   - Behind a transaction with a COMMIT decision and no result it is refused under every
//     authority, by a name of its own: the successor publishes that COMMIT after its
//     start, and the write would come into the view before it.
//
// One before the claim, and any one beside a transaction that ended, is not refused.
// (Until 5b every such write behind an open transaction was refused: "under the authority
// behind" below changed its answer.)
func TestAnothersWriteBehindAnOpenTransaction(t *testing.T) {
	open := fmt.Sprintf("%v: an ordinary write of another origin behind the open transaction of request 7", ErrUnsupported)
	decided := fmt.Sprintf("%v: an ordinary write of another origin behind the transaction of request 7, which has a COMMIT decision and no result", ErrUnsupported)
	for _, c := range []struct {
		name   string
		write  OwnWrite
		commit bool
		want   string
	}{
		{"before the claim, under the same authority", ownAt(1, 3, true), false, ""},
		{"under the authority before", ownAt(0, 9, true), false, ""},
		{"behind the claim", ownAt(1, 5, true), false, open},
		{"a DECLINE behind the claim", ownAt(1, 5, false), false, open},
		{"under the authority behind", ownAt(2, 1, true), false, ""},
		{"under the authority behind, a DECLINE", ownAt(2, 1, false), false, ""},
		{"before the claim, with a COMMIT decision", ownAt(1, 3, true), true, ""},
		{"behind the claim, with a COMMIT decision", ownAt(1, 5, true), true, decided},
		{"under the authority behind, with a COMMIT decision", ownAt(2, 1, true), true, decided},
		{"two authorities behind, with a COMMIT decision", ownAt(3, 1, false), true, decided},
	} {
		txn := txnAt(7, place{1, 4}, place{}, 0)
		txn.Commit = c.commit
		if c.commit {
			txn.Plan.Source = record.ObjectID{Allocation: record.UUID{1}}
		}
		r := &Recovered{sessions: []recoveredSession{{}}, transactions: []*RecoveredTransaction{txn}, others: []OwnWrite{c.write}}
		err := r.close()
		if c.want == "" && err != nil || c.want != "" && (!errors.Is(err, ErrUnsupported) || err.Error() != c.want) {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	ended := &Recovered{sessions: []recoveredSession{{}}, transactions: []*RecoveredTransaction{txnAt(7, place{1, 4}, place{1, 6}, record.TxnAborted)}, others: []OwnWrite{ownAt(1, 5, true)}}
	if err := ended.close(); err != nil {
		t.Fatalf("beside a transaction that ended: %v", err)
	}
}

// The COMMITs of the others' writes are among the effects, each at its place (slice 5b;
// before it no image had them, and this test asked that they are none).
func TestTheOthersWritesAreEffects(t *testing.T) {
	r := &Recovered{own: []OwnWrite{ownAt(0, 2, true)}, others: []OwnWrite{ownAt(0, 1, true), ownAt(0, 3, false), ownAt(1, 1, true)}}
	e := r.Effects()
	if len(e) != 3 || e[0].Other == nil || e[0].Other.Serial != 1 || e[1].Own == nil || e[1].Own.Serial != 2 || e[2].Other == nil || e[2].Other.at != (place{1, 1}) {
		t.Fatalf("the effects are %+v", e)
	}
	for _, x := range e {
		if n := btoi(x.Transaction != nil) + btoi(x.Own != nil) + btoi(x.Other != nil); n != 1 {
			t.Fatalf("an effect with %d kinds", n)
		}
	}
	if got := r.OthersWrites(); len(got) != 3 || got[0].Serial != 1 || got[1].Serial != 3 {
		t.Fatalf("OthersWrites is %+v", got)
	}
}

// Only a write whose origin is not A and whose memory holder is A is read as a write of
// another origin: that is the slot rule for O != A. A grant of another origin that names
// anybody else as its recipient is not one, and so stays refused; A's own write is read by
// its own rule and not by this one.
func TestOnlyAWriteWhoseMemoryHolderIsAIsAnothersWrite(t *testing.T) {
	a, b, o := record.Launch{Node: record.UUID{1}}, record.Launch{Node: record.UUID{2}}, record.Launch{Node: record.UUID{3}}
	c := &lineage{authority: record.NormalAuthority{Sequencer: a, OwnerPartner: b}}
	at := func(origin, recipient record.Launch, payload any) grant {
		g := grant{header: record.TxnSlot{OriginLaunch: origin, Recipient: recipient}}
		g.rec.Payload = payload
		return g
	}
	for _, x := range []struct {
		name          string
		g             grant
		others, ownOf bool
	}{
		{"of O, held by A", at(o, a, record.NormalGrant{}), true, false},
		{"of O, held by B", at(o, b, record.NormalGrant{}), false, false},
		{"of O, held by O itself", at(o, o, record.NormalGrant{}), false, false},
		{"of A, held by B", at(a, b, record.NormalGrant{}), false, true},
		{"of A, held by A", at(a, a, record.NormalGrant{}), false, false},
		{"a phase slot of O, held by A", at(o, a, record.TxnHome{}), false, false},
	} {
		if got, own := c.othersWrite(x.g), c.ownWrite(x.g); got != x.others || own != x.ownOf {
			t.Fatalf("%s: another's write %v, an own write %v", x.name, got, own)
		}
	}
}
