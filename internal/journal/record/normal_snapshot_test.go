package record

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func snapStream(origin byte) OriginStream {
	return OriginStream{Cluster: fixtureUUID(0xc1), Volume: fixtureUUID(0xf1), Generation: fixtureUUID(0x22), Configuration: fixtureUUID(0x33), Epoch: 1, Origin: fixtureUUID(origin), Journal: fixtureUUID(origin + 1)}
}

func snapRef(seq uint64, kind uint16) NormalRef {
	return NormalRef{Stream: snapStream(0x0a), Sequence: seq, Creator: Launch{fixtureUUID(0x0a), fixtureUUID(0x4a)}, Kind: kind, SHA256: Hash{byte(seq), byte(kind)}}
}

func snapRecord(seq uint64, payload any) NormalRecord {
	return NormalRecord{Stream: snapStream(0x0a), Sequence: seq, Operation: fixtureUUID(0x5e), Creator: Launch{fixtureUUID(0x0a), fixtureUUID(0x4a)}, Payload: payload}
}

func snapBarrier(phase SnapshotPhase) SnapshotBarrier {
	b := SnapshotBarrier{Closure: fixtureUUID(0xc2), Set: fixtureUUID(0x5e), Phase: phase, Request: Hash{1}, Allowlist: Hash{2}, Plan: Hash{3}, Authority: Hash{4}, GateMS: 1, CutMS: 1, HoldMS: 1}
	previous, checkpoint := snapRef(5, NormalSnapshotBarrierKind), Hash{5}
	if phase != SnapshotRequested {
		b.Previous = &previous
	}
	switch phase {
	case SnapshotCutTaken:
		cert := snapRef(3, NormalSelectionKind)
		b.Checkpoint = &checkpoint
		b.Cuts = []NormalCut{{Volume: fixtureUUID(0xf1), Selected: SelectedRef{Slot: OrderedSlot{Authority: Hash{4}, Sequencer: cert.Creator, Serial: 1}, Certificate: cert}}}
		b.Floors = []SnapshotFloor{{Stream: snapStream(0x0a), Floor: 1}, {Stream: snapStream(0x0c), Floor: 2}}
	case SnapshotReleased:
		b.Acks = []NormalRef{snapRef(6, NormalSnapshotHoldAckKind), snapRef(7, NormalSnapshotHoldAckKind)}
	case SnapshotAborted:
		b.Reason = 1
	}
	return b
}

func snapAck() SnapshotHoldAck {
	return SnapshotHoldAck{Closure: fixtureUUID(0xc2), Set: fixtureUUID(0x5e), Node: fixtureUUID(0x0b), Barrier: snapRef(5, NormalSnapshotBarrierKind), Dataset: "p/d", DatasetGUID: 1,
		Snapshot: "p/d@t", SnapshotGUID: 2, CreateTXG: 3, HoldTag: "t", Holder: "h", Children: []SnapshotChild{{Dataset: "p/d/aa", DatasetGUID: 4, SnapshotGUID: 5}, {Dataset: "p/d/b", DatasetGUID: 6, SnapshotGUID: 7}}, Entry: Hash{9}}
}

func snapDiscard() BackupRelease {
	approval := Hash{7}
	return BackupRelease{Closure: fixtureUUID(0xc2), Set: fixtureUUID(0x5e), Mode: ReleaseDiscard, Barrier: snapRef(8, NormalSnapshotBarrierKind), Released: []SnapshotFloor{{Stream: snapStream(0x0a), Floor: 1}}, Approval: &approval}
}

// Kinds 24 to 26 are HFSNREC 3.4 kinds: the envelope, the refs and the
// decoder know exactly them of the or3 range, and an older minor is refused.
func TestSnapshotKindsRoundtrip(t *testing.T) {
	for kind := uint16(20); kind <= 27; kind++ {
		if KnownNormalKind(kind) != (kind >= 24 && kind <= 26) {
			t.Fatalf("kind %d known: %v", kind, KnownNormalKind(kind))
		}
	}
	for _, p := range []any{snapBarrier(SnapshotRequested), snapBarrier(SnapshotCutTaken), snapBarrier(SnapshotReleased), snapBarrier(SnapshotAborted), snapAck(), snapDiscard()} {
		b, err := EncodeNormal(snapRecord(9, p))
		if err != nil {
			t.Fatalf("%T: %v", p, err)
		}
		if minor, kind := binary.BigEndian.Uint16(b[10:]), binary.BigEndian.Uint16(b[12:]); minor != 4 || kind < 24 || kind > 26 {
			t.Fatalf("%T: envelope 3.%d kind %d", p, minor, kind)
		}
		r, err := DecodeNormal(b)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := EncodeNormal(r); err != nil || !bytes.Equal(again, b) {
			t.Fatalf("%T: re-encoded differently: %v", p, err)
		}
		ref, err := NormalReference(b)
		if err != nil {
			t.Fatal(err)
		}
		if raw, err := EncodeNormalRef(ref); err != nil {
			t.Fatal(err)
		} else if back, err := DecodeNormalRef(raw); err != nil || back != ref {
			t.Fatalf("ref: %v", err)
		}
		for _, minor := range []uint16{0, 1, 2, 3} {
			_, err := DecodeNormal(withMinor(b, minor))
			requireError(t, err, Unsupported)
		}
	}
}

