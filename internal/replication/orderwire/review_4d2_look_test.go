package orderwire

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Review of r15 slice 4d-2 (the wire of the one order): the book.

var lookD = record.Launch{Node: id(4), Incarnation: id(14)} // another origin, whose memory is A too

// Attack 3 and 7: a frame for a slot is kept whoever sent it. The Authorizer lets every
// origin send a choice or a result to its memory A; it does not know the slots. (A
// fragment is safe: the codec ties its creator to the grant's origin.) So a node D that
// has a session with A can put a result of its own into the slot of an operation of A's,
// whose memory is B, where A's own result lay. D loses its session for it, for A's engine
// refuses the message. But the frame stays, and B's acceptance of the result is handed
// to A's engine with D's frame beside it. The engine refuses that as well, and then the
// session of B ends, which did nothing wrong; the same on the next session, until A
// happens to send its result again.
//
// RED on purpose (finding W2 of REVIEW-r15-4d2-look.md).
func TestLook4d2TheBookTakesAFrameOfASlotFromAnyPeer(t *testing.T) {
	k := &book{}
	raw, _, _, _ := phase(t, 1)
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	session := r.Payload.(record.TxnSession)
	session.Header.Origin, session.Header.OriginLaunch, session.Header.Recipient = stream(1, 35), a, b
	grant, ref := encode(t, a, 2, session)
	slot := session.Header.Slot
	if _, err := k.out(origintxn.Message{Kind: origintxn.MsgGrant, From: a, To: b, Grant: ref, Frames: [][]byte{grant}, Memory: true}); err != nil {
		t.Fatal(err)
	}
	selected := record.SelectedRef{Slot: slot, Certificate: record.NormalRef{Stream: stream(1, 31), Sequence: 3, Creator: a, Kind: record.NormalSelectionKind, SHA256: record.Hash{1}}}
	result := func(creator record.Launch, journal byte) ([]byte, record.NormalRef) {
		t.Helper()
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream(creator.Node[0], journal), Sequence: 7, Operation: id(40), Creator: creator,
			Payload: record.NormalResult{Grant: ref, Selected: selected, Value: session.Header.NoEffectResult}})
		if err != nil {
			t.Fatal(err)
		}
		at, err := record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		return raw, at
	}
	own, at := result(a, 35)
	if _, err := k.out(origintxn.Message{Kind: origintxn.MsgResult, From: a, To: b, Grant: ref, Frames: [][]byte{own, []byte("A's selection")}}); err != nil {
		t.Fatal(err)
	}
	forged, _ := result(lookD, 36)
	m, err := k.in(a, lookD, forged)
	t.Logf("D's result for A's slot: a message for the engine %v, error %v", m != nil, err)
	accept, _ := encode(t, b, 5, record.MemoryAcceptance{Grant: ref, Slot: slot, Origin: session.Header.Origin, Recipient: b, Phase: 3, Target: at, DurableThrough: at.Sequence, Dependencies: []record.NormalRef{at}})
	m, err = k.in(a, b, accept)
	if err != nil || m == nil || m.Kind != origintxn.MsgResultAccept {
		t.Fatalf("B's acceptance: %+v, %v", m, err)
	}
	if !bytes.Equal(m.Frames[0], own) {
		t.Errorf("B's acceptance of A's result goes to A's engine beside the result that D sent")
	}
}

// Attack 3: the newest four. Slots are opened one behind the other, so the frames of the
// fifth before the newest are not needed any more. What if A's grant for an older slot
// comes again (a repeat that lay in a queue)? It must not push out a newer one.
func TestLook4d2AnOldGrantAgainPushesNothingOut(t *testing.T) {
	k := &book{}
	for serial := uint64(2); serial <= maxSlots+1; serial++ {
		raw, _, _, _ := phase(t, serial)
		if m, err := k.in(c, a, raw); err != nil || m == nil || m.Kind != origintxn.MsgGrant {
			t.Fatalf("%+v, %v", m, err)
		}
	}
	old, fragment, choice, ref := phase(t, 1)
	m, err := k.in(c, a, old)
	if err != nil || m == nil {
		t.Fatalf("%+v, %v", m, err)
	}
	if len(k.slots) != maxSlots || k.slots[ref] != nil {
		t.Fatalf("the old grant is in the book, or one too many: %d", len(k.slots))
	}
	for serial := uint64(2); serial <= maxSlots+1; serial++ {
		if _, _, _, r := phase(t, serial); k.slots[r] == nil {
			t.Fatalf("slot %d was pushed out", serial)
		}
	}
	// The engine got that grant all the same and answers; the book has no slot for the
	// answer. That is an error for the sender, each time, and nothing is sent.
	if _, err := k.out(origintxn.Message{Kind: origintxn.MsgChoice, From: c, To: a, Grant: ref, Frames: [][]byte{fragment, choice}}); !errors.Is(err, origintxn.ErrUnknown) {
		t.Fatalf("the answer to an old grant: %v", err)
	}
}

// Attack 7: what a peer can make the book hold. Frames of one slot come again and again,
// each one different; the book keeps one of each kind.
func TestLook4d2TheBookHoldsOneFrameOfAKind(t *testing.T) {
	k := &book{}
	grant, _, _, ref := phase(t, 1)
	if _, err := k.out(origintxn.Message{Kind: origintxn.MsgGrant, From: a, To: c, Grant: ref, Frames: [][]byte{grant}}); err != nil {
		t.Fatal(err)
	}
	for n := uint64(0); n < 1000; n++ {
		f, _ := encode(t, c, 100+n, record.OriginFragment{GrantBytes: grant})
		if _, err := k.in(a, c, f); err != nil {
			t.Fatal(err)
		}
	}
	if len(k.slots) != 1 {
		t.Fatalf("%d slots", len(k.slots))
	}
	s := k.slots[ref]
	if s.prepared != nil || s.choice != nil || s.selection != nil || s.result != nil || s.fragment == nil {
		t.Fatalf("%+v", s)
	}
}
