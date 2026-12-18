package simtest

import (
	"errors"
	"git.buetow.org/homelabfs/internal/admission"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
)

// Trace 8: owner-origin rejects self memory: A cannot be M for its own write
// (neither as an origin runtime nor as a memory recipient), so B must be.
// B emits RESULT_ACCEPT and loses its RAM in an unobserved crash; its
// delayed receipt still certifies B's earlier retention and A finishes. B's
// new incarnation holds nothing, cannot prove ABORT or regain readiness,
// and once A learns the restart the old receipt is rejected.
func TestTraceOwnerOriginSelfRejectionAndLateReceipt(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		if _, err := origin.New(origin.Config{Authority: w.Authority, Stream: w.Stream(NodeA), Launch: w.Launch(NodeA), Session: w.uuid("s"), Next: 1,
			Source: w.O[NodeC].Source, Peer: originPeer{w.O[NodeC]}}); !errors.Is(err, origin.ErrRefused) {
			t.Fatalf("origin runtime for O = A: %v", err)
		}
		w.SubmitOwner("own", write("f", 0, "QQ"))
		w.A.pump()
		w.OwnerStage()
		fragment, _ := w.A.Frames.Frame(w.A.owner.fragment)
		if _, err := w.A.Memory.Prepare(memory.Prepare{Fragment: fragment}); !errors.Is(err, memory.ErrRole) {
			t.Fatalf("A as memory for its own write: %v", err)
		}
		w.Bus.Fault(hold(func(m *Message) bool { return m.Label == "RESULT_ACCEPT" && m.From == NodeB }))
		w.Run()
		late := w.Bus.Held()
		if len(late) != 1 || w.A.owner.replied {
			t.Fatalf("held %d replied %v", len(late), w.A.owner.replied)
		}
		w.Crash(NodeB) // unobserved: A's authority still names this incarnation
		w.Bus.ClearFaults()
		w.Bus.Release(all)
		w.Run()
		if !w.A.owner.replied || len(w.Bus.Rejected) != 0 {
			t.Fatalf("late receipt from the crashed B: replied %v rejected %v", w.A.owner.replied, w.Bus.Rejected)
		}
		if got := content(w.History.Read("after"), w.File()); got != "QQcd" {
			t.Fatalf("after late receipt %q", got)
		}
		w.knownRestartOfB(t, late[0])
		w.History.Read("restarted")
		linearizable(t, w)
		caught(t, w, "rollback after the late receipt", func(tr *sim.ConcurrentTrace) { setContent(tr, 1, w.File(), BaselineData); tr.Reads[1].View.Cut = nil })
	})
}

