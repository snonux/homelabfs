package handoff

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Finding 3. The log of a handoff has the rule that the controller log has now, and not its cure: the next process loads a record
// whose name a power cut still takes away.
func TestReviewPSyncShowsTheHandoffLogForgets(t *testing.T) {
	ctx := context.Background()
	forgotten := 0
	for at := 0; ; at++ {
		sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
		if err != nil {
			t.Fatal(err)
		}
		c := &vfstest.Cut{Simulator: sim, Left: -1}
		log, err := cutStore(t, c).Create(ctx, testAttempt, testClosure, ctl1, testHeader())
		if err != nil {
			t.Fatal(err)
		}
		c.Left = at
		_ = log.commit(ctx, Record{Type: TypeIntent, Phase: Reserve})
		if !c.Hit {
			break
		}
		c.Left = -1
		seen := len(cutStore(t, c).mustLoad(t, testClosure).Records())
		c.Crash()
		if left := len(cutStore(t, c).mustLoad(t, testClosure).Records()); left < seen {
			forgotten++
		}
	}
	if forgotten == 0 {
		t.Fatal("cured; turn this test round")
	}
}
