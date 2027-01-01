package logicalview_test

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// A view with rows does not count the objects that it makes itself, and the view that follows it counts all of them in its baseline. So the
// running view may take no file with which its successor has no room: nothing would open the volume again.
func TestReviewTopsTheNextViewHasRoomForTheObjects(t *testing.T) {
	c, root, file := bothConfig(t)
	c.Limits.Ledger, c.Limits.MaxSnapshotBytes, c.Limits.Versions, c.Limits.Claims = 10, 1<<20, 16, 16
	id := byte(100)
	for life := range 4 {
		if err := logicalview.CheckBaseline(c); err != nil {
			t.Fatalf("life %d: the view before took every write, and now: %v", life, err)
		}
		var err error
		if c.Budget, err = c.Limits.PrivateBudget(); err != nil {
			t.Fatal(err)
		}
		v, err := logicalview.New(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		f := &viewFixture{config: c, view: v, root: root, file: file}
		for n := range 6 {
			if err := v.AskLedger(uid(id)); err != nil {
				t.Logf("life %d: %d files, then %v", life, n, err)
				return // said before anything happened
			}
			op := createNamed(t, f.snapshot(t), id, root)
			f.publishes(t, f.staged(t, id, op))
			id++
		}
		files := f.snapshot(t)
		t.Logf("life %d: %d objects, the ledger says %+v", life, len(files.Image.Objects), v.Ledger())
		files.Data = nil
		for _, p := range files.Image.Payloads { // all files but the first one are empty
			data := []byte{}
			if p.Object == file {
				data = []byte("base")
			}
			files.Data = append(files.Data, data)
		}
		c.Baseline = []storage.Snapshot{files}
		c.Used = append(c.Used[:0:0], uid(id-1)) // uid is one row
	}
}

// createNamed makes a file with a name of its own.
func createNamed(t *testing.T, s storage.Snapshot, id byte, root fsapi.ObjectID) storage.Operation {
	t.Helper()
	op := create(t, s, id, root, fsapi.ObjectID{Home: root.Home, Allocation: uid(id)}, 0)
	for i := range op.Entries {
		op.Entries[i].Before.Name, op.Entries[i].After.Name = fmt.Sprint("f", id), fmt.Sprint("f", id)
	}
	for i := range op.Objects {
		for j := range op.Objects[i].After.References {
			op.Objects[i].After.References[j].Name = fmt.Sprint("f", id)
		}
	}
	return op
}

// Each transaction that committed stays in A's table of answers for good, whose room is that of the ledger's limit, so the view has to end
// with that limit also where transactions alone come.
func TestReviewTopsTransactionsCountAgainstTheLimit(t *testing.T) {
	c, root, file := bothConfig(t)
	c.Limits.Ledger, c.Limits.Versions = 4, 64
	v, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	f := &viewFixture{config: c, view: v, root: root, file: file}
	n := 0
	for ; n < 12 && v.RoomForTransaction() == nil; n++ {
		r := prepared(t, f, byte(100+n)) //nolint:gosec // small
		<-r.Gate()
		if err := r.Publish(t.Context(), txnPublication(f, uint64(n+1))); err != nil { //nolint:gosec // small
			t.Fatal(err)
		}
		if err := r.Release(); err != nil {
			t.Fatal(err)
		}
	}
	if n > c.Limits.Ledger {
		t.Errorf("%d transactions, and the limit is %d: %+v", n, c.Limits.Ledger, v.Ledger())
	}
}
