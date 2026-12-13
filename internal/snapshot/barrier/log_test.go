package barrier

import (
	"context"
	"crypto/sha256"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/vfs"
)

func newSim(t *testing.T, seed uint64, data vfs.LossMode) *vfs.Simulator {
	t.Helper()
	s, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: data, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLogAppendLoadAndRefs(t *testing.T) {
	ctx := context.Background()
	sim := newSim(t, 1, vfs.Lose)
	l, err := OpenLog(ctx, sim, "barrier.log", stream(nodeA))
	if err != nil {
		t.Fatal(err)
	}
	r1, err := l.Append(ctx, launch(nodeA), snapshot.BarrierKind, []byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	r2, err := l.Append(ctx, launch(nodeA), snapshot.HoldAckKind, []byte("two"))
	if err != nil {
		t.Fatal(err)
	}
	if r1.Sequence != 1 || r2.Sequence != 2 || r2.Kind != snapshot.HoldAckKind || r1.Stream != stream(nodeA) {
		t.Fatalf("refs %+v %+v", r1, r2)
	}
	sim.Crash()
	l, err = OpenLog(ctx, sim, "barrier.log", stream(nodeA))
	if err != nil {
		t.Fatal(err)
	}
	es := l.Entries()
	if len(es) != 2 || string(es[0].Body) != "one" || es[1].Ref != r2 || es[0].Ref != r1 {
		t.Fatalf("entries after crash %+v", es)
	}
	if es[0].Ref.SHA256 != sha256.Sum256(frameBytes(snapshot.BarrierKind, launch(nodeA), []byte("one"))) {
		t.Fatal("ref hash is not the SHA-256 of the frame")
	}
}

func TestLogDropsATornTailAndKeepsSyncedEntries(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []vfs.LossMode{vfs.Keep, vfs.Tear, vfs.Random} {
		for seed := uint64(1); seed <= 8; seed++ {
			sim := newSim(t, seed, mode)
			l, err := OpenLog(ctx, sim, "barrier.log", stream(nodeA))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := l.Append(ctx, launch(nodeA), snapshot.BarrierKind, []byte("durable")); err != nil {
				t.Fatal(err)
			}
			// An unsynced partial append, as a crash inside Append leaves it.
			f, err := sim.Open(ctx, "barrier.log", os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			half := encodeEntry(frameBytes(snapshot.BarrierKind, launch(nodeA), []byte("lost entry body")))
			if _, err := f.WriteAt(ctx, half[:len(half)-3], l.size); err != nil {
				t.Fatal(err)
			}
			sim.Crash()
			l, err = OpenLog(ctx, sim, "barrier.log", stream(nodeA))
			if err != nil {
				t.Fatalf("mode %d seed %d: %v", mode, seed, err)
			}
			if es := l.Entries(); len(es) != 1 || string(es[0].Body) != "durable" {
				t.Fatalf("mode %d seed %d: entries %+v", mode, seed, es)
			}
			// The log appends after the dropped tail.
			if r, err := l.Append(ctx, launch(nodeA), snapshot.BarrierKind, []byte("next")); err != nil || r.Sequence != 2 {
				t.Fatalf("append after a torn tail: %+v %v", r, err)
			}
		}
	}
}

func TestLogRefusesCorruptionBeforeTheTail(t *testing.T) {
	ctx := context.Background()
	sim := newSim(t, 1, vfs.Lose)
	l, _ := OpenLog(ctx, sim, "barrier.log", stream(nodeA))
	_, _ = l.Append(ctx, launch(nodeA), snapshot.BarrierKind, []byte("first"))
	_, _ = l.Append(ctx, launch(nodeA), snapshot.BarrierKind, []byte("second"))
	f, _ := sim.Open(ctx, "barrier.log", os.O_RDWR, 0)
	_, _ = f.WriteAt(ctx, []byte{'X'}, entryHeader+2+32)
	_ = f.Sync(ctx)
	sim.Crash()
	if _, err := OpenLog(ctx, sim, "barrier.log", stream(nodeA)); err == nil {
		t.Fatal("a corrupt first entry followed by a valid one was accepted")
	}
}
