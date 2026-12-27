package normalnode

import (
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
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

// suffixFromB rebuilds A's newest slot, an own write, over the one before it.
func (w *releasedWorld) suffixFromB(t *testing.T, before storage.Image) {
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
	check, err := fsservice.CheckReplicaPublications(record.ClosureCheckpoint{Cut: *want.Stage.Previous, IssuedThrough: want.Stage.Previous.Slot.Serial}, w.authority, h)
	if err != nil {
		t.Fatal(err)
	}
	if err := check(t.Context(), before, got); err != nil {
		t.Fatal(err)
	}
}
