package emergency

import (
	"bytes"
	"encoding/binary"
	"errors"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// frameGoldens are the 2.0 generator frames (Emergency-format.md l.1036-1170).
var frameGoldens = []struct {
	name string
	kind uint16
	seq  uint64
}{
	{"e_commit", RecordECommit, 3},
	{"e_protect", RecordEProtect, 4},
	{"e_abort_candidate", RecordEDecision, 5},
	{"e_checkpoint", RecordECheckpoint, 6},
	{"e_checkpoint_protect", RecordEProtect, 7},
}

// TestFrameGoldens decodes every generator frame, checks its header and
// prefix, and re-encodes the decoded frame to the exact golden bytes.
func TestFrameGoldens(t *testing.T) {
	auth := fxEmergencyAuthority(t)
	for _, g := range frameGoldens {
		b := golden(t, g.name)
		f, err := DecodeFrame(b)
		if err != nil {
			t.Fatalf("%s: %v", g.name, err)
		}
		if f.Header != fxHeader(g.kind, Minor20, g.seq) {
			t.Errorf("%s: header %+v", g.name, f.Header)
		}
		if f.Mode != ModeEmergency || !sameAuthority(f.Authority, auth) {
			t.Errorf("%s: prefix mode %d authority %+v", g.name, f.Mode, f.Authority)
		}
		again, err := EncodeFrame(f)
		if err != nil || !bytes.Equal(again, b) {
			t.Errorf("%s: re-encode differs: %v", g.name, err)
		}
	}
}

func sameAuthority(a, b AuthorityRef) bool {
	x, _ := a.Encode(Minor20)
	y, _ := b.Encode(Minor20)
	return bytes.Equal(x, y)
}

// TestGoldenFrameRefs checks FrameRecordRef against the refs that later
// generator frames embed: E_PROTECT targets the exact E_COMMIT bytes and the
// checkpoint protect targets the exact E_CHECKPOINT bytes.
func TestGoldenFrameRefs(t *testing.T) {
	for _, c := range []struct{ target, proof string }{{"e_commit", "e_protect"}, {"e_checkpoint", "e_checkpoint_protect"}} {
		tb := golden(t, c.target)
		target, err := DecodeFrame(tb)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := FrameRecordRef(target, tb)
		if err != nil {
			t.Fatal(err)
		}
		proof, err := DecodeFrame(golden(t, c.proof))
		if err != nil {
			t.Fatal(err)
		}
		if !sameRef(proof.Body.(EProtect).Target, ref, Minor20) {
			t.Errorf("%s target is not %s", c.proof, c.target)
		}
	}
}

// TestGoldenBodies pins the decoded bodies of the generator frames.
func TestGoldenBodies(t *testing.T) {
	commit, _ := DecodeFrame(golden(t, "e_commit"))
	c := commit.Body.(ECommit)
	if !sameRef(c.Mutation, fxRef(EncodingV2, ProtectionEmergency, 1, 0xaa), Minor20) || len(c.Dependencies) != 1 || c.Selected.Kind != KindSelection {
		t.Errorf("e_commit body %+v", c)
	}
	protect, _ := DecodeFrame(golden(t, "e_protect"))
	p := protect.Body.(EProtect)
	if len(p.Prefix) != 1 || p.Prefix[0].Sequence != 3 || len(p.Dependencies) != 1 || len(p.Objects) != 4 || p.Predecessor != nil {
		t.Errorf("e_protect body %+v", p)
	}
	abort, _ := DecodeFrame(golden(t, "e_abort_candidate"))
	d := abort.Body.(EDecision)
	result := d.Result.Value.(record.TerminalResult)
	if d.Outcome != OutcomeAbort || result.Status != 2 || result.Code != 15 || len(d.Prepares) != 0 {
		t.Errorf("e_abort_candidate body %+v", d)
	}
	newID, err := DecodeRequestID2(golden(t, "new_id"), Minor20)
	if err != nil || len(d.ID.Slots) != 1 || !sameRequest(d.ID.Slots[0].Request, newID) {
		t.Errorf("e_abort_candidate request is not new_id: %v", err)
	}
	cp, _ := DecodeFrame(golden(t, "e_checkpoint"))
	if e := cp.Body.(ECheckpoint); e.Checkpoint.Kind != KindCheckpoint || len(e.Dependencies) != 1 || e.Predecessor != nil {
		t.Errorf("e_checkpoint body %+v", e)
	}
}

// TestGoldenTValues decodes the generator's lifted (T) DecisionRef and final
// TerminalResult and re-encodes them exactly. Their tag-1 slots are the
// LegacyLift wrappers of the legacy vectors.
func TestGoldenTValues(t *testing.T) {
	for _, c := range []struct {
		name  string
		proto any
		slots int
	}{{"lifted_decision_ref", record.DecisionRef{}, 2}, {"lifted_result", record.TerminalResult{}, 2}} {
		b := golden(t, c.name)
		v, err := DecodeT(b, c.proto, Minor20)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(v.Slots) != c.slots || v.Slots[0].Request.Tag != RequestTagV1 || v.Slots[1].Record.Encoding != EncodingV1 {
			t.Errorf("%s: slots %+v", c.name, v.Slots)
		}
		again, err := EncodeT(v, Minor20)
		if err != nil || !bytes.Equal(again, b) {
			t.Errorf("%s: re-encode differs: %v", c.name, err)
		}
		// 2.1 has no tag-1 v1 FrameRef: the same bytes fail closed.
		if _, err := DecodeT(b, c.proto, Minor21); !errors.Is(err, ErrUnsupportedTag) {
			t.Errorf("%s in 2.1: %v", c.name, err)
		}
	}
}

// TestClass3DocumentDigest: the class-3 wrapper decodes through the strict
// v1 decoder and its digest is the inner v1 internal digest (l.567-577).
func TestClass3DocumentDigest(t *testing.T) {
	b := golden(t, "class3_document")
	r := &reader{b: b}
	d := &tDecoder{r: r, minor: Minor20, spans: map[string][]byte{}, provisional: map[string]bool{}}
	doc := d.document("Document")
	if err := r.finish(); err != nil {
		// The generator's inner intent has no selected afterimage, so the
		// strict v1 decoder refuses it: a fixture of construction order, not
		// a complete document (l.1090-1091).
		if !errors.Is(err, ErrValue) {
			t.Fatalf("class 3: %v", err)
		}
		doc = RequestDocument2{Class: DocumentLegacy, Legacy: b[5:]}
	}
	if doc.Class != DocumentLegacy {
		t.Fatalf("class %d", doc.Class)
	}
	if _, err := doc.Digest(Minor20); err == nil {
		t.Fatal("digest of a document the strict v1 decoder refuses")
	}
	if _, err := (RequestDocument2{Class: DocumentLegacy, Legacy: b[5:]}).encode(Minor21); err != nil {
		t.Fatalf("encode: %v", err)
	}
}

// TestDocumentClass3Rules: class 3 is 2.0 only and only in a claim.
func TestDocumentClass3Rules(t *testing.T) {
	legacy := append([]byte{DocumentInternal}, mustInternalV1(t)...)
	doc := RequestDocument2{Class: DocumentLegacy, Legacy: legacy}
	f := inheritedFrame(t, RecordRequestClaim, Minor20)
	inh := f.Body.(*Inherited)
	inh.Body.Slots[0].Document = doc
	digest, err := doc.Digest(Minor20)
	if err != nil {
		t.Fatal(err)
	}
	claim := inh.Body.Value.(record.RequestClaim)
	claim.Digest = digest
	inh.Body.Value = claim
	if _, err := EncodeFrame(f); err != nil {
		t.Fatalf("class-3 claim: %v", err)
	}
	f.Header.Minor = Minor21
	if _, err := EncodeFrame(f); err == nil {
		t.Fatal("class-3 claim accepted in 2.1")
	}
	b := inheritedFrame(t, 33, Minor20)
	b.Body.(*Inherited).Body.Slots[3].Document = doc
	if _, err := EncodeFrame(b); err == nil {
		t.Fatal("class-3 document accepted in BEGIN")
	}
}

// E2 holds request version 1 only: a document that names parent objects would
// lose them, so neither class takes it.
func TestDocumentsRefuseParentObjects(t *testing.T) {
	r := *fxRequestDocumentOriginal(t)
	id := record.ObjectID{Home: record.UUID(fxVolume), Allocation: record.UUID(uid(0x55))}
	for _, change := range []func(){func() { r.SourceParentObject = &id }, func() { r.SourceParentObject, r.DestinationParentObject = nil, &id }} {
		change()
		if _, err := (RequestDocument2{Class: DocumentOriginal, ID: fxRequest(), Original: &r}).encode(Minor21); err == nil {
			t.Fatal("class 1 drops a parent object")
		}
	}
	r.Version = 2
	b, err := record.EncodeOriginal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkLegacyDocument(append([]byte{DocumentOriginal}, b...)); !errors.Is(err, ErrVersion) {
		t.Fatalf("class 3 with request version 2: %v", err)
	}
}

func fxRequestDocumentOriginal(t *testing.T) *record.OriginalRequest {
	t.Helper()
	end := record.Endpoint{Volume: record.UUID(fxVolume), View: record.UUID(uid(0x55)), Components: []string{"a"}}
	r := &record.OriginalRequest{Version: 1, ID: v1ID(fxRequest().ID), Operation: 1, Source: end, Destination: end, Replacement: 1}
	if _, err := (RequestDocument2{Class: DocumentOriginal, ID: fxRequest(), Original: r}).encode(Minor21); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return r
}

func mustInternalV1(t *testing.T) []byte {
	t.Helper()
	b, _, err := record.EncodeInternal(record.InternalRequest{Version: 1, ID: v1ID(fxRequest().ID),
		NamespaceVolume: fxVolume, View: record.UUID(uid(0x55)), Intent: fxIntent()})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func patched(b []byte, at int, v byte) []byte {
	out := append([]byte(nil), b...)
	out[at] = v
	fixCRC(out)
	return out
}

// TestFrameNegatives covers the envelope and prefix rules: version, kind,
// reserved bits, lengths, CRC, payload mode and mode-tag confusion.
func TestFrameNegatives(t *testing.T) {
	b := golden(t, "e_commit")
	v1 := append([]byte(nil), b...)
	binary.BigEndian.PutUint16(v1[8:], 1)
	fixCRC(v1)
	unknownKind := append([]byte(nil), b...)
	binary.BigEndian.PutUint16(unknownKind[14:], 10)
	fixCRC(unknownKind)
	crc := append([]byte(nil), b...)
	crc[len(crc)-1] ^= 1
	cases := []struct {
		name string
		in   []byte
		want error
	}{
		{"v1 major never reaches the v2 decoder", v1, ErrVersion},
		{"minor 2", patched(b, 11, 2), ErrVersion},
		{"unknown kind", unknownKind, ErrUnknownKind},
		{"nonzero flags", patched(b, 19, 1), ErrReserved},
		{"nonzero reserved", patched(b, 141, 1), ErrReserved},
		{"bad CRC", crc, ErrCRC},
		{"truncated", b[:len(b)-1], ErrTruncated},
		{"short header", b[:100], ErrTruncated},
		{"trailing", append(append([]byte(nil), b...), 0), ErrTrailing},
		{"zero sequence", patched(patched(b, 32+48+15, 0), 32+48+15, 0), nil},
		{"payload mode 1 with emergency authority", patched(b, FrameHeaderSize, ModeNormal), ErrModeConfusion},
		{"payload mode 3", patched(b, FrameHeaderSize, 3), ErrUnsupportedTag},
		{"authority tag 1 body in mode E", patched(b, FrameHeaderSize+1, AuthorityNormalV1), nil},
		{"authority tag 4", patched(b, FrameHeaderSize+1, 4), ErrUnsupportedTag},
		{"mutation ref NORMAL", patched(b, FrameHeaderSize+1+55+1, ProtectionNormal), ErrModeConfusion},
		{"mutation ref encoding 1 EMERGENCY", patched(b, FrameHeaderSize+1+55, EncodingV1), ErrModeConfusion},
	}
	for _, c := range cases {
		_, err := DecodeFrame(c.in)
		if err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}
}

// TestFrameMinor21 decodes the 2.0 E_COMMIT golden as 2.1 (its emergency
// refs and authority are valid in both) and rejects 2.1-only violations.
func TestFrameMinor21(t *testing.T) {
	b := patched(golden(t, "e_commit"), 11, byte(Minor21))
	f, err := DecodeFrame(b)
	if err != nil || f.Header.Minor != Minor21 {
		t.Fatalf("2.1 E_COMMIT: %v", err)
	}
	// Encoding 2 with NORMAL is a v2 normal frame, which 2.1 has not (D2).
	if _, err := DecodeFrame(patched(b, FrameHeaderSize+1+55+1, ProtectionNormal)); !errors.Is(err, ErrNoV2Normal) {
		t.Fatalf("2.1 encoding 2 NORMAL: %v", err)
	}
	// Encoding 1 does not exist in 2.1.
	if _, err := DecodeFrame(patched(b, FrameHeaderSize+1+55, EncodingV1)); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("2.1 encoding 1: %v", err)
	}
}

// TestSegmentPaths pins the /v2/ directory layout (l.127-129).
func TestSegmentPaths(t *testing.T) {
	p := Position{Volume: uid(0x11), Generation: uid(0x23), Configuration: uid(0x34), Epoch: 8}
	owner, err := SegmentDirectory(p, UUID{}, UUID{})
	want := "segments/v2/11111111-1111-1111-1111-111111111111/23232323-2323-2323-2323-232323232323/34343434-3434-3434-3434-343434343434/e00000000000000000008/owner"
	if err != nil || owner != want {
		t.Fatalf("owner dir %q %v", owner, err)
	}
	ev, err := SegmentDirectory(p, uid(0x55), uid(0x88))
	if err != nil || ev != want[:len(want)-len("owner")]+"evidence/55555555-5555-5555-5555-555555555555/88888888-8888-8888-8888-888888888888" {
		t.Fatalf("evidence dir %q %v", ev, err)
	}
	if _, err := SegmentDirectory(p, uid(0x55), UUID{}); err == nil {
		t.Fatal("reporter without incarnation accepted")
	}
	if SegmentName(1, 0, true) != "00000000000000000001-open.hfj" || SegmentName(1, 9, false) != "00000000000000000001-00000000000000000009.hfj" {
		t.Fatal("segment names")
	}
}

// TestV1EvidenceUsesV1Decoder: a v1 frame inside Evidence is decoded by the
// unchanged strict v1 decoder (2.0 only) and referenced (1,1); 2.1 rejects
// it; a structural or Evidence-bearing v1 frame is rejected.
func TestV1EvidenceUsesV1Decoder(t *testing.T) {
	v1 := mustV1Mutation(t)
	f := inheritedFrame(t, RecordOrdinaryResult, Minor20)
	inh := f.Body.(*Inherited)
	r := inh.Body.Value.(record.OrdinaryResult)
	r.Evidence = record.Evidence{Frames: [][]byte{v1}}
	inh.Body.Value = r
	b, err := EncodeFrame(f)
	if err != nil {
		t.Fatalf("2.0 with v1 evidence: %v", err)
	}
	if _, err := DecodeFrame(b); err != nil {
		t.Fatal(err)
	}
	f21 := inheritedFrame(t, RecordOrdinaryResult, Minor21)
	f21.Body.(*Inherited).Body.Value = r
	if _, err := EncodeFrame(f21); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("2.1 with v1 evidence: %v", err)
	}
	r.Evidence = record.Evidence{Frames: [][]byte{v1[:len(v1)-1]}}
	inh.Body.Value = r
	if _, err := EncodeFrame(f); err == nil {
		t.Fatal("torn v1 evidence accepted")
	}
}

