package normalnode

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 12dad72af. A write that its origin declined under one authority leaves no entry in the
// ledger of the successor's view (part 9 of the transactions, slice 3b), so the same request under
// the same operation gets a grant there. The history digest and the checkpoint have the operation
// twice then, and no A did wrong: a checkpoint behind a start may not refuse it
// (TestReviewLastADeclinedWriteAskedAgainUnderTheSuccessor in internal/replication/sequencer).
func TestReviewLastTheSuccessorGrantsADeclinedOperationAgain(t *testing.T) {
	w := newPowerWorld(t, 137, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	w.beforeGrant = func(x ownWrite) {
		if _, err := x.origin.Cancel(t.Context(), x.operation); err != nil {
			t.Logf("the cancel: %v", err)
		}
	}
	declined, _ := w.own("declined")
	w.beforeGrant = nil
	w.net.settle()
	w.cut(true)
	if read, _ := w.readOwnWrites(); len(read) != 1 || read[0].Commit || read[0].Operation != declined.operation {
		t.Fatalf("the recovery read %+v", read)
	}
	for _, n := range w.nodes {
		n.r.roles.cfg.runs.ownWrites = true
	}
	if !w.begin() {
		t.Fatal("the successor does not begin")
	}
	cl, before := w.closure(), len(w.a.grants)
	again := declined.request
	fresh, _ := w.net.b.claim(roleA, "fresh")
	again.Wire.Origin = fresh.Origin // the stream has the epoch of the successor
	again.Launch = w.nodes[roleA].launch
	err := cl.sequence(t.Context(), func(ctx context.Context) error {
		if err := cl.machine.Submit(again); err != nil {
			return err
		}
		_, err := cl.pump(ctx, again.Wire.Operation)
		return err
	})
	if err != nil || len(w.a.grants) != before+1 {
		t.Fatalf("%v, and %d new grants", err, len(w.a.grants)-before)
	}
}
