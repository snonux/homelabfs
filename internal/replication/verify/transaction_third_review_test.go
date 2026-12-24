package verify

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// A redo whose home has only ledger or parent edits, without the object that
// carries them. No honest planner writes it. The home's own operation is
// refused; this shows whether leaving the operation out is refused too.
func TestThirdReviewRedoOfLedgersAlone(t *testing.T) {
	home, other := testID(1), testID(5)
	source := fsapi.ObjectID{Home: home, Allocation: testID(2)}
	v := &Verifier{authority: record.NormalAuthority{Volumes: []record.NormalVolume{{Volume: home}, {Volume: other}}}}
	for name, redo := range map[string]record.Redo{
		"a ledger": {Ledgers: []record.LedgerEdit{{Object: fsapi.ObjectID{Home: other, Allocation: testID(3)}, ResultingRevision: 2}}},
		"a parent": {Parents: []record.ParentEdit{{Directory: fsapi.ObjectID{Home: other, Allocation: testID(3)}}}},
	} {
		txn := record.CommittedTxn{Intent: record.Intent{Arguments: record.Rename{Source: source}}, Source: source, Redo: map[record.UUID]record.Redo{home: {}, other: redo}}
		op := storage.Operation{Kind: storage.Rename, Object: source, Position: fsapi.Position{Volume: home}}
		more := op
		more.Position.Volume = other
		if err := v.transactionEffect(logicalview.Stage{Operations: []storage.Operation{op, more}}, txn); !errors.Is(err, fsapi.Stale) {
			t.Errorf("%s alone, with an operation: %v", name, err)
		}
		t.Logf("%s alone, without an operation: %v", name, v.transactionEffect(logicalview.Stage{Operations: []storage.Operation{op}}, txn))
	}
}
