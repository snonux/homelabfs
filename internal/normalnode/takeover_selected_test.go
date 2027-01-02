package normalnode

// Which certificate the promise of a takeover names (task ad5, T12).

import (
	"context"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// certificate is frame n of a journal of A: the selection of a slot.
func (u *unopened) certificate(s record.OriginStream, n, slot uint64) (raw []byte, ref record.NormalRef) {
	u.t.Helper()
	at := func(sequence uint64, kind uint16) record.NormalRef {
		return record.NormalRef{Stream: s, Sequence: sequence, Creator: u.auth.Sequencer, Kind: kind, SHA256: record.Hash{byte(sequence)}}
	}
	grant, choice, acceptance := at(1, record.NormalGrantKind), at(2, record.NormalChoiceKind), at(3, record.NormalAcceptanceKind)
	slotted := record.OrderedSlot{Authority: u.hash(), Sequencer: u.auth.Sequencer, Serial: slot}
	before := &record.SelectedRef{Slot: slotted, Certificate: at(4, record.NormalSelectionKind)}
	before.Slot.Serial--
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: n, Operation: id(42), Creator: u.auth.Sequencer,
		Payload: record.SlotSelection{Grant: grant, Slot: slotted, Predecessor: before, Outcome: 1, Choice: choice, Acceptance: acceptance, Volumes: []record.UUID{id(13)}}})
	u.must(err)
	ref, err = record.NormalReference(raw)
	u.must(err)
	return raw, ref
}

// A node that opened no journal finds the certificate of the highest slot in its copies of A, whatever comes behind it, and in
// whichever journal of A it is. A copy that is damaged, or an install meanwhile, is an error and never "none".
func TestTheSelectedSlotOfAnUnopenedNode(t *testing.T) {
	u := newUnopened(t)
	selected := func(ctx context.Context) (record.NormalRef, bool, error) {
		return u.n.TakeoverSelected(ctx, u.auth, id(13), u.auth.Sequencer.Node)
	}
	if ref, ok, err := selected(t.Context()); ok || err != nil {
		t.Fatalf("a copy with no certificate: %+v, %v", ref, err)
	}
	five, _ := u.certificate(u.a, 5, 7)
	six, want := u.certificate(u.a, 6, 8)
	u.write(u.at(u.a, 5), five)
	u.write(u.at(u.a, 6), six)
	u.write(u.at(u.a, 7), ownFrameOf(t, u.a, 7, u.auth.Sequencer))
	other := u.a
	other.Journal = id(65)
	first, _ := u.certificate(other, 1, 3)
	u.write(u.at(other, 1), first)
	if ref, ok, err := selected(t.Context()); !ok || err != nil || ref != want {
		t.Fatalf("%+v, %v, %v, want %+v", ref, ok, err, want)
	}
	if _, _, err := u.n.TakeoverSelected(t.Context(), u.auth, id(14), u.auth.Sequencer.Node); err == nil {
		t.Error("another volume")
	}
	u.c.beginning = true
	if _, _, err := selected(t.Context()); err == nil {
		t.Error("a round begins, and the copies are not open")
	}
	u.c.beginning = false
	u.flip(u.at(u.a, 6))
	if ref, ok, err := selected(t.Context()); err == nil {
		t.Errorf("a damaged copy gives %+v, %v", ref, ok)
	}
	u.must(os.WriteFile(u.at(u.a, 6), six, 0o600))
	if _, ok, err := selected(t.Context()); !ok || err != nil {
		t.Error(ok, err)
	}
}
