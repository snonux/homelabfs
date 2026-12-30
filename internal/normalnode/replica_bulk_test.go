package normalnode

import (
	"context"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// The resync that runs need on both nodes of the pair ends B's pin over the connection that the
// daemon really makes, and not only over one with room for a whole chunk in a message.
func TestReplicaCheckpointAcrossBulk(t *testing.T) {
	t.Run("the daemon's limits", func(t *testing.T) { replicaCheckpointAcrossBulk(t, daemonLimits(t)) })
	t.Run("a chunk in a message", func(t *testing.T) {
		limits := daemonLimits(t)
		limits.Message, limits.Bytes = 8<<20, 16<<20
		replicaCheckpointAcrossBulk(t, limits)
	})
}

func replicaCheckpointAcrossBulk(t *testing.T, limits transport.Limits) {
	t.Helper()
	const seed = 4520
	w, b, own, stream, covered := review4m5PinWorld(t, seed)
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatal(err)
	}
	c := readyB(t, w, b, own)
	copyJournalsTo(t, w, c.round.receiver)
	requireResyncPolicy(t, c, stream, covered)
	s := newSocketNetWith(t, seed, true, func(_ int, cfg *transport.Config) {
		cfg.Limits = limits
	})
	n := catchUpOver(t, s)
	n.open(roleB, roleA)
	attachCatchUp(n, roleA, true)
	a := n.tr[roleA].catchUp
	a.journals = NewSharedJournals(w.disk, trimLimits)
	a.roles.runs.capacity = c.roles.runs.capacity
	c.transport = n.tr[roleB]
	dialRole(t, n, roleB, roleA)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := driveReplicaResync(ctx, c); err != nil {
		t.Fatal(err)
	}
	if cuts, err := closureCuts(ctx, own, w.authority); err != nil || len(cuts) == 0 {
		t.Fatal(cuts, err)
	}
	if why, held := pinWhy(t, b, stream, covered+9); held {
		t.Fatal(why)
	}
}

func TestRefusedBatchOnBulkTerminates(t *testing.T) {
	n := newCatchUpNet(t, 4521)
	n.open(roleB, roleA)
	attachCatchUp(n, roleB, false)
	dialRole(t, n, roleB, roleA)
	h := &bulkHolder{c: n.tr[roleB].catchUp, peer: n.w.nodes[roleA].launch}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	got, err := h.Fetch(ctx, receiver.StageRequest{Checkpoint: record.Hash{1}, Part: receiver.PartManifest, Count: 3})
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	for i, c := range got {
		if c.Index != uint64(i) || c.Code != receiver.StageNotHeld {
			t.Fatal(c)
		}
	}
}

func TestLateStageReplyDoesNotConsumeTheNextFetch(t *testing.T) {
	p := new(bulkPeer)
	next := newStageAssembly(record.UUID{2}, receiver.StageRequest{Index: 2, Count: 1})
	p.setStage(next)
	p.routeChunk(record.UUID{1}, record.StageChunk{Index: 1, Code: uint16(receiver.StageNotHeld)})
	p.routeChunk(record.UUID{2}, record.StageChunk{Index: 2, Code: uint16(receiver.StageNotHeld)})
	select {
	case <-next.done:
		if next.err != nil || len(next.whole) != 1 || next.whole[0].Index != 2 {
			t.Fatal(next.whole, next.err)
		}
	default:
		t.Fatal("no reply to second request")
	}
}