// knownRestartOfB restarts B. The new incarnation has an empty tail and no
// readiness; after A installs it as owner partner, the old receipt is stale.
func (w *World) knownRestartOfB(t *testing.T, receipt *Message) {
	t.Helper()
	grant := w.A.owner.grant
	w.Restart(NodeB)
	if !errors.Is(w.B.RoleErr, memory.ErrRole) {
		t.Fatalf("new B incarnation took the memory role: %v", w.B.RoleErr)
	}
	// Even a recipient bound to the old launch (as if B's RAM were rebuilt
	// from its empty tail) holds nothing and cannot resolve the slot.
	r := admission.Resources{Bytes: 1 << 20, Operations: 64, OwnerRAM: 1 << 20, Dependencies: 1 << 20}
	empty, err := memory.New(memory.Config{Self: w.Authority.OwnerPartner, Authority: w.Authority, Baseline: w.baselineHash(), Stream: partnerStream{w.B},
		Limits: admission.Limits{Global: r, PerPeer: r, PerVolume: r}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := empty.Holding(grant); ok {
		t.Fatal("empty tail holds the old obligation")
	}
	if _, err := empty.Choose(memory.Choice{Grant: grant}); err == nil {
		t.Fatal("empty tail resolved the slot")
	}
	descriptor, _ := w.machines[NodeB].auth.Advertise()
	if err := w.machines[NodeA].auth.Negotiate(w.machines[NodeB].identity(), w.uuid("session/new-b"), descriptor); err == nil {
		t.Fatal("A negotiated with a B incarnation its authority does not name")
	}
	learned := w.Authority
	learned.OwnerPartner = w.Launch(NodeB)
	if err := w.machines[NodeA].auth.Install(learned); err != nil {
		t.Fatal(err)
	}
	replay := *receipt
	w.Bus.enqueue(&replay)
	w.Bus.Step()
	requireRefusedBy(t, w, receipt.Label, "receiver A")
}

// A memory acceptance that A creates for its own stream cannot exist: the
// normal3 codec refuses an acceptance whose recipient is the origin, so A
// can never count itself as M (owner-origin self rejection).
func TestOwnerOriginSelfAcceptanceCannotBeEncoded(t *testing.T) {
	t.Parallel()
	w := New(t, 1)
	w.SubmitOwner("own", write("f", 0, "QQ"))
	w.A.pump()
	w.OwnerStage()
	o := w.A.owner
	self := record.MemoryAcceptance{Grant: o.grant, Slot: o.g.Slot, Origin: w.A.stream, Recipient: w.Launch(NodeA), Phase: 1, Target: o.grant, Dependencies: []record.NormalRef{o.grant}}
	if _, err := record.EncodeNormal(record.NormalRecord{Stream: w.A.stream, Sequence: w.A.Ledger.Next(), Operation: o.g.Operation, Creator: w.Launch(NodeA), Payload: self}); err == nil {
		t.Fatal("A encoded a memory acceptance of its own write")
	}
	// Positive control: the same acceptance created by B encodes.
	byB := self
	byB.Recipient = w.Launch(NodeB)
	if _, err := record.EncodeNormal(record.NormalRecord{Stream: w.Stream(NodeB), Sequence: 1, Operation: o.g.Operation, Creator: w.Launch(NodeB), Payload: byB}); err != nil {
		t.Fatalf("B's acceptance: %v", err)
	}
}

// Trace 8, the spec table's literal row: B emits COMMIT_ACCEPT for A's own
// write and crashes unobserved before it arrives. The late receipt still
// certifies B's retention, so A selects; but the result needs B's
// RESULT_ACCEPT and B's RAM is gone, so the slot stays selected and
// unpublished and the client reply unknown. Once A installs B's new
// incarnation, the old receipt is refused. (The table's further case, A
// also losing its unique disk, is a durability gap this model does not
// exercise: A's ledger here survives.)
func TestTraceOwnerOriginLateCommitAccept(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		own := w.SubmitOwner("own", write("f", 0, "QQ"))
		w.A.pump()
		w.OwnerStage()
		w.Bus.Fault(hold(func(m *Message) bool { return m.Label == "COMMIT_ACCEPT" && m.From == NodeB }))
		w.Run()
		late := w.Bus.Held()
		if len(late) != 1 || w.A.owner.replied {
			t.Fatalf("held %d replied %v", len(late), w.A.owner.replied)
		}
		w.Crash(NodeB)
		w.Bus.ClearFaults()
		w.Bus.Release(all)
		w.Run()
		if w.A.owner.result.Kind == 0 || w.A.owner.replied || len(w.Bus.Rejected) != 0 {
			t.Fatalf("late COMMIT_ACCEPT: selected %v replied %v rejected %v", w.A.owner.result.Kind != 0, w.A.owner.replied, w.Bus.Rejected)
		}
		if got := content(w.History.Read("selected"), w.File()); got != BaselineData {
			t.Fatalf("selected but unprotected owner write visible: %q", got)
		}
		w.knownRestartOfB(t, late[0])
		if w.A.owner.replied || w.History.Reply(own) != nil {
			t.Fatal("the slot resolved without B's RESULT_ACCEPT")
		}
		linearizable(t, w)
		caught(t, w, "unprotected owner write visible", func(tr *sim.ConcurrentTrace) { setContent(tr, 0, w.File(), "QQcd"); tr.Reads[0].View.Cut = nil })
	})
}
