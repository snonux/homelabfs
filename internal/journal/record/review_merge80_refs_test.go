package record

import (
	"errors"
	"math/rand/v2"
	"testing"
)

// Review of the merge of PR 79 into PR 80: the check of typed references takes a start (from) and
// a base. With one of them absent it must be the check of the parent that had the other.

var errMerge80 = errors.New("refused")

// merge80Start and merge80Floor are what the parents did with one selected reference.
func merge80Start(ref SelectedRef, graph map[NormalRef]NormalRecord, from *txnBelow) error {
	if from.has(ref.Certificate) {
		return from.selected(ref)
	}
	if p, ok := graph[ref.Certificate].Payload.(SlotSelection); !ok || p.Slot != ref.Slot {
		return errMerge80
	}
	return nil
}

func merge80Floor(ref SelectedRef, graph map[NormalRef]NormalRecord, base GraphBase) error {
	frame, held := graph[ref.Certificate]
	if !held && base.below(ref.Certificate) {
		return nil
	}
	if p, ok := frame.Payload.(SlotSelection); !ok || p.Slot != ref.Slot {
		return errMerge80
	}
	return nil
}

func TestReviewMerge80EachSideAloneIsItsParent(t *testing.T) {
	r := rand.New(rand.NewPCG(80, 3)) //nolint:gosec // seeded
	streams := []OriginStream{{Epoch: 1}, {Epoch: 2}}
	slot := func(n uint64) OrderedSlot { return OrderedSlot{Authority: Hash{byte(r.IntN(8) / 7)}, Serial: n} }
	taken, refused := [3]int{}, [3]int{}
	for range 200000 {
		graph := map[NormalRef]NormalRecord{}
		ref := SelectedRef{Slot: slot(1 + r.Uint64N(6)), Certificate: NormalRef{Stream: streams[r.IntN(2)], Sequence: 1 + r.Uint64N(6), Kind: NormalSelectionKind}}
		switch r.IntN(4) {
		case 0:
			graph[ref.Certificate] = NormalRecord{Payload: SlotSelection{Slot: ref.Slot}}
		case 1:
			graph[ref.Certificate] = NormalRecord{Payload: SlotSelection{Slot: slot(1 + r.Uint64N(6))}}
		case 2:
			graph[ref.Certificate] = NormalRecord{Payload: OriginChoice{}}
		}
		from := &txnBelow{cut: SelectedRef{Slot: OrderedSlot{Serial: 1 + r.Uint64N(6)}, Certificate: ref.Certificate}, through: map[OriginStream]uint64{streams[0]: r.Uint64N(7)}}
		if r.IntN(3) == 0 {
			from.cut = ref
		} else {
			from.cut.Certificate.Sequence++
		}
		base := GraphBase{streams[r.IntN(2)]: r.Uint64N(7)}
		// What names it: a predecessor of a certificate, a result, a list of a frontier, the recovery.
		for _, value := range []any{SlotSelection{Predecessor: &ref}, NormalResult{Selected: ref}, NormalRecovery{Selected: &ref}, []SelectedRef{ref}} {
			for i, x := range []struct{ got, want error }{
				{verifyNormalTypedReferences(value, graph, from, nil), merge80Start(ref, graph, from)},
				{verifyNormalTypedReferences(value, graph, nil, base), merge80Floor(ref, graph, base)},
				{verifyNormalTypedReferences(value, graph, nil, nil), merge80Start(ref, graph, nil)},
			} {
				if (x.got == nil) != (x.want == nil) {
					t.Fatalf("%d, %T: %v, the parent: %v", i, value, x.got, x.want)
				}
				if x.got == nil {
					taken[i]++
				} else {
					refused[i]++
				}
			}
			// Both at once has no caller. The start then decides first, so a base takes nothing
			// that the start refuses.
			if both := verifyNormalTypedReferences(value, graph, from, base); from.has(ref.Certificate) && (both == nil) != (from.selected(ref) == nil) {
				t.Fatalf("%T: a base outvotes the start", value)
			}
		}
	}
	for i := range taken {
		if taken[i] == 0 || refused[i] == 0 {
			t.Fatal(taken, refused)
		}
	}
}

// A nil base covers position 0, which no frame has: no reference to it is ever read.
func TestReviewMerge80NoReferenceToPositionZero(t *testing.T) {
	id := UUID{0x44, 6: 0x40, 8: 0x80}
	ref := NormalRef{Stream: OriginStream{Cluster: id, Volume: id, Generation: id, Configuration: id, Epoch: 1, Origin: id, Journal: id},
		Sequence: 1, Creator: Launch{Node: id, Incarnation: id}, Kind: NormalSelectionKind, SHA256: Hash{1}}
	if _, err := EncodeNormalRef(ref); err != nil {
		t.Fatal(err)
	}
	if ref.Sequence = 0; !(GraphBase)(nil).below(ref) {
		t.Fatal("a nil base covers nothing: this test is not needed")
	}
	if _, err := EncodeNormalRef(ref); err == nil {
		t.Fatal("encoded")
	}
}
