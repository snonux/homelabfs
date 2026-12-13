package exit

import (
	"context"
	"errors"
	"slices"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review round 1 refusals: each case kills a mutant that survived the
// round-1 suite.

// TestE03HoldReceiptRefusals: a hold receipt whose durable vector stops
// short of F, or that names another kind-10 checkpoint, keeps the exit at
// EXIT_INTENT with the gates closed ("Exit stays gated").
func TestE03HoldReceiptRefusals(t *testing.T) {
	other := em.ObjectRef{Kind: em.KindCheckpoint, Length: 900, SHA256: hash(0x0e)}
	for name, mut := range map[string]func(*em.PairReceipt){
		"durable short of F": func(rc *em.PairReceipt) { rc.Durable[0].Sequence = 4 },
		"other checkpoint":   func(rc *em.PairReceipt) { rc.Checkpoint, rc.Objects = other, []em.ObjectRef{other} },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c := w.controller()
			w.start(c)
			w.net.mutate[id(nodeB)] = mut
			wantErr(t, c.Run(t.Context()), ErrReceipt)
			if w.phase() != em.PhaseExitIntent {
				t.Fatalf("phase %d", w.phase())
			}
			// Refused at the hold itself: B's receipt is never stored.
			name := closureName("hold/"+hexNode(nodeB), closureKey())
			if _, err := w.steps.Get(t.Context(), id(0x05), name); !errors.Is(err, ErrNoRecord) {
				t.Fatalf("refused receipt stored: %v", err)
			}
			w.gatesClosed()
		})
	}
}

// TestE03CaptureNotAtF: a capture whose checkpoint is not at the cut is
// refused before any node is asked to hold it.
func TestE03CaptureNotAtF(t *testing.T) {
	w := newWorld(t)
	c := w.controller()
	w.start(c)
	w.cutter.mut = func(cp *Capture) { cp.Cut = []em.Position{ePos(4)} }
	wantErr(t, c.Run(t.Context()), ErrReceipt)
	if w.phase() != em.PhaseExitIntent {
		t.Fatalf("phase %d", w.phase())
	}
	for _, node := range []em.UUID{id(nodeA), id(nodeB)} {
		if s, _ := w.stores[node].Load(t.Context()); len(s.Held) != 0 {
			t.Fatalf("node %x holds a capture that is not at F", node[:1])
		}
	}
	w.gatesClosed()
}

// TestE03RebuiltEpochAboveFloor: a reserved history must take an epoch
// above the floor (F's emergency epoch 8, above the normal3 source epoch 7).
func TestE03RebuiltEpochAboveFloor(t *testing.T) {
	plan := em.Plan{Coordination: coordination(), Predecessors3: []em.History3{history3(volume)}}
	fc := em.FinalCut{Cut: []em.Position{ePos(5)}}
	rebuilt := func(epoch uint64) Rebuilt {
		return Rebuilt{Coordination: em.Coordination{Lineage: id(0x0d), Predecessors: []em.UUID{coordination().Lineage}},
			Revision: 1, Histories: []History{{Volume: volume, Configuration: id(0x35), Epoch: epoch, Term: 1}}}
	}
	if err := checkRebuilt(plan, fc, rebuilt(9)); err != nil {
		t.Fatalf("fresh history refused: %v", err)
	}
	wantErr(t, checkRebuilt(plan, fc, rebuilt(8)), ErrSuccessor)
}

