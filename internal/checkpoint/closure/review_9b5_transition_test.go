package closure

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/simtest"
)

func review9b5Views(t *testing.T, data string) (View, View) {
	t.Helper()
	w := simtest.New(t, 962)
	w.Submit(simtest.NodeC, "one", write(data))
	w.Run()
	first := simView(t, w)
	w.Submit(simtest.NodeD, "two", write("YZ"))
	w.Run()
	return first, simView(t, w)
}

func review9b5Capture(t *testing.T, v View, meta Meta) record.ClosureCheckpoint {
	t.Helper()
	m, err := Capture(v, meta)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The old K can be larger than the new K. Bind the new manifest to the
// exact old digest and require the caller's independent promise evidence.
func TestReview9b5ShorterLineage(t *testing.T) {
	one, two := review9b5Views(t, "ab")
	old := review9b5Capture(t, two, simMeta())
	old.Authority = hash(0x71)
	old.Cut.Slot.Authority = old.Authority
	old.Volumes[0].Cut = old.Cut
	meta := simMeta()
	meta.Checkpoint = id(3)
	meta.Predecessor = &old
	meta.Promise = ptr(ref(nodeA, 7, record.NormalPromiseKind))
	got := review9b5Capture(t, one, meta)
	if old.Cut.Slot.Serial != 2 || len(got.Slots) != 1 || got.Slots[0].Serial != 1 || got.Slots[0].Selection != one.Cut.Certificate {
		t.Fatalf("unexpected restart at K=%d with %d slots", got.Cut.Slot.Serial, len(got.Slots))
	}
	raw, err := record.EncodeClosureCheckpoint(got)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := record.ClosureCheckpointDigest(got)
	if err != nil {
		t.Fatal(err)
	}
	in := Inputs{Authority: one.Authority, Predecessor: &old, Promise: ptr(ref(nodeA, 7, record.NormalPromiseKind))}
	if _, err := VerifyObject(raw, digest, in); err != nil {
		t.Fatal(err)
	}
	wrong := in
	wrong.Promise = nil
	_, err = VerifyObject(raw, digest, wrong)
	requireRule(t, err, RulePromise)
	old.Checkpoint = id(8)
	_, err = VerifyObject(raw, digest, in)
	requireRule(t, err, RuleSlots)
}

// A reader can forget the prior cut's selection for a continuation.
// After a transition the same omission must prevent a new capture.
func TestReview9b5MissingFirstSelection(t *testing.T) {
	one, two := review9b5Views(t, "ab")
	first := review9b5Capture(t, one, simMeta())
	partial := read(t, two, func(r record.NormalRef) bool { return r != one.Cut.Certificate })
	if _, err := Capture(partial, simMeta()); err == nil {
		t.Fatal("first capture skipped the missing selection")
	}
	meta := simMeta()
	meta.Checkpoint = id(2)
	meta.Predecessor = &first
	same := review9b5Capture(t, partial, meta)
	if len(same.Slots) != 1 || same.Slots[0].Selection != two.Cut.Certificate {
		t.Fatal("continuation lost slot two")
	}
	first.Authority = hash(0x72)
	first.Cut.Slot.Authority = first.Authority
	first.Volumes[0].Cut = first.Cut
	if _, err := Capture(partial, meta); err == nil {
		t.Fatal("transition skipped the missing selection")
	}
}

func TestReview9b5DifferentPredecessorAtSameSlot(t *testing.T) {
	one, two := review9b5Views(t, "ab")
	other, _ := review9b5Views(t, "cd")
	if one.Cut.Slot != other.Cut.Slot || one.Cut.Certificate == other.Cut.Certificate {
		t.Fatal("need different certificates for the same slot")
	}
	prior := review9b5Capture(t, other, simMeta())
	meta := simMeta()
	meta.Checkpoint = id(2)
	meta.Predecessor = &prior
	if _, err := Capture(two, meta); err == nil {
		t.Fatal("accepted slot two even though its predecessor certificate differs from the named checkpoint cut")
	}
}
