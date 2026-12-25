package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// An adopted ABORT whose first run was taken back leaves the view as free as one that got
// its result: the reservation would answer each later write BUSY.
func TestAbandonFreesTheViewOfAnAdoptedAbort(t *testing.T) {
	f := openTx(t, nil, nil)
	p := f.planner
	id := func(n uint64) record.TxnID { return record.TxnID{Request: record.RequestID{Number: n}} }
	if err := p.Adopt(id(1), origintxn.Plan{}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.view.ReserveTransaction(t.Context(), transactionClaim(id(2))); err == nil {
		t.Fatal("the view was free")
	}
	p.Abandon(id(3)) // another one
	if p.active == nil {
		t.Fatal("another transaction freed it")
	}
	p.Abandon(id(1))
	if p.active != nil || p.err != nil {
		t.Fatalf("still held, %v", p.err)
	}
	r, err := f.view.ReserveTransaction(t.Context(), transactionClaim(id(2)))
	if err != nil {
		t.Fatal(err)
	}
	r.Discard()
	if err := r.Release(); err != nil {
		t.Fatal(err)
	}
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
		t.Fatalf("a rename afterwards: %+v", out)
	}
}