// TestE03FenceLineageCarriesFinalCutFences: the successor's FenceLineage
// holds the tag-3 fence predecessor and every FinalCut fence.
func TestE03FenceLineageCarriesFinalCutFences(t *testing.T) {
	w := newWorld(t)
	plan, err := em.DecodePlanObject(w.exitRequest().Plan, em.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	fence := em.ObjectRef{Kind: em.KindLaunchEvidence, Length: 300, SHA256: hash(0x8e)}
	got := fenceLineage(plan, closureKey(), em.FinalCut{Fences: []em.ObjectRef{fence}})
	for _, want := range []record.Hash{record.Hash(hash(0xa9)), record.Hash(fence.SHA256)} {
		if !slices.Contains(got, want) {
			t.Fatalf("FenceLineage %x lacks %x", got, want[:2])
		}
	}
}

// TestE03ForgedCommitRefused: an EXIT_COMMITTED whose ExitCommitted carries
// no receipt of this launch is refused by Participant.Commit, and the gate
// stays closed.
func TestE03ForgedCommitRefused(t *testing.T) {
	w := newWorld(t)
	c := w.controller()
	w.start(c)
	w.net.failCommit = true
	if err := c.Run(t.Context()); err == nil || w.phase() != em.PhaseExitCommitted {
		t.Fatalf("phase %d err %v", w.phase(), err)
	}
	cur, _ := w.current()
	ecb, err := w.host.ReadObject(t.Context(), *cur.Exit)
	if err != nil {
		t.Fatal(err)
	}
	ec, err := em.DecodeExitCommittedObject(ecb, em.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	for i := range ec.Receipts {
		if ec.Receipts[i].Node == launchA {
			ec.Receipts[i].Node.Incarnation = id(0x7b)
		}
	}
	forged, err := em.EncodeExitCommittedObject(ec, em.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	ref := mustRef(t, forged)
	cur.Exit = &ref
	ctl, err := em.EncodeControlObject(cur, em.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	r := CommitRequest{Exit: id(0x05), To: launchA, Control: ctl, Committed: forged}
	wantErr(t, w.participant(nodeA).Commit(t.Context(), r), ErrGated)
	if s, _ := w.stores[id(nodeA)].Load(t.Context()); s.Committed != nil {
		t.Fatal("A recorded a forged EXIT_COMMITTED")
	}
	wantErr(t, w.participant(nodeA).Release(t.Context(), launchA, id(0x05)), ErrGated)
	w.gatesClosed()
}

// TestE03ControllerCopyCheck: an answer whose receipts are consistent with
// its own vector, but whose vector is not A's, is refused by the
// controller's copy check (independent of the participant's).
func TestE03ControllerCopyCheck(t *testing.T) {
	plan := em.Plan{Generation: id(0x23), Scope: em.Scope{Closures: []em.ClosureKey{closureKey()}}}
	ck := em.ObjectRef{Kind: em.KindCheckpoint, Length: 900, SHA256: hash(0x3c)}
	rec := func(h byte) em.RecordRef {
		return em.RecordRef{Encoding: em.EncodingV2, Protection: em.ProtectionEmergency,
			Frame: em.FrameRefV1{StreamKind: em.StreamOwner, Position: ePos(6), SHA256: hash(h)}}
	}
	s := NodeState{Held: map[em.ObjectRef]em.PairReceipt{ck: {Node: launchB, Checkpoint: ck}},
		ModeInstall: []em.RecordRef{rec(0x6e)}, NormalRequired: true, Exit: id(0x05)}
	ans := (&Participant{cfg: ParticipantConfig{Self: launchB}}).answer(s)
	if err := checkAnswer(plan, ans, launchB, []em.ObjectRef{ck}, []em.RecordRef{rec(0x6e)}); err != nil {
		t.Fatalf("copy refused: %v", err)
	}
	wantErr(t, checkAnswer(plan, ans, launchB, []em.ObjectRef{ck}, []em.RecordRef{rec(0x6d)}), ErrInstall)
}

// TestE03ParticipantCopyCheck: B handed a MODE_INSTALL vector that is not
// the one it derives refuses the install itself, before NORMAL_REQUIRED.
func TestE03ParticipantCopyCheck(t *testing.T) {
	w := newWorld(t)
	c := w.controller()
	w.start(c)
	w.net.reqMu[id(nodeB)] = func(r *InstallRequest) {
		r.ModeInstall = slices.Clone(r.ModeInstall)
		r.ModeInstall[0].Frame.SHA256 = hash(0x01)
	}
	wantErr(t, c.Run(t.Context()), ErrInstall)
	if err := w.participant(nodeB).Protect(t.Context()); err != nil {
		t.Fatalf("B persisted NORMAL_REQUIRED for a non-copy vector: %v", err)
	}
	if w.phase() != em.PhasePairDurable {
		t.Fatalf("phase %d", w.phase())
	}
	w.gatesClosed()
}

// TestE03ParticipantAfterNormalRequired: once a node holds NORMAL_REQUIRED
// of one exit, an install of another exit and a new hold are refused, and
// the refused install persists nothing (not even its exclusion set).
func TestE03ParticipantAfterNormalRequired(t *testing.T) {
	w := newWorld(t)
	c := w.controller()
	w.start(c)
	var req InstallRequest
	w.net.reqMu[id(nodeA)] = func(r *InstallRequest) { req = *r }
	w.net.instMu[id(nodeA)] = func(*InstallAnswer) { w.net.down[id(nodeB)] = true } // A installs, then B is unreachable
	if err := c.Run(t.Context()); err == nil {
		t.Fatal("exit passed with B down")
	}
	a := w.participant(nodeA)
	wantErr(t, a.Protect(t.Context()), ErrNormalRequired)
	before, _ := w.stores[id(nodeA)].Load(t.Context())

	prep, err := em.DecodeExitPrepareObject(req.Prepare, em.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	prep.Exit, prep.Barred = id(0x06), append(slices.Clone(prep.Barred), id(0x45))
	slices.SortFunc(prep.Barred, compareUUID)
	if req.Prepare, err = em.EncodeExitPrepareObject(prep, em.Minor21); err != nil {
		t.Fatal(err)
	}
	req.Exit, req.ModeInstall = id(0x06), nil
	_, err = a.Install(t.Context(), req)
	wantErr(t, err, ErrInstall)
	after, _ := w.stores[id(nodeA)].Load(t.Context())
	if after.Exit != id(0x05) || !slices.Equal(after.Barred, before.Barred) {
		t.Fatalf("refused install of another exit changed the node state: exit %x barred %x", after.Exit[:1], after.Barred)
	}

	ck := checkpointAtF(secondClosure(), w.activeRef)
	b, err := em.EncodeCheckpointObject(ck, em.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Hold(t.Context(), HoldRequest{Exit: id(0x05), To: launchA, Closure: secondClosure(), Cut: ck.Committed, Checkpoint: b})
	wantErr(t, err, ErrNormalRequired)
}

// errStore wraps every Get error, as a durable StepStore might.
type errStore struct{ StepStore }

func (e errStore) Get(ctx context.Context, exit em.UUID, name string) ([]byte, error) {
	b, err := e.StepStore.Get(ctx, exit, name)
	if err != nil {
		return nil, errors.Join(errors.New("durable step store"), err)
	}
	return b, nil
}

// TestE03OnceWithWrappingStore: a step store that wraps ErrNoRecord still
// lets once produce and store the first output.
func TestE03OnceWithWrappingStore(t *testing.T) {
	s := errStore{NewMemStepStore()}
	got, err := once(t.Context(), s, id(0x05), "x", func() (int, error) { return 7, nil })
	if err != nil || got != 7 {
		t.Fatalf("once = %d, %v", got, err)
	}
	got, err = once(t.Context(), s, id(0x05), "x", func() (int, error) { return 8, nil })
	if err != nil || got != 7 {
		t.Fatalf("once after store = %d, %v", got, err)
	}
}
