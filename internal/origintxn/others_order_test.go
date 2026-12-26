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

// A write of another origin behind the claim of an open transaction is refused,
// UNSUPPORTED, by a name of its own: the successor publishes that transaction after its
// start, and the write would come into the view before it. One before the claim, and any
// one beside a transaction that ended, is not refused. (5b makes the rule finer: it first
// aborts the adopted transactions whose run was taken back.)
func TestAnothersWriteBehindAnOpenTransactionIsRefused(t *testing.T) {
	name := fmt.Sprintf("%v: an ordinary write of another origin behind the open transaction of request 7", ErrUnsupported)
	for _, c := range []struct {
		name    string
		write   OwnWrite
		refused bool
	}{
		{"before the claim, under the same authority", ownAt(1, 3, true), false},
		{"under the authority before", ownAt(0, 9, true), false},
		{"behind the claim", ownAt(1, 5, true), true},
		{"a DECLINE behind the claim", ownAt(1, 5, false), true},
		{"under the authority behind", ownAt(2, 1, true), true},
	} {
		r := &Recovered{sessions: []recoveredSession{{}}, transactions: []*RecoveredTransaction{txnAt(7, place{1, 4}, place{}, 0)}, others: []OwnWrite{c.write}}
		err := r.close()
		if c.refused != (errors.Is(err, ErrUnsupported) && err.Error() == name) || !c.refused && err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	ended := &Recovered{sessions: []recoveredSession{{}}, transactions: []*RecoveredTransaction{txnAt(7, place{1, 4}, place{1, 6}, record.TxnAborted)}, others: []OwnWrite{ownAt(1, 5, true)}}
	if err := ended.close(); err != nil {
		t.Fatalf("beside a transaction that ended: %v", err)
	}
}

// The writes of the others are not among the effects: no image has them before slice 5b,
// and Effects is what the images are built from.
func TestTheOthersWritesAreNoEffectYet(t *testing.T) {
	r := &Recovered{own: []OwnWrite{ownAt(0, 1, true)}, others: []OwnWrite{ownAt(0, 2, true), ownAt(0, 3, false)}}
	if e := r.Effects(); len(e) != 1 || e[0].Own == nil || e[0].Own.Serial != 1 {
		t.Fatalf("the effects are %+v", e)
	}
	if got := r.OthersWrites(); len(got) != 2 || got[0].Serial != 2 || got[1].Serial != 3 {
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
