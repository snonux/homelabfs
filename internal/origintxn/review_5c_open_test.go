package origintxn

import (
	"errors"
	"testing"
)

// A write can be in a later authority for one open transaction and the
// original authority for another. Both constraints must still hold.
func TestConfirm5cV1ChecksEveryOpenTransaction(t *testing.T) {
	r := &Recovered{
		sessions: []recoveredSession{{}},
		transactions: []*RecoveredTransaction{
			txnAt(7, place{1, 3}, place{}, 0),
			txnAt(8, place{2, 6}, place{}, 0),
		},
		own:    []OwnWrite{ownAt(2, 7, true)},
		others: []OwnWrite{ownAt(3, 5, true)},
	}
	if err := r.close(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("A's write under the second claim's authority: %v", err)
	}
	r.own = []OwnWrite{ownAt(3, 6, true)}
	if err := r.close(); err != nil {
		t.Fatalf("both writes after the two take-backs: %v", err)
	}
	got := r.Effects()
	if len(got) != 2 || got[0].Other == nil || got[1].Own == nil {
		t.Fatalf("lost or reordered writes: %+v", got)
	}
}