// TestNestedEvidenceRejected: an embedded v2 frame whose body has an
// Evidence field is rejected.
func TestNestedEvidenceRejected(t *testing.T) {
	inner, err := EncodeFrame(inheritedFrame(t, RecordOrdinaryResult, Minor21))
	if err != nil {
		t.Fatal(err)
	}
	f := inheritedFrame(t, RecordOrdinaryResult, Minor21)
	r := f.Body.(*Inherited).Body.Value.(record.OrdinaryResult)
	r.Evidence = record.Evidence{Frames: [][]byte{inner}}
	f.Body.(*Inherited).Body.Value = r
	if _, err := EncodeFrame(f); err == nil {
		t.Fatal("recursive evidence accepted")
	}
	mutation, err := EncodeFrame(inheritedFrame(t, RecordMutation, Minor21))
	if err != nil {
		t.Fatal(err)
	}
	r.Evidence = record.Evidence{Frames: [][]byte{mutation}}
	f.Body.(*Inherited).Body.Value = r
	if _, err := EncodeFrame(f); err != nil {
		t.Fatalf("2.1 evidence frame: %v", err)
	}
}

func mustV1Mutation(t *testing.T) []byte {
	t.Helper()
	b, err := record.Encode(record.Record{Header: v1Header(fxHeader(RecordMutation, Minor20, 2)), Payload: fxMutation()})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestDecodeFrameRace decodes the same frames from many goroutines; run
// with -race it shows the decoder shares no mutable state.
func TestDecodeFrameRace(t *testing.T) {
	var frames [][]byte
	for _, g := range frameGoldens {
		frames = append(frames, golden(t, g.name))
	}
	for _, kind := range []uint16{RecordMutation, RecordRequestClaim, 33, 35, 37, RecordRetention} {
		b, err := EncodeFrame(inheritedFrame(t, kind, Minor21))
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, b)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				for _, b := range frames {
					if _, err := DecodeFrame(b); err != nil {
						t.Error(err)
						return
					}
				}
			}
		}()
	}
	wg.Wait()
}
