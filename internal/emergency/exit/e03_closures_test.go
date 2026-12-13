package exit

import (
	"bytes"
	"slices"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Review round 1, BLOCKING 1: with two closures whose checkpoint refs sort
// by (kind, sha256) in the other order than the scope, the participant's
// correct install answer must still be accepted. Pairing receipts by index
// refused it for good, leaving the exit stuck behind A's NORMAL_REQUIRED.
func TestE03TwoClosureInstallAnswer(t *testing.T) {
	k1 := em.ClosureKey{Closure: id(0x99), Version: 1, Volumes: []em.UUID{id(0x11)}}
	k2 := em.ClosureKey{Closure: id(0x9b), Version: 1, Volumes: []em.UUID{id(0x12)}}
	plan := em.Plan{Generation: id(0x23), Scope: em.Scope{Closures: []em.ClosureKey{k1, k2}}}
	ck1 := em.ObjectRef{Kind: em.KindCheckpoint, Length: 900, SHA256: hash(0xf0)}
	ck2 := em.ObjectRef{Kind: em.KindCheckpoint, Length: 900, SHA256: hash(0x01)}
	pos := func(v em.UUID, seq uint64) em.Position {
		return em.Position{Volume: v, Generation: id(0x23), Configuration: id(0x34), Epoch: 8, Sequence: seq}
	}
	vector := []em.RecordRef{}
	for _, v := range []em.UUID{id(0x11), id(0x12)} {
		vector = append(vector, em.RecordRef{Encoding: em.EncodingV2, Protection: em.ProtectionEmergency,
			Frame: em.FrameRefV1{StreamKind: em.StreamOwner, Position: pos(v, 6), SHA256: hash(0x6d)}})
	}
	s := NodeState{Held: map[em.ObjectRef]em.PairReceipt{
		ck1: {Node: launchA, Durable: []em.Position{pos(id(0x11), 5)}, Objects: []em.ObjectRef{ck1}, Checkpoint: ck1},
		ck2: {Node: launchA, Durable: []em.Position{pos(id(0x12), 5)}, Objects: []em.ObjectRef{ck2}, Checkpoint: ck2},
	}, ModeInstall: vector, NormalRequired: true, Exit: id(0x05)}
	p := &Participant{cfg: ParticipantConfig{Self: launchA}}
	ans := p.answer(s)
	if err := checkAnswer(plan, ans, launchA, []em.ObjectRef{ck1, ck2}, nil); err != nil {
		t.Fatalf("two-closure install answer refused: %v", err)
	}
	// Each checkpoint still needs its own receipt: a duplicated receipt in
	// place of the other closure's is refused.
	ans.Receipts[1] = ans.Receipts[0]
	wantErr(t, checkAnswer(plan, ans, launchA, []em.ObjectRef{ck1, ck2}, nil), ErrReceipt)
}

// A whole exit over two closures whose checkpoint refs sort against the
// scope order completes, activates both successors and opens the gates
// last; each node's install receipts name both checkpoints.
func TestE03TwoClosureExitCompletes(t *testing.T) {
	w := newWorldOf(t, closureKey(), secondClosure())
	c := w.controller()
	w.start(c)
	if err := c.Run(t.Context()); err != nil {
		t.Fatalf("run: %v", err)
	}
	cur, _ := w.current()
	if cur.Phase != em.PhaseExitCommitted || cur.Exit == nil {
		t.Fatalf("two-closure exit ended at phase %d", cur.Phase)
	}
	cks := w.scopeCheckpoints(cur)
	if bytes.Compare(cks[0].SHA256[:], cks[1].SHA256[:]) < 0 {
		t.Fatal("fixture: checkpoint refs sort in scope order; the case needs them reversed")
	}
	if !w.participant(nodeA).Serving() || !w.participant(nodeB).Serving() || w.oracle.readyCount() != 2 {
		t.Fatal("gates not released at both pair nodes")
	}
	w.oracle.check(t)
	ecb, err := w.host.ReadObject(t.Context(), *cur.Exit)
	if err != nil {
		t.Fatal(err)
	}
	ec, err := em.DecodeExitCommittedObject(ecb, em.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	if len(ec.Receipts) != 4 || len(ec.NormalRequired) != 2 {
		t.Fatalf("ExitCommitted carries %d receipts and %d MODE_INSTALL records, want 4 and 2", len(ec.Receipts), len(ec.NormalRequired))
	}
	for _, ck := range cks {
		for _, node := range []em.UUID{id(nodeA), id(nodeB)} {
			if !slices.ContainsFunc(ec.Receipts, func(rc em.PairReceipt) bool { return rc.Checkpoint == ck && rc.Node.Node == node }) {
				t.Fatalf("no install receipt of node %x for checkpoint %x", node[:1], ck.SHA256[:4])
			}
		}
	}
}

// scopeCheckpoints are the PAIR_DURABLE checkpoint refs in scope order.
func (w *world) scopeCheckpoints(cur em.Control) []em.ObjectRef {
	w.t.Helper()
	out := make([]em.ObjectRef, len(w.closures))
	for _, r := range cur.Evidence {
		if r.Kind != em.KindCheckpoint {
			continue
		}
		b, err := w.host.ReadObject(w.t.Context(), r)
		if err != nil {
			w.t.Fatal(err)
		}
		ck, err := em.DecodeCheckpointObject(b, em.Minor21)
		if err != nil {
			w.t.Fatal(err)
		}
		i := slices.IndexFunc(w.closures, func(k em.ClosureKey) bool { return k.Closure == ck.Closure.Closure })
		out[i] = r
	}
	return out
}
