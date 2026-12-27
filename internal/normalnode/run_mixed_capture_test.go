package normalnode

import (
	"slices"
	"testing"

	mixed "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// journalView is every journal of the authority as the evidence has it, at the last slot
// that A selected.
func journalView(t *testing.T, a record.NormalAuthority, in origintxn.RecoverInput) mixed.View {
	t.Helper()
	v := mixed.View{Authority: a}
	streams := map[record.OriginStream]int{}
	for _, j := range in.Journals {
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			i, ok := streams[ref.Stream]
			if !ok {
				i = len(v.Streams)
				streams[ref.Stream] = i
				v.Streams = append(v.Streams, mixed.Stream{Stream: ref.Stream, Anchor: 1})
			}
			v.Streams[i].Frames = append(v.Streams[i].Frames, raw)
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if s, ok := r.Payload.(record.SlotSelection); ok && s.Slot.Serial > v.Cut.Slot.Serial {
				v.Cut = record.SelectedRef{Slot: s.Slot, Certificate: ref}
			}
		}
	}
	return v
}

// A chain of real nodes with an ordinary write of A's own, writes of C and a transaction
// has a mixed checkpoint, though no disk has what B accepted for A: the recovery over the
// disks proves it. A checkpoint that leaves the own write out is refused.
func TestAMixedCaptureHasWhatAWroteItself(t *testing.T) {
	w := newPowerWorld(t, 611, vfs.Lose)
	look5cOn(w)
	if !w.begin() {
		t.Fatal("dark")
	}
	if _, effect := w.toldC(w.asksOfC("three")); !effect {
		t.Fatal("C's client was not answered")
	}
	if err := w.published(w.asks("own"), "own"); err != nil {
		t.Fatalf("A's own write: %v", err)
	}
	if !w.work(1) {
		t.Fatal("no transaction")
	}
	if err := w.published(w.asks("last"), "last"); err != nil {
		t.Fatalf("A's own write at the end: %v", err)
	}
	w.cut(true)
	old := w.authority
	if n := len(w.lineage); n > 0 {
		old = w.lineage[n-1]
	}
	in := w.mixedInput()
	r, err := origintxn.Recover(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.OwnWrites()) != 2 || len(r.OthersWrites()) != 1 {
		t.Fatalf("own %+v others %+v", r.OwnWrites(), r.OthersWrites())
	}
	v := journalView(t, old, in)
	for _, s := range v.Streams {
		if s.Stream.Origin != old.OwnerPartner.Node {
			continue
		}
		for _, raw := range s.Frames {
			if ref, err := record.NormalReference(raw); err != nil || ref.Kind == record.NormalAcceptanceKind {
				t.Fatalf("B's journal has an acceptance (%v): the test shows nothing", err)
			}
		}
	}
	c, err := mixed.CaptureMixed(v, mixed.Meta{Checkpoint: record.UUID{1},
		Baseline: record.ArtifactRef{Name: "baseline", Length: 1, SHA256: record.Hash{0xb0}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{0xb1}},
		Catalog:  record.Hash{0xc0}, Payload: record.Hash{0xd0}, Ledgers: record.Hash{0xe0}}, r.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatalf("the capture: %v", err)
	}
	in.Checkpoint = &c
	again, err := origintxn.Recover(in)
	if err != nil {
		t.Fatalf("the recovery with the checkpoint: %v", err)
	}
	if again.Baseline() != r.Baseline() || again.CheckpointEffects() != len(r.Effects()) {
		t.Fatalf("history %x with %d effects, want %x with %d", again.Baseline(), again.CheckpointEffects(), r.Baseline(), len(r.Effects()))
	}
	own := r.OwnWrites()[0].Operation
	c.Mixed.Identities = slices.DeleteFunc(slices.Clone(c.Mixed.Identities), func(i record.MixedIdentity) bool { return i.Operation == own })
	if _, err := origintxn.Recover(in); err == nil {
		t.Fatal("a checkpoint without A's own write was taken")
	}
}
