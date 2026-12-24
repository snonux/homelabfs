package verify

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

func testID(b byte) fsapi.UUID { return fsapi.UUID{b, 6: 0x40, 8: 0x80} }

func TestTransactionDomainsMustEqualTheInventory(t *testing.T) {
	a, b := logicalview.Domain{ID: testID(1), Session: testID(2)}, logicalview.Domain{ID: testID(3), Session: testID(4)}
	reader := record.TxnDomain{Domain: testID(9), Kind: record.TxnDomainReader, Evidence: record.Hash{1}}
	cache := func(d logicalview.Domain) record.TxnDomain {
		return record.TxnDomain{Domain: d.ID, Kind: record.TxnDomainCache, Evidence: record.Hash{2}}
	}
	empty := reader
	empty.Evidence = record.Hash{}
	accept := func(context.Context, record.TxnID, logicalview.Domain, record.Hash) error { return nil }
	view := cache(a)
	view.Kind = record.TxnDomainView
	for _, c := range []struct {
		name      string
		inventory []logicalview.Domain
		held      []record.TxnDomain
		check     func(context.Context, record.TxnID, logicalview.Domain, record.Hash) error
		want      error
	}{
		{"both", []logicalview.Domain{a, b}, []record.TxnDomain{reader, cache(a), cache(b)}, accept, nil},
		{"none, without a check", nil, []record.TxnDomain{reader}, nil, nil},
		{"one, without a check", []logicalview.Domain{a}, []record.TxnDomain{reader, cache(a)}, nil, fsapi.Unsupported},
		{"another one", []logicalview.Domain{a}, []record.TxnDomain{reader, cache(b)}, accept, fsapi.Unavailable},
		{"one twice", []logicalview.Domain{a, a}, []record.TxnDomain{reader, cache(a), cache(b)}, accept, fsapi.Unavailable},
		{"no reader", []logicalview.Domain{a}, []record.TxnDomain{cache(a)}, accept, fsapi.Unavailable},
		{"reader without evidence", []logicalview.Domain{a}, []record.TxnDomain{empty, cache(a)}, accept, fsapi.Unavailable},
		{"another kind", nil, []record.TxnDomain{reader, view}, accept, fsapi.Unsupported},
	} {
		v := &Verifier{txns: &Transactions{Domain: c.check}}
		check := logicalview.Check{Domains: c.inventory, Evidence: logicalview.Evidence{Acks: c.inventory}}
		if err := v.transactionDomains(t.Context(), check, record.CommittedTxn{Domains: c.held}); !errors.Is(err, c.want) || c.want == nil && err != nil {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

// One directory that changes its parent, name and ledger.
func TestSameRedoComparesEveryEdit(t *testing.T) {
	dir, from, to := fsapi.ObjectID{Home: testID(1), Allocation: testID(2)}, fsapi.ObjectID{Home: testID(1), Allocation: testID(3)}, fsapi.ObjectID{Home: testID(1), Allocation: testID(4)}
	redo := record.Redo{
		Objects: []record.ObjectEdit{{Object: dir, ExpectedRevision: 3, After: record.Metadata{Revision: 4, Type: uint8(fsapi.Directory), Nlink: 2}}},
		Entries: []record.EntryEdit{{Parent: from, Name: "a", Before: record.EntryState{Revision: 1, Target: &dir}, After: record.EntryState{Revision: 2}}},
		Ledgers: []record.LedgerEdit{{Object: dir, ExpectedRevision: 1, ResultingRevision: 2, ExpectedNlink: 1, ResultingNlink: 1,
			Remove: []record.Reference{{Parent: from, Name: "a", EntryRevision: 1}}, Add: []record.Reference{{Parent: to, Name: "b", EntryRevision: 1}}}},
		Parents: []record.ParentEdit{{Directory: dir, After: record.ParentState{Revision: 2, Parent: to, ParentEntryRevision: 1}}},
	}
	honest := func() storage.Operation {
		target := dir
		return storage.Operation{
			Objects: []storage.ObjectChange{{Before: 3, After: storage.Object{Attr: fsapi.Attr{Object: dir, Kind: fsapi.Directory, Nlink: 2, Revision: 4}, LedgerRevision: 2,
				References: []storage.Reference{{Parent: to, Name: "b", Revision: 1}}, Parent: &storage.Parent{Revision: 2, Object: to, EntryRevision: 1}}}},
			Entries: []storage.EntryChange{{Before: storage.Entry{Parent: from, Name: "a", Revision: 1, Target: &target}, After: storage.Entry{Parent: from, Name: "a", Revision: 2}}},
		}
	}
	if !sameRedo(honest(), redo) {
		t.Fatal("the honest operation differs")
	}
	for name, edit := range map[string]func(*storage.Operation, *record.Redo){
		"one object more":    func(o *storage.Operation, _ *record.Redo) { o.Objects = append(o.Objects, o.Objects[0]) },
		"one entry more":     func(o *storage.Operation, _ *record.Redo) { o.Entries = append(o.Entries, o.Entries[0]) },
		"another old target": func(o *storage.Operation, _ *record.Redo) { o.Entries[0].Before.Target.Allocation = testID(7) },
		"a target too many":  func(o *storage.Operation, _ *record.Redo) { o.Entries[0].After.Target = &to },
		"attributes":         func(o *storage.Operation, _ *record.Redo) { o.Objects[0].After.Attr.Mode = 1 },
		"one reference more": func(o *storage.Operation, _ *record.Redo) {
			o.Objects[0].After.References = append(o.Objects[0].After.References, storage.Reference{Parent: to, Name: "c", Revision: 1})
		},
		"another parent":      func(o *storage.Operation, _ *record.Redo) { o.Objects[0].After.Parent.Object = from },
		"no parent":           func(o *storage.Operation, _ *record.Redo) { o.Objects[0].After.Parent = nil },
		"a creation":          func(o *storage.Operation, r *record.Redo) { o.Objects[0].Before, r.Objects[0].ExpectedRevision = 0, 0 },
		"a ledger alone":      func(o *storage.Operation, r *record.Redo) { o.Objects, r.Objects, r.Parents = nil, nil, nil },
		"a parent edit alone": func(o *storage.Operation, r *record.Redo) { o.Objects, r.Objects, r.Ledgers = nil, nil, nil },
		"a reference kept": func(o *storage.Operation, r *record.Redo) {
			o.Objects[0].After.References = append(o.Objects[0].After.References, storage.Reference{Parent: from, Name: "a", Revision: 1})
			r.Ledgers[0].ResultingNlink = 2
		},
	} {
		op, changed := honest(), redo
		changed.Objects = append([]record.ObjectEdit(nil), redo.Objects...)
		changed.Ledgers = append([]record.LedgerEdit(nil), redo.Ledgers...)
		edit(&op, &changed)
		if sameRedo(op, changed) {
			t.Errorf("%s was accepted", name)
		}
	}
}

// A rename always has an operation at its object's home, even without an edit.
func TestTransactionEffectAtTheObjectsHome(t *testing.T) {
	home, source := testID(1), fsapi.ObjectID{Home: testID(1), Allocation: testID(2)}
	v := &Verifier{authority: record.NormalAuthority{Volumes: []record.NormalVolume{{Volume: home}}}}
	txn := record.CommittedTxn{Intent: record.Intent{Arguments: record.Rename{Source: source, Noop: true}}, Source: source, Redo: map[record.UUID]record.Redo{home: {}, testID(5): {}}}
	op := storage.Operation{Kind: storage.Rename, Object: source, Position: fsapi.Position{Volume: home}}
	if err := v.transactionEffect(logicalview.Stage{Operations: []storage.Operation{op}}, txn); err != nil {
		t.Fatal(err)
	}
	if err := v.transactionEffect(logicalview.Stage{}, txn); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("without the operation: %v", err)
	}
	for name, volume := range map[string]record.UUID{"a home without a change": testID(5), "a home outside the transaction": testID(6)} {
		v.authority.Volumes = append(v.authority.Volumes, record.NormalVolume{Volume: volume})
		more := op
		more.Position.Volume = volume
		for _, operations := range [][]storage.Operation{{op, more}, {more}} {
			if err := v.transactionEffect(logicalview.Stage{Operations: operations}, txn); !errors.Is(err, fsapi.Stale) {
				t.Errorf("%s, %d operations: %v", name, len(operations), err)
			}
		}
	}
}
