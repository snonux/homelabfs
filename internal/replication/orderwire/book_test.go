package orderwire

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

func id(n byte) fsapi.UUID { return fsapi.UUID{n, 6: 0x40, 8: 0x80, 15: n} }

var (
	a = record.Launch{Node: id(1), Incarnation: id(11)}
	b = record.Launch{Node: id(2), Incarnation: id(12)}
	c = record.Launch{Node: id(3), Incarnation: id(13)}
)

func stream(node, journal byte) record.OriginStream {
	return record.OriginStream{Cluster: id(20), Volume: id(21), Generation: id(22), Configuration: id(23), Epoch: 1, Origin: id(node), Journal: id(journal)}
}

func encode(t *testing.T, creator record.Launch, sequence uint64, payload any) ([]byte, record.NormalRef) {
	t.Helper()
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream(creator.Node[0], creator.Node[0]+30), Sequence: sequence, Operation: id(40), Creator: creator, Payload: payload})
	if err != nil {
		t.Fatalf("%T: %v", payload, err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return raw, ref
}

// phase is A's phase grant to C at a serial, and C's fragment and declining choice.
func phase(t *testing.T, serial uint64) (grant, fragment, choice []byte, ref record.NormalRef) {
	t.Helper()
	ids := []fsapi.UUID{a.Node, b.Node, c.Node}
	authority := record.NormalAuthority{Cluster: id(20), Registry: id(50), RegistryRevision: 1, RecoveryGeneration: id(51), Closure: id(52), ManifestVersion: 1, Admitted: ids,
		Volumes: []record.NormalVolume{{Volume: id(21), Generation: id(22), Configuration: id(23), Epoch: 1, Replicas: ids}}, Sequencer: a, OwnerPartner: b, FenceLineage: []record.Hash{{1}}}
	hash, err := record.NormalAuthorityHash(authority)
	if err != nil {
		t.Fatal(err)
	}
	slot := record.OrderedSlot{Authority: hash, Sequencer: a, Serial: serial}
	h := record.TxnSlot{Authority: authority, Slot: slot, Baseline: sha256.Sum256([]byte("baseline")), Origin: stream(3, 33), OriginLaunch: c, Recipient: a, NoEffectResult: record.GrantResult{Code: 1}}
	if serial > 1 {
		before := record.OrderedSlot{Authority: hash, Sequencer: a, Serial: serial - 1}
		h.Predecessor = &record.SelectedRef{Slot: before, Certificate: record.NormalRef{Stream: stream(1, 31), Sequence: 2*serial - 1, Creator: a, Kind: record.NormalSelectionKind, SHA256: record.Hash{byte(serial)}}}
	}
	grant, ref = encode(t, a, 2*serial, record.TxnSession{Header: h, Principal: record.Principal{Realm: id(60), Subject: "u"}, Anchor: id(21), Nonce: id(61), State: record.TxnSessionOpen})
	fragment, first := encode(t, c, 2*serial, record.OriginFragment{GrantBytes: grant})
	choice, _ = encode(t, c, 2*serial+1, record.OriginChoice{Grant: ref, Slot: slot, Choice: 2, Fragment: []record.NormalRef{first}})
	return grant, fragment, choice, ref
}

// The book puts a choice together from its two frames, keeps the newest slots only, lets
// the late frames of the others pass, and refuses what never had a grant or lacks a frame.
func TestBook(t *testing.T) {
	k := &book{}
	in := func(raw []byte) *origintxn.Message {
		t.Helper()
		m, err := k.in(a, c, raw)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	for serial := uint64(1); serial <= maxSlots+1; serial++ {
		raw, _, _, ref := phase(t, serial)
		if _, err := k.out(origintxn.Message{Kind: origintxn.MsgGrant, From: a, To: c, Grant: ref, Frames: [][]byte{raw}}); err != nil {
			t.Fatal(err)
		}
	}
	if len(k.slots) != maxSlots {
		t.Fatalf("%d slots", len(k.slots))
	}
	_, fragment, choice, ref := phase(t, maxSlots+1)
	if _, err := k.in(a, c, choice); !errors.Is(err, origintxn.ErrBinding) {
		t.Fatalf("a choice without its fragment: %v", err)
	}
	wire := bytes.Clone(fragment)
	if m := in(wire); m != nil {
		t.Fatalf("a fragment alone: %+v", m)
	}
	clear(wire) // the connection uses its buffer again
	m := in(choice)
	if m == nil || m.Kind != origintxn.MsgChoice || m.Grant != ref || m.From != c || m.To != a || m.Through != 2*(maxSlots+1)+1 ||
		len(m.Frames) != 2 || !bytes.Equal(m.Frames[0], fragment) || !bytes.Equal(m.Frames[1], choice) {
		t.Fatalf("%+v", m)
	}
	_, fragment, choice, _ = phase(t, 1)
	if in(fragment) != nil || in(choice) != nil {
		t.Fatal("a late frame made a message")
	}
	_, _, choice, _ = phase(t, maxSlots+2)
	if _, err := k.in(a, c, choice); !errors.Is(err, origintxn.ErrUnknown) {
		t.Fatalf("a choice for no grant: %v", err)
	}
}
