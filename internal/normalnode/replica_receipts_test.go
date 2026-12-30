package normalnode

import (
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// B's receipts for a write of A's own are in no journal. B rebuilds that
// write from the ones in its RAM, both while its role holds the slot and
// after it let the slot go.
func TestReplicaSuffixTakesBsReceiptsFromItsRAM(t *testing.T) {
	w := newReleasedWorld(t, 6811)
	view := w.closure().view
	state, err := view.CheckpointState(t.Context(), *view.Frontiers().Visible)
	if err != nil {
		t.Fatal(err)
	}
	before := state.Versions[0].Images[0].Image
	if s := w.asks("own").status(); !effect(s) {
		t.Fatalf("the write: %+v", s)
	}
	if n := len(w.nodes[roleB].r.receiptsGiven(w.nodes[roleB].r.hash)); n != 3 {
		t.Fatalf("B gave %d receipts, want 3", n)
	}
	t.Run("held", func(t *testing.T) { w.suffixFromB(t, before) })
	if held, receipts := w.release(); held != 0 || receipts != 1 {
		t.Fatalf("B holds %d slots and %d receipts behind the release", held, receipts)
	}
	t.Run("released", func(t *testing.T) { w.suffixFromB(t, before) })
}

// historyOfB is what B holds, over A's journals, and A's newest claim, an own write.
func (w *releasedWorld) historyOfB(t *testing.T) (*replicaHistory, logicalview.Claim) {
	t.Helper()
	cl := w.closure()
	state, err := cl.view.CheckpointState(t.Context(), *cl.view.Frontiers().Visible)
	if err != nil {
		t.Fatal(err)
	}
	claims := bySlot(state.Claims)
	want := claims[len(claims)-1]
	if want.Stage.OriginLaunch != w.authority.Sequencer || want.Stage.Recipient != w.authority.OwnerPartner {
		t.Fatal("wanted a write of A's own, with B's receipts")
	}
	b := w.nodes[roleB].r
	h, err := newReplicaHistory(t.Context(), func(s record.OriginStream) (*segment.OriginSource, error) {
		j, err := w.nodes[roleA].r.roles.cfg.Journals.(*SharedJournals).Journal(t.Context(), s)
		if err != nil {
			return nil, err
		}
		return j.OriginSource, nil
	}, nil, b.receiptsGiven(b.hash))
	if err != nil {
		t.Fatal(err)
	}
	return h, want
}

// suffixFromB rebuilds A's newest slot, an own write, over the one before it.
func (w *releasedWorld) suffixFromB(t *testing.T, before storage.Image) {
	h, want := w.historyOfB(t)
	suffix, err := fsservice.ReplicaSuffix(*want.Stage.Previous, want.Evidence.Selected, 1, h)
	if err != nil {
		t.Fatal(err)
	}
	got, err := suffix.Next(t.Context(), 0, before)
	if err != nil {
		t.Fatal(err, h.failed)
	}
	if !reflect.DeepEqual(got.Evidence.Acceptances, want.Evidence.Acceptances) || string(got.Evidence.Result) != string(want.Evidence.Result) || !reflect.DeepEqual(got.Stage.Operations, want.Stage.Operations) {
		t.Fatalf("the claim differs from A's:\n%+v\n%+v", got, want)
	}
	check, err := fsservice.CheckReplicaPublications(record.ClosureCheckpoint{Cut: *want.Stage.Previous, IssuedThrough: want.Stage.Previous.Slot.Serial}, nil, w.authority, h)
	if err != nil {
		t.Fatal(err)
	}
	if err := check(t.Context(), before, got); err != nil {
		t.Fatal(err)
	}
}

// withoutFrame does not hold the frame ref, or holds other bytes for it.
type withoutFrame struct {
	*replicaHistory
	ref   record.NormalRef
	other []byte
}

func (h withoutFrame) Frame(ref record.NormalRef) ([]byte, bool) {
	if ref == h.ref {
		return h.other, h.other != nil
	}
	return h.replicaHistory.Frame(ref)
}

// B's receipt for the fragment is only in the RAM of the B that gave it. Without
// it, as without the choice that names it, B cannot say that A's word is wrong.
func TestReplicaSuffixWithoutTheReceiptOfTheFragment(t *testing.T) {
	w := newReleasedWorld(t, 6812)
	view := w.closure().view
	state, err := view.CheckpointState(t.Context(), *view.Frontiers().Visible)
	if err != nil {
		t.Fatal(err)
	}
	before := state.Versions[0].Images[0].Image
	if s := w.asks("own").status(); !effect(s) {
		t.Fatalf("the write: %+v", s)
	}
	h, want := w.historyOfB(t)
	proof, err := record.DecodeNormal(want.Evidence.Proof)
	if err != nil {
		t.Fatal(err)
	}
	choice := proof.Payload.(record.SlotSelection).Choice
	raw, ok := h.Frame(choice)
	if !ok {
		t.Fatal("no choice")
	}
	f, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	prepared := *f.Payload.(record.OriginChoice).Prepared
	for name, test := range map[string]struct {
		h    withoutFrame
		want error
	}{
		"no receipt":      {withoutFrame{h, prepared, nil}, fsapi.Unavailable},
		"no choice":       {withoutFrame{h, choice, nil}, fsapi.Unavailable},
		"another receipt": {withoutFrame{h, prepared, raw}, fsapi.Stale},
	} {
		t.Run(name, func(t *testing.T) {
			check, err := fsservice.CheckReplicaPublications(record.ClosureCheckpoint{Cut: *want.Stage.Previous, IssuedThrough: want.Stage.Previous.Slot.Serial}, nil, w.authority, test.h)
			if err != nil {
				t.Fatal(err)
			}
			if err := check(t.Context(), before, want); !errors.Is(err, test.want) {
				t.Fatal(err)
			}
		})
	}
}

// The certificate names a choice that is not the frame which B holds in that place. That is a
// contradiction. Behind the end of the journal B holds nothing, and cannot say so.
func TestAnotherChoiceInAHeldPlaceIsStale(t *testing.T) {
	w := newReleasedWorld(t, 6813)
	if s := w.asks("own").status(); !effect(s) {
		t.Fatalf("the write: %+v", s)
	}
	h, want := w.historyOfB(t)
	for name, test := range map[string]struct {
		change func(*record.NormalRef)
		want   error
	}{
		"another frame":  {func(ref *record.NormalRef) { ref.SHA256[0] ^= 1 }, fsapi.Stale},
		"behind the end": {func(ref *record.NormalRef) { ref.Sequence += 1000 }, fsapi.Unavailable},
	} {
		t.Run(name, func(t *testing.T) {
			proof, err := record.DecodeNormal(want.Evidence.Proof)
			if err != nil {
				t.Fatal(err)
			}
			p := proof.Payload.(record.SlotSelection)
			test.change(&p.Choice)
			proof.Payload = p
			forged, e := want, *want.Evidence
			forged.Evidence = &e
			if e.Proof, err = record.EncodeNormal(proof); err != nil {
				t.Fatal(err)
			}
			if e.Selected.Certificate, err = record.NormalReference(e.Proof); err != nil {
				t.Fatal(err)
			}
			check, err := fsservice.CheckReplicaPublications(record.ClosureCheckpoint{Cut: *want.Stage.Previous, IssuedThrough: want.Stage.Previous.Slot.Serial}, nil, w.authority, h)
			if err != nil {
				t.Fatal(err)
			}
			if err := check(t.Context(), storage.Image{}, forged); !errors.Is(err, test.want) {
				t.Fatal(err)
			}
		})
	}
	receipt := want.Evidence.Acceptances[1] // only in B's RAM
	if h.HoldsOther(receipt) {
		t.Fatal("the receipt itself is another one")
	}
	if receipt.SHA256[0] ^= 1; !h.HoldsOther(receipt) {
		t.Fatal("another receipt in a held place")
	}
	if receipt.Sequence += 1000; h.HoldsOther(receipt) {
		t.Fatal("no receipt is held there")
	}
}
