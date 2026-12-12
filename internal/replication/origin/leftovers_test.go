package origin

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// bFrame encodes a frame created by the owner partner B in B's own stream.
func (w *world) bFrame(op record.UUID, payload any) []byte {
	w.t.Helper()
	s := w.origin
	s.Origin, s.Journal = w.authority.OwnerPartner.Node, uid(0xb5)
	b, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: 1, Operation: op, Creator: w.authority.OwnerPartner, Payload: payload})
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

// B can never stand in for M=A on a remote-origin request: a PREPARED_ACCEPT
// B creates names B as recipient (the codec binds creator to recipient), and
// it neither leads to COMMIT nor writes a frame.
func TestOwnerPartnerCannotStandInForM(t *testing.T) {
	w := newWorld(t)
	grant, _ := w.staged(0xad, 1)
	asB := record.MemoryAcceptance{Grant: grant, Slot: w.slot(1), Origin: w.origin, Recipient: w.authority.OwnerPartner, Phase: 1, Target: grant, Dependencies: []record.NormalRef{grant}}
	if err := w.o.HandleAcceptance(ctx, w.bFrame(uid(0xad), asB)); !errors.Is(err, ErrRefused) {
		t.Fatalf("PREPARED_ACCEPT from B: %v", err)
	}
	if n := len(w.source.kinds(t)); n != 1 {
		t.Fatalf("B's acceptance caused %d frames", n)
	}
	if st, _ := w.o.Status(uid(0xad)); st.State != Staged {
		t.Fatalf("state %v", st.State)
	}
}

// A grant from another launch of A is refused before staging. The codec
// binds a grant's creator to its authority's sequencer, so such a grant
// carries a different authority than the installed one.
func TestGrantFromAnotherLaunchOfAIsRefused(t *testing.T) {
	w := newWorld(t)
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	good, _ := w.grant(0xad, 1, nil)
	r, err := record.DecodeNormal(good)
	if err != nil {
		t.Fatal(err)
	}
	stale := record.Launch{Node: w.authority.Sequencer.Node, Incarnation: uid(0x56)}
	g := r.Payload.(record.NormalGrant)
	g.Authority.Sequencer, g.Slot.Sequencer, g.Recipient = stale, stale, stale
	if g.Slot.Authority, err = record.NormalAuthorityHash(g.Authority); err != nil {
		t.Fatal(err)
	}
	r.Creator, r.Payload = stale, g
	frame, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.o.HandleGrant(ctx, frame); !errors.Is(err, ErrRefused) {
		t.Fatalf("grant from another launch of A: %v", err)
	}
	if n := len(w.source.kinds(t)); n != 0 {
		t.Fatalf("refused grant wrote %d frames", n)
	}
}

// CHOICE and RESULT acceptances must target O's own durable choice and result.
func TestAcceptancesMustTargetOwnChoiceAndResult(t *testing.T) {
	w := newWorld(t)
	grant, _ := w.staged(0xad, 1)
	prepared, _ := w.accept(0xad, 1, grant, 1, grant, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); err != nil {
		t.Fatal(err)
	}
	_, choice := w.source.last(t)
	otherChoice := choice
	otherChoice.SHA256[0] ^= 1
	wrong, _ := w.accept(0xad, 1, grant, 2, otherChoice, choice.Sequence)
	if err := w.o.HandleAcceptance(ctx, wrong); !errors.Is(err, ErrRefused) {
		t.Fatalf("CHOICE acceptance for another choice: %v", err)
	}
	accepted, acceptedRef := w.accept(0xad, 1, grant, 2, choice, choice.Sequence)
	if err := w.o.HandleAcceptance(ctx, accepted); err != nil {
		t.Fatal(err)
	}
	sel, _ := w.selection(0xad, 1, grant, choice, acceptedRef, 1)
	if err := w.o.HandleSelection(ctx, sel); err != nil {
		t.Fatal(err)
	}
	_, result := w.source.last(t)
	otherResult := result
	otherResult.SHA256[0] ^= 1
	wrongResult, _ := w.accept(0xad, 1, grant, 3, otherResult, result.Sequence)
	if err := w.o.HandleAcceptance(ctx, wrongResult); !errors.Is(err, ErrRefused) {
		t.Fatalf("RESULT acceptance for another result: %v", err)
	}
}

// A selection must name O's own CHOICE acceptance and the grant's
// predecessor.
func TestSelectionBindsAcceptanceAndPredecessor(t *testing.T) {
	w := newWorld(t)
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	cert := func(seq uint64) record.SelectedRef {
		return record.SelectedRef{Slot: w.slot(1), Certificate: record.NormalRef{Stream: w.aStream, Sequence: seq, Creator: w.authority.Sequencer, Kind: record.NormalSelectionKind}}
	}
	predecessor := cert(90)
	frame, grant := w.grant(0xad, 2, func(g *record.NormalGrant) {
		g.Predecessor = &predecessor
		g.Cuts = []record.NormalCut{{Volume: w.origin.Volume, Selected: predecessor}}
	})
	if err := w.o.HandleGrant(ctx, frame); err != nil {
		t.Fatal(err)
	}
	prepared, _ := w.accept(0xad, 2, grant, 1, grant, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); err != nil {
		t.Fatal(err)
	}
	_, choice := w.source.last(t)
	accepted, acceptedRef := w.accept(0xad, 2, grant, 2, choice, choice.Sequence)
	if err := w.o.HandleAcceptance(ctx, accepted); err != nil {
		t.Fatal(err)
	}
	_, otherAcceptance := w.accept(0xad, 2, grant, 2, choice, choice.Sequence)
	selection := func(acceptance record.NormalRef, p record.SelectedRef) []byte {
		b, _ := w.aFrame(uid(0xad), record.SlotSelection{Grant: grant, Slot: w.slot(2), Predecessor: &p, Outcome: 1, Choice: choice, Acceptance: acceptance, Volumes: []record.UUID{w.origin.Volume}})
		return b
	}
	if err := w.o.HandleSelection(ctx, selection(otherAcceptance, predecessor)); !errors.Is(err, ErrRefused) {
		t.Fatalf("selection naming another CHOICE acceptance: %v", err)
	}
	if err := w.o.HandleSelection(ctx, selection(acceptedRef, cert(91))); !errors.Is(err, ErrRefused) {
		t.Fatalf("selection with another predecessor: %v", err)
	}
	if n := len(w.source.kinds(t)); n != 2 {
		t.Fatalf("refused selections wrote %d frames", n-2)
	}
	if err := w.o.HandleSelection(ctx, selection(acceptedRef, predecessor)); err != nil {
		t.Fatal(err)
	}
}
