package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Without runs the default daemon still answers StageRequest on bulk: NOT_HELD.
// Delivery on that connection must continue afterwards.
func TestReview4m5StageRequestWithoutRunsKeepsDelivery(t *testing.T) {
	n := newCatchUpNet(t, 4510)
	n.open(roleB, roleA)
	attachCatchUp(n, roleA, false)
	attachCatchUp(n, roleB, false)
	p := dialRole(t, n, roleB, roleA)
	h := &bulkHolder{c: n.tr[roleB].catchUp, peer: n.w.nodes[roleA].launch}
	got, err := h.Fetch(t.Context(), receiver.StageRequest{Checkpoint: record.Hash{1}, Part: receiver.PartManifest, Count: 1})
	if err != nil {
		t.Fatalf("StageRequest without runs: %v", err)
	}
	if len(got) != 1 || got[0].Code != receiver.StageNotHeld {
		t.Fatalf("without runs A served %+v", got)
	}
	n.deliver(p, n.frame(n.stream(roleB, "b"), roleB, 1))
	n.await("B's frame at A after a StageRequest", func() bool { return n.ingested() == 1 })
}

func TestReview4m5StageRequestWithRunsIsAnsweredOnBulk(t *testing.T) {
	n := newCatchUpNet(t, 4513)
	n.open(roleB, roleA)
	attachCatchUp(n, roleA, true)
	attachCatchUp(n, roleB, true)
	_ = dialRole(t, n, roleB, roleA)
	h := &bulkHolder{c: n.tr[roleB].catchUp, peer: n.w.nodes[roleA].launch}
	got, err := h.Fetch(t.Context(), receiver.StageRequest{Checkpoint: record.Hash{1}, Part: receiver.PartManifest, Count: 1})
	if err != nil {
		t.Fatalf("StageRequest with runs on a real bulk session: %v", err)
	}
	if len(got) != 1 || got[0].Code != receiver.StageNotHeld {
		t.Fatalf("A with runs and an empty disk served %+v", got)
	}
}

func TestReview4m5NilCatchUpHoldStageIsNotHeld(t *testing.T) {
	n := newCatchUpNet(t, 4511)
	n.open(roleB, roleA)
	p := dialRole(t, n, roleB, roleA)
	c := &CatchUp{transport: n.tr[roleB], self: n.w.nodes[roleB].launch, repl: n.w.nodes[roleB].r}
	h := &bulkHolder{c: c, peer: n.w.nodes[roleA].launch}
	got, err := h.Fetch(t.Context(), receiver.StageRequest{Checkpoint: record.Hash{1}, Part: receiver.PartManifest, Count: 1})
	if err != nil {
		t.Fatalf("StageRequest with no catch-up on A: %v", err)
	}
	if len(got) != 1 || got[0].Code != receiver.StageNotHeld {
		t.Fatalf("nil catch-up served %+v", got)
	}
	n.deliver(p, n.frame(n.stream(roleB, "b"), roleB, 1))
	n.await("B's frame at A after a StageRequest with no catch-up", func() bool { return n.ingested() == 1 })
}

func TestReview4m5FourMiBChunkCannotCrossTheDaemonBulkLimit(t *testing.T) {
	n := newCatchUpNet(t, 4512)
	n.open(roleB, roleA)
	attachCatchUp(n, roleA, true)
	attachCatchUp(n, roleB, true)
	_ = dialRole(t, n, roleB, roleA)
	p := n.tr[roleB].peerTo(n.w.nodes[roleA].launch.Node)
	if p == nil {
		t.Fatal("no bulk connection from B to A")
	}
	l, err := n.carriers[roleB].link(n.w.nodes[roleA].launch)
	if err != nil {
		t.Fatal(err)
	}
	chunk := record.StageChunk{Checkpoint: record.Hash{7}, Part: 3, Artifact: "baseline", Length: 4_194_304, Data: make([]byte, 4_194_304)}
	if err := sendStage(t.Context(), p.conn, l.header, chunk); err == nil {
		t.Fatal("a 4 MiB StageChunk was sent on a daemon-sized bulk connection")
	}
}

func attachCatchUp(n *catchUpNet, m int, runs bool) {
	r := n.w.nodes[m].r
	cfg := r.roles.cfg
	if runs {
		cfg.runs = &runsConfig{}
	}
	n.tr[m].catchUp = &CatchUp{repl: r, roles: cfg, self: r.local, journals: NewSharedJournals(newStoreDisk(n.w.t, vfs.Config{}), trimLimits), transport: n.tr[m]}
}

func dialRole(t *testing.T, n *catchUpNet, from, to int) delivery.Peer {
	t.Helper()
	p, err := n.tr[from].dial(t.Context(), n.w.nodes[to].launch)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}
