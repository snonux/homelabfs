package baseline

import (
	"context"
	"runtime"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

type heapAt struct{ held uint64 }

func (h *heapAt) Check(ctx context.Context, c logicalview.Check) error {
	if c.Phase == logicalview.Recovery {
		var m runtime.MemStats
		runtime.GC()
		runtime.GC()
		runtime.ReadMemStats(&m)
		h.held = m.HeapAlloc
		runtime.KeepAlive(c)
	}
	return ctx.Err()
}

// What a restore from a checkpoint holds when its state is verified, as a multiple of the
// baseline's file: no more than the budget and one file of the checkpoint (docs/design/Lab-mount.md,
// "Inspect a replica").
func TestReviewHb5N6aWhatARestoreHolds(t *testing.T) {
	disk, m := published(t, 32<<20)
	var start runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&start)
	_, raw, err := closurestore.ReadCurrent(t.Context(), disk, m.Cluster, m.Closure)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Decode(m, raw)
	if err != nil {
		t.Fatal(err)
	}
	h := &heapAt{}
	limits := logicalview.Limits{MaxSnapshotBytes: 64 << 20}
	budget, err := limits.PrivateBudget()
	if err != nil {
		t.Fatal(err)
	}
	s, err := b.Restore(t.Context(), logicalview.Config{Authority: testAuthority(), Baseline: []storage.Snapshot{b.Snapshot}, Budget: budget, Verifier: h, Limits: limits}, nil)
	if err != nil {
		t.Logf("the restore: %v", err)
	} else {
		defer func() { _ = s.Close() }()
	}
	runtime.KeepAlive(b) // as the claims of a ranged one do
	if h.held == 0 {
		t.Fatal("the state was never verified")
	}
	view, again, err := limits.Room()
	if err != nil {
		t.Fatal(err)
	}
	held := int64(h.held) - int64(start.HeapAlloc)
	t.Logf("a baseline of %d MiB: %d MiB held (%d before), %d MiB reserved", m.Baseline.Length>>20, held>>20, start.HeapAlloc>>20, (view+again)>>20)
	if held < 0 || uint64(held) > view+again+m.Baseline.Length {
		t.Errorf("more than the budget and one file")
	}
}