// The payload bytes are those of the codec that preceded the registration:
// its golden vectors, in internal/snapshot/testdata, decode and re-encode
// unchanged.
func TestSnapshotPayloadsKeepTheirBytes(t *testing.T) {
	for name, kind := range map[string]uint16{"barrier_requested": 24, "barrier_cut": 24, "barrier_released": 24, "barrier_aborted": 24, "hold_ack": 25,
		"release_replace": 26, "release_discard": 26, "release_retire": 26} {
		text, err := os.ReadFile(filepath.Join("..", "..", "snapshot", "testdata", name+".hex"))
		if err != nil {
			t.Fatal(err)
		}
		want, err := hex.DecodeString(strings.TrimSpace(string(text)))
		if err != nil {
			t.Fatal(err)
		}
		v, err := DecodeSnapshotPayload(kind, want)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, err := EncodeSnapshotPayload(v); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: re-encoded differently: %v", name, err)
		}
	}
	if _, err := DecodeSnapshotPayload(NormalSeal, nil); err == nil {
		t.Fatal("another kind decoded as a snapshot payload")
	}
	if _, err := EncodeSnapshotPayload(OriginSeal{}); err == nil {
		t.Fatal("another payload encoded as a snapshot payload")
	}
}

func TestSnapshotRecordsRefused(t *testing.T) {
	later := snapRef(9, NormalSnapshotBarrierKind)
	for name, r := range map[string]NormalRecord{
		"previous at its own position": snapRecord(9, func() any { b := snapBarrier(SnapshotAborted); b.Previous = &later; return b }()),
		"ack after its RELEASED":       snapRecord(7, snapBarrier(SnapshotReleased)),
		"ack before its CUT":           snapRecord(5, snapAck()),
		"release before its barrier":   snapRecord(8, snapDiscard()),
		"another operation":            func() NormalRecord { r := snapRecord(9, snapAck()); r.Operation = fixtureUUID(1); return r }(),
		"dataset with @":               snapRecord(9, func() any { a := snapAck(); a.Dataset, a.Snapshot = "p@d", "p@d@t"; return a }()),
		"children unsorted":            snapRecord(9, func() any { a := snapAck(); a.Children[0], a.Children[1] = a.Children[1], a.Children[0]; return a }()),
		"floor zero":                   snapRecord(9, func() any { b := snapBarrier(SnapshotCutTaken); b.Floors[0].Floor = 0; return b }()),
		"deadline above its cap":       snapRecord(9, func() any { b := snapBarrier(SnapshotRequested); b.HoldMS = 120_001; return b }()),
	} {
		if _, err := EncodeNormal(r); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	other := snapRecord(1, func() any { // a successor names a record of an earlier stream
		b := snapBarrier(SnapshotAborted)
		p := snapRef(900, NormalSnapshotBarrierKind)
		p.Stream.Journal = fixtureUUID(0x77)
		b.Previous = &p
		return b
	}())
	if _, err := EncodeNormal(other); err != nil {
		t.Fatalf("previous in an earlier stream: %v", err)
	}
}

// Control kinds 12 and 13 carry what their operation and state need and
// nothing else.
func TestSnapshotControlKinds(t *testing.T) {
	f := newControlFixture(t)
	nonce := fixtureUUID(0xe1)
	good := map[string]any{
		"fetch":  SnapshotAsk{Nonce: nonce, Op: SnapshotFetch, Index: 7},
		"store":  SnapshotAsk{Nonce: nonce, Op: SnapshotStore, Index: 1, Item: SnapshotItemRecord, Body: []byte("f")},
		"decide": SnapshotAsk{Nonce: nonce, Op: SnapshotDecide, Body: make([]byte, 983040)},
		"item":   SnapshotAnswer{Nonce: nonce, State: SnapshotOK, Count: 2, Item: SnapshotItemDecision, Body: []byte("p")},
		"end":    SnapshotAnswer{Nonce: nonce, State: SnapshotEnd, Count: 2},
		"lost":   SnapshotAnswer{Nonce: nonce, State: SnapshotLost, Count: 2},

		"decide a release":   SnapshotAsk{Nonce: nonce, Op: SnapshotDecideRelease, Body: []byte("r")},
		"store its decision": SnapshotAsk{Nonce: nonce, Op: SnapshotStore, Item: SnapshotItemReleaseDecision, Body: []byte("r")},
		"fetch its decision": SnapshotAnswer{Nonce: nonce, State: SnapshotOK, Count: 2, Item: SnapshotItemReleaseDecision, Body: []byte("r")},
	}
	for name, p := range good {
		b, err := EncodeControl(NormalControl{f.ao, p})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := uint16(12)
		if _, answer := p.(SnapshotAnswer); answer {
			want = 13
		}
		if got := binary.BigEndian.Uint16(b[12:]); got != want {
			t.Fatalf("%s: control kind %d", name, got)
		}
		c, err := DecodeControl(b)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := EncodeControl(c); err != nil || !bytes.Equal(again, b) {
			t.Fatalf("%s: re-encoded differently: %v", name, err)
		}
	}
	for name, p := range map[string]any{
		"fetch with a body":    SnapshotAsk{Nonce: nonce, Op: SnapshotFetch, Body: []byte("x")},
		"store without a body": SnapshotAsk{Nonce: nonce, Op: SnapshotStore, Item: SnapshotItemRecord},
		"store without a kind": SnapshotAsk{Nonce: nonce, Op: SnapshotStore, Body: []byte("x")},
		"decision too large":   SnapshotAsk{Nonce: nonce, Op: SnapshotDecide, Body: make([]byte, 983041)},
		"unknown operation":    SnapshotAsk{Nonce: nonce, Op: 5, Body: []byte("x")},
		"unknown item":         SnapshotAsk{Nonce: nonce, Op: SnapshotStore, Item: 4, Body: []byte("x")},
		"release without one":  SnapshotAsk{Nonce: nonce, Op: SnapshotDecideRelease},
		"release with an item": SnapshotAsk{Nonce: nonce, Op: SnapshotDecideRelease, Item: SnapshotItemReleaseDecision, Body: []byte("x")},
		"busy with an item":    SnapshotAnswer{Nonce: nonce, State: SnapshotBusy, Item: SnapshotItemRecord, Body: []byte("x")},
		"lost with an item":    SnapshotAnswer{Nonce: nonce, State: SnapshotLost, Item: SnapshotItemRecord, Body: []byte("x")},
		"unknown state":        SnapshotAnswer{Nonce: nonce, State: 5},
		"no nonce":             SnapshotAnswer{State: SnapshotOK},
	} {
		if _, err := EncodeControl(NormalControl{f.ao, p}); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
}

// The decision for a release names an epoch and a valid kind 26 payload, and
// has one encoding.
func TestSnapshotReleaseDecisionCodec(t *testing.T) {
	good := SnapshotReleaseDecision{Epoch: 7, Authority: Hash{1}, Release: snapDiscard()}
	b, err := EncodeSnapshotReleaseDecision(good)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeSnapshotReleaseDecision(b)
	if err != nil || got.Epoch != 7 || got.Authority != good.Authority || got.Release.Set != good.Release.Set || *got.Release.Approval != *good.Release.Approval {
		t.Fatalf("%+v %v", got, err)
	}
	if again, err := EncodeSnapshotReleaseDecision(got); err != nil || !bytes.Equal(again, b) {
		t.Fatalf("re-encoded differently: %v", err)
	}
	if _, err := DecodeSnapshotReleaseDecision(append(b, 0)); err == nil {
		t.Error("trailing bytes accepted")
	}
	for name, change := range map[string]func(*SnapshotReleaseDecision){
		"no epoch":    func(d *SnapshotReleaseDecision) { d.Epoch = 0 },
		"no approval": func(d *SnapshotReleaseDecision) { d.Release.Approval = nil },
		"no mode":     func(d *SnapshotReleaseDecision) { d.Release.Mode = 0 },
	} {
		d := good
		change(&d)
		if _, err := EncodeSnapshotReleaseDecision(d); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
}

// A decision names an epoch and a terminal payload, and has one encoding.
func TestSnapshotDecisionCodec(t *testing.T) {
	previous := NormalRef{Stream: OriginStream{Cluster: fixtureUUID(1), Volume: fixtureUUID(2), Generation: fixtureUUID(3), Configuration: fixtureUUID(4), Epoch: 1, Origin: fixtureUUID(5), Journal: fixtureUUID(6)},
		Sequence: 1, Creator: Launch{fixtureUUID(5), fixtureUUID(7)}, Kind: NormalSnapshotBarrierKind}
	good := SnapshotDecision{Epoch: 7, Authority: Hash{1}, End: SnapshotBarrier{Closure: fixtureUUID(8), Set: fixtureUUID(9), Phase: SnapshotAborted, Previous: &previous, GateMS: 1, CutMS: 1, HoldMS: 1, Reason: 4}}
	b, err := EncodeSnapshotDecision(good)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeSnapshotDecision(b)
	if err != nil || got.Epoch != 7 || got.End.Set != good.End.Set {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := DecodeSnapshotDecision(append(b, 0)); err == nil {
		t.Error("trailing bytes accepted")
	}
	for name, change := range map[string]func(*SnapshotDecision){
		"no epoch":     func(d *SnapshotDecision) { d.Epoch = 0 },
		"not terminal": func(d *SnapshotDecision) { d.End.Phase, d.End.Previous, d.End.Reason = SnapshotRequested, nil, 0 },
		"no reason":    func(d *SnapshotDecision) { d.End.Reason = 0 },
	} {
		d := good
		change(&d)
		if _, err := EncodeSnapshotDecision(d); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
}
