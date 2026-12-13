package emergency

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"os"
	"reflect"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Fixture identities follow the generator: volume 11, emergency history
// gen 23 / config 34 / epoch 8, designated launch incarnation 77.
var (
	fxVolume = record.UUID(uid(0x11))
	fxTime   = record.Time{Seconds: -1, Nanoseconds: 123456789}
)

// goldenTB reads a committed fixture for any test context.
func goldenTB(t testing.TB, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name + ".hex")
	if err != nil {
		t.Fatal(err)
	}
	b, err := decodeHexLine(raw)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func uid(n byte) UUID { return UUID(bytes.Repeat([]byte{n}, 16)) }

func fxHeader(kind, minor uint16, seq uint64) FrameHeader {
	return FrameHeader{Minor: minor, Kind: kind, Volume: uid(0x11), Generation: uid(0x23), Configuration: uid(0x34),
		Epoch: 8, Sequence: seq, Operation: uid(3), Incarnation: uid(0x77), Observed: Time{Seconds: -1, Nanoseconds: 123456789}}
}

func fxEmergencyAuthority(t testing.TB) AuthorityRef {
	t.Helper()
	a, err := DecodeAuthorityRef(goldenTB(t, "emergency_authority"), Minor20)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// fxNormalAuthority names the emergency fixture history so it can be the
// prefix of a 2.0 mode-NORMAL frame with the same header.
func fxNormalAuthority() AuthorityRef {
	return AuthorityRef{Tag: AuthorityNormalV1, NormalV1: NormalAuthorityV1{
		Volume: uid(0x11), Generation: uid(0x23), Configuration: uid(0x34), Epoch: 8,
		Owner: uid(0x44), Partner: uid(0x55), Members: []UUID{uid(0x44), uid(0x55), uid(0x66)},
		CoordinatorTerm: 9, OwnerIncarnation: uid(0x77), PartnerIncarnation: uid(0x88),
	}}
}

func fxRef(encoding, protection uint8, seq uint64, fill byte) RecordRef {
	return RecordRef{Encoding: encoding, Protection: protection, Frame: FrameRefV1{StreamKind: StreamOwner,
		Position: Position{Volume: uid(0x11), Generation: uid(0x23), Configuration: uid(0x34), Epoch: 8, Sequence: seq},
		SHA256:   [32]byte(bytes.Repeat([]byte{fill}, 32))}}
}

func fxRequest() RequestID2 {
	return RequestID2{Tag: RequestTagEmergency, Cluster: uid(1), Namespace: Namespace{Registry: uid(0x70), Serial: 2},
		ID: RequestIDV1{Principal: Principal{Realm: uid(1), Subject: []byte("u")}, Anchor: uid(0x11), Nonce: uid(0x33), Number: 1}}
}

func fxObject(n byte) record.ObjectID {
	return record.ObjectID{Home: fxVolume, Allocation: record.UUID(uid(n))}
}

func fxIntent() record.Intent {
	return record.Intent{Kind: 9, Arguments: record.Truncate{Object: fxObject(0x77)}, SelectedMetadata: []record.ObjectEdit{fxEdit()}}
}

func fxEdit() record.ObjectEdit {
	return record.ObjectEdit{Object: fxObject(0x77), ExpectedRevision: 1, After: record.Metadata{
		Revision: 2, Type: 1, Mode: 0o644, Nlink: 1, Atime: fxTime, Mtime: fxTime, Ctime: fxTime}}
}

func fxMutation() record.Mutation {
	return record.Mutation{Intent: fxIntent(), Redo: record.Redo{Objects: []record.ObjectEdit{fxEdit()}}}
}

func fxDocument() RequestDocument2 {
	return RequestDocument2{Class: DocumentInternal, ID: fxRequest(),
		Internal: &record.InternalRequest{Version: documentVersion2, NamespaceVolume: fxVolume, View: record.UUID(uid(0x55)), Intent: fxIntent()}}
}

func fxDigest(t testing.TB, minor uint16) record.Hash {
	t.Helper()
	d, err := fxDocument().Digest(minor)
	if err != nil {
		t.Fatal(err)
	}
	return record.Hash(d)
}

func fxAffinity() record.AffinityRef {
	return record.AffinityRef{Closure: record.UUID(uid(0x99)), ManifestVersion: 1, ManifestSHA256: record.Hash(bytes.Repeat([]byte{0xcc}, 32))}
}

func fxArtifact(kind uint16) record.Artifact {
	return record.Artifact{Kind: kind, ID: record.UUID(uid(0xa7)), Length: 1, SHA256: record.Hash(bytes.Repeat([]byte{0xa7}, 32))}
}

func fxBinding(t testing.TB, minor uint16) record.Binding {
	return record.Binding{RequestDigest: fxDigest(t, minor), Affinity: fxAffinity(), Coordinator: fxVolume,
		Intent: fxIntent(), Participants: []record.UUID{fxVolume}, Authorities: make([]record.Authority, 1)}
}

func fxDecisionRef() record.DecisionRef {
	return record.DecisionRef{ID: record.DecisionID{Coordinator: fxVolume, Generation: record.UUID(uid(0x23)),
		Configuration: record.UUID(uid(0x34)), Epoch: 8, Term: 1}}
}

func fxPosition() record.Position {
	return record.Position{Volume: fxVolume, Generation: record.UUID(uid(0x23)), Configuration: record.UUID(uid(0x34)), Epoch: 8, Sequence: 1}
}

func fxRedoHash(t testing.TB) record.Hash {
	t.Helper()
	b, err := encodeT(TValue{Value: fxMutation().Redo}, Minor20, "")
	if err != nil {
		t.Fatal(err)
	}
	return record.Hash(sha256.Sum256(b))
}

// inheritedFixture returns one valid v1-shaped body per inherited kind.
// Substitution points are zero; autoSlots fills them.
func inheritedFixture(t testing.TB, kind, minor uint16) (any, uint64) {
	if kind >= 32 {
		return inheritedFixtureHigh(t, kind, minor)
	}
	u := func(n byte) record.UUID { return record.UUID(uid(n)) }
	p := record.Principal{Realm: u(1), Subject: "u"}
	seq := uint64(5)
	switch kind {
	case 1:
		root := fxObject(0x01)
		return record.VolumeInit{Root: root, Initial: record.Metadata{Revision: 1, Type: 2, Mode: 0o755, Nlink: 2, Atime: fxTime, Mtime: fxTime, Ctime: fxTime},
			RootParent: record.ParentState{Revision: 1, Parent: root}, RootLedger: record.LedgerEdit{Object: root, ResultingRevision: 1},
			Authorization: fxArtifact(6)}, seq
	case 2:
		return fxMutation(), seq
	case 3:
		return record.Commit{}, seq
	case 4:
		return record.Barrier{Scope: 3, Visibility: record.Visibility{Affinity: fxAffinity(), Generation: 1}}, seq
	case 5:
		return record.HandlePin{Pin: u(5), Object: fxObject(0x77), ServingGeneration: u(6), Incarnation: u(7), Reasons: 1}, seq
	case 6:
		return record.HandleRelease{Pin: u(5), Object: fxObject(0x77), ServingGeneration: u(6), Incarnation: u(7), Reason: 1}, seq
	case 7:
		return record.Reclaim{Object: fxObject(0x77), ExpectedObjectRevision: 1, ExpectedLedgerRevision: 1}, seq
	case 8:
		return record.Pin{Pin: u(5), Action: 1, Purpose: 1}, seq
	case 9:
		return record.OrdinaryResult{Commit: &record.FrameRef{}, Outcome: 1}, seq
	case 16:
		return record.Session{Principal: p, Anchor: fxVolume, Nonce: u(0x33), State: 1}, seq
	case 17:
		return record.RequestClaim{Digest: fxDigest(t, minor)}, seq
	case 18:
		return record.RequestBind{Binding: fxBinding(t, minor)}, seq
	case 19:
		return record.RequestResult{Digest: fxDigest(t, minor), Binding: &record.FrameRef{}, Result: record.TerminalResult{Status: 3, Code: 1}}, seq
	case 20:
		return record.SessionRetire{Principal: p, Anchor: fxVolume, Nonce: u(0x33), NewFloor: 1}, seq
	case 21:
		return record.SessionClose{Principal: p, Anchor: fxVolume, Nonce: u(0x33)}, seq
	case 22:
		return record.AnchorRetire{Anchor: fxVolume, PermanentRejection: fxArtifact(1)}, seq
	}
	t.Fatalf("no fixture for kind %d", kind)
	return nil, 0
}

// inheritedFixtureHigh covers the transaction, recovery, checkpoint and
// structural kinds 32..68.
func inheritedFixtureHigh(t testing.TB, kind, minor uint16) (any, uint64) {
	if kind < 48 {
		return inheritedFixtureTx(t, kind, minor)
	}
	u := func(n byte) record.UUID { return record.UUID(uid(n)) }
	seq := uint64(5)
	switch kind {
	case 48:
		return record.Promise{RecoveryID: u(9), PromisedEpoch: 9, PromisedTerm: 1, Reporter: u(0x55), ReporterIncarnation: u(0x77), Authorization: fxArtifact(6)}, seq
	case 49:
		return record.Accept{SlotKind: 1, Term: 1, Reporter: u(0x55), ReporterIncarnation: u(0x77)}, seq
	case 50:
		return record.TailReport{RecoveryID: u(9), Reporter: u(0x55), ReporterIncarnation: u(0x77)}, seq
	case 51:
		return record.RecoverySelect{RecoveryID: u(9), SlotKind: 1, Operation: u(3), AbsenceAbort: true}, seq
	case 52:
		return record.Fence{RecoveryID: u(9), Authorities: make([]record.Authority, 1), OldOwner: u(0x44), OldIncarnation: u(0x45),
			Mechanism: u(0x46), Attestation: fxArtifact(5), CompletedAt: fxTime}, seq
	case 53:
		return record.Configuration{RecoveryID: u(9), Predecessors: make([]record.Authority, 1), Successors: make([]record.Authority, 1),
			Closure: fxAffinity(), Authorization: fxArtifact(6)}, seq
	case 55:
		a := fxAffinity()
		return record.ViewBarrier{Affinity: a, OldVisibility: record.Visibility{Affinity: a, Generation: 1}, NewVisibility: record.Visibility{Affinity: a, Generation: 2},
			ServingGeneration: u(6), Incarnation: u(7), Drained: true, Mechanism: u(0x46), Attestation: fxArtifact(7)}, seq
	case 64:
		return record.CheckpointAccept{Checkpoint: u(0xc1), Root: fxObject(1), DataManifest: fxArtifact(2), Catalog: fxArtifact(3),
			Visibility: record.Visibility{Affinity: fxAffinity(), Generation: 1}, ClosureCheckpoint: u(0xc2), ClosureMembers: []record.UUID{fxVolume}}, seq
	case 65:
		return record.Retention{RetentionID: u(0xd1), ClosureCheckpoint: u(0xc2), Authorities: make([]record.Authority, 1)}, seq
	case 66:
		return record.ReplicaProgress{Replica: u(0x55), Incarnation: u(0x88)}, seq
	case 67:
		return record.SegmentOpen{Segment: u(0x5e), StreamKind: 1, First: 1, MaximumBytes: 1 << 20}, 1
	case 68:
		return record.SegmentSeal{Segment: u(0x5e), First: 1, LastBeforeSeal: 4, FrameCount: 4, ByteCount: 4096}, seq
	}
	t.Fatalf("no fixture for kind %d", kind)
	return nil, 0
}

func inheritedFixtureTx(t testing.TB, kind, minor uint16) (any, uint64) {
	u := func(n byte) record.UUID { return record.UUID(uid(n)) }
	seq := uint64(5)
	switch kind {
	case 32:
		return record.Affinity{Closure: u(0x99), ManifestVersion: 1, Members: []record.UUID{fxVolume}, Authorities: make([]record.Authority, 1)}, seq
	case 33:
		return record.Begin{Binding: fxBinding(t, minor), Term: 1}, seq
	case 34:
		return record.TxAnchor{Digest: fxDigest(t, minor), Binding: fxBinding(t, minor), CoordinatorTerm: 1}, seq
	case 35:
		return record.Prepared{Digest: fxDigest(t, minor), Binding: fxBinding(t, minor), Term: 1, Operation: fxMutation(), RedoSHA256: fxRedoHash(t)}, seq
	case 36:
		return record.Decision{ID: fxDecisionRef().ID, Outcome: 2, Result: record.TerminalResult{Status: 2, Code: 15}}, seq
	case 37:
		return record.Install{Digest: fxDigest(t, minor), Binding: fxBinding(t, minor), Decision: fxDecisionRef(), Outcome: 2, Applied: fxPosition()}, seq
	case 38:
		ref := fxDecisionRef()
		return record.Complete{Decision: fxDecisionRef(), Result: record.TerminalResult{Status: 2, Code: 15, Decision: &ref},
			Visibility: record.Visibility{Affinity: fxAffinity(), Generation: 1}}, seq
	}
	t.Fatalf("no fixture for kind %d", kind)
	return nil, 0
}

// autoSlots fills every substitution point of v, in encoding order, with a
// valid default for the frame's mode.
func autoSlots(t testing.TB, v any, minor uint16, mode uint8) []Slot {
	t.Helper()
	var slots []Slot
	ref := fxRef(EncodingV2, ProtectionEmergency, 1, 0xaa)
	auth := fxEmergencyAuthority(t)
	if mode == ModeNormal {
		ref, auth = fxRef(EncodingV1, ProtectionNormal, 1, 0xaa), fxNormalAuthority()
	}
	var walk func(rv reflect.Value, path string)
	walk = func(rv reflect.Value, path string) {
		if slot, ok := leafSlot(rv.Type(), path, ref, auth); ok {
			if slot.Kind != 0 {
				slots = append(slots, slot)
			}
			return
		}
		switch rv.Kind() {
		case reflect.Pointer:
			if !rv.IsNil() {
				walk(rv.Elem(), path)
			}
		case reflect.Struct:
			for i := 0; i < rv.NumField(); i++ {
				name := join(path, rv.Type().Field(i).Name)
				if rv.Type() == typeRetention && rv.Type().Field(i).Name == "CheckpointAccepts" {
					slots = append(slots, Slot{Path: name + "[0]", Kind: SlotAcceptance, Acceptance: fxAcceptance()})
					continue
				}
				walk(rv.Field(i), name)
			}
		case reflect.Slice:
			if rv.Type().Elem().Kind() != reflect.Uint8 {
				for i := 0; i < rv.Len(); i++ {
					walk(rv.Index(i), path+"["+strconv.Itoa(i)+"]")
				}
			}
		}
	}
	walk(reflect.ValueOf(v), "")
	return slots
}

// leafSlot reports whether t is a substitution point (or an opaque
// subtree autoSlots must not descend into) and the slot it fills.
func leafSlot(t reflect.Type, path string, ref RecordRef, auth AuthorityRef) (Slot, bool) {
	switch t {
	case typeFrameRef:
		return Slot{Path: path, Kind: SlotRecord, Record: ref}, true
	case typeAuthority:
		return Slot{Path: path, Kind: SlotAuthority, Authority: auth}, true
	case typeRequestID:
		return Slot{Path: path, Kind: SlotRequest, Request: fxRequest()}, true
	case typeDocument:
		return Slot{Path: path, Kind: SlotDocument, Document: fxDocument()}, true
	case typeIntent, typeEvidence:
		return Slot{}, true
	}
	return Slot{}, false
}

func fxAcceptance() CheckpointAcceptance {
	return CheckpointAcceptance{Tag: AcceptanceEmergency, Volume: uid(0x11), Checkpoint: uid(0xc1),
		Manifest:   ObjectRef{Kind: KindCheckpoint, Length: 24, SHA256: [32]byte(bytes.Repeat([]byte{0xca}, 32))},
		Acceptance: fxRef(EncodingV2, ProtectionEmergency, 6, 0xab), Protection: fxRef(EncodingV2, ProtectionEmergency, 7, 0xac)}
}

// inheritedFrame builds a complete frame of an inherited kind.
func inheritedFrame(t testing.TB, kind, minor uint16) Frame {
	t.Helper()
	value, seq := inheritedFixture(t, kind, minor)
	mode := ModeEmergency
	if normalOnly(kind) {
		mode = ModeNormal
	}
	f := Frame{Header: fxHeader(kind, minor, seq)}
	body := &Inherited{Body: TValue{Value: value, Slots: autoSlots(t, value, minor, mode)}}
	if identityPrefixed(kind) {
		id := fxRequest()
		body.Identity = &id
	}
	f.Body = body
	if !structural(kind) {
		f.Mode = mode
		f.Authority = fxEmergencyAuthority(t)
		if mode == ModeNormal {
			f.Authority = fxNormalAuthority()
		}
	}
	return f
}

func inheritedKinds() []uint16 {
	var kinds []uint16
	for k := uint16(1); k <= 68; k++ {
		if _, ok := inheritedTypes[k]; ok && k != RecordLossRecovery {
			kinds = append(kinds, k)
		}
	}
	return kinds
}

// TestInheritedKindsRoundTrip encodes one valid body of every inherited
// kind that the minor keeps, decodes it, and re-encodes the decoded frame
// to the same bytes, with the same slots.
func TestInheritedKindsRoundTrip(t *testing.T) {
	for _, minor := range []uint16{Minor20, Minor21} {
		for _, kind := range inheritedKinds() {
			if minor == Minor21 && normalOnly(kind) {
				continue
			}
			t.Run("2."+strconv.Itoa(int(minor))+"/kind"+strconv.Itoa(int(kind)), func(t *testing.T) {
				f := inheritedFrame(t, kind, minor)
				b, err := EncodeFrame(f)
				if err != nil {
					t.Fatalf("encode: %v", err)
				}
				got, err := DecodeFrame(b)
				if err != nil {
					t.Fatalf("decode: %v", err)
				}
				again, err := EncodeFrame(got)
				if err != nil || !bytes.Equal(again, b) {
					t.Fatalf("re-encode differs: %v", err)
				}
				gotSlots, wantSlots := got.Body.(*Inherited).Body.Slots, f.Body.(*Inherited).Body.Slots
				if len(gotSlots) != len(wantSlots) {
					t.Fatalf("decoded %d slots, want %d", len(gotSlots), len(wantSlots))
				}
				for i := range gotSlots {
					if gotSlots[i].Path != wantSlots[i].Path || !bytes.Equal(slotBytes(t, gotSlots[i], minor), slotBytes(t, wantSlots[i], minor)) {
						t.Fatalf("slot %s differs", wantSlots[i].Path)
					}
				}
			})
		}
	}
}

// TestInheritedAlteredTByteFails flips the first byte (encoding or tag) of
// every substituted value inside each body to an unknown value. The strict
// decoder must reject every altered frame; none falls back to v1 bytes.
func TestInheritedAlteredTByteFails(t *testing.T) {
	for _, minor := range []uint16{Minor20, Minor21} {
		for _, kind := range inheritedKinds() {
			if minor == Minor21 && normalOnly(kind) {
				continue
			}
			f := inheritedFrame(t, kind, minor)
			b, err := EncodeFrame(f)
			if err != nil {
				t.Fatalf("2.%d kind %d: %v", minor, kind, err)
			}
			body := FrameHeaderSize
			if !structural(kind) {
				a, _ := f.Authority.Encode(minor)
				body += 1 + len(a)
			}
			for _, s := range f.Body.(*Inherited).Body.Slots {
				enc := slotBytes(t, s, minor)
				at := bytes.Index(b[body:], enc)
				if at < 0 {
					t.Fatalf("2.%d kind %d: slot %s not found", minor, kind, s.Path)
				}
				altered := append([]byte(nil), b...)
				altered[body+at] = 9
				fixCRC(altered)
				if _, err := DecodeFrame(altered); err == nil {
					t.Errorf("2.%d kind %d: altered %s accepted", minor, kind, s.Path)
				}
			}
		}
	}
}

func slotBytes(t testing.TB, s Slot, minor uint16) []byte {
	t.Helper()
	var b []byte
	var err error
	switch s.Kind {
	case SlotRecord:
		b, err = s.Record.Encode(minor)
	case SlotAuthority:
		b, err = s.Authority.Encode(minor)
	case SlotRequest:
		b, err = s.Request.Encode(minor)
	case SlotDocument:
		b, err = s.Document.encode(minor)
	default:
		b, err = s.Acceptance.encode(minor)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func fixCRC(b []byte) {
	binary.BigEndian.PutUint32(b[len(b)-4:], crc32c(b[:len(b)-4]))
}

// TestNormalOnlyKindsRejectedIn21 checks D5: COMMIT, DECISION, PROMISE,
// ACCEPT, TAIL_REPORT, RECOVERY_SELECT and CHECKPOINT_ACCEPT are invalid in
// 2.1, and require payload mode NORMAL in 2.0.
func TestNormalOnlyKindsRejectedIn21(t *testing.T) {
	for _, kind := range inheritedKinds() {
		if !normalOnly(kind) {
			continue
		}
		f := inheritedFrame(t, kind, Minor20)
		b, err := EncodeFrame(f)
		if err != nil {
			t.Fatalf("kind %d: %v", kind, err)
		}
		as21 := append([]byte(nil), b...)
		binary.BigEndian.PutUint16(as21[10:], Minor21)
		fixCRC(as21)
		if _, err := DecodeFrame(as21); err == nil {
			t.Errorf("kind %d accepted in 2.1", kind)
		}
		emergency := append([]byte(nil), b...)
		emergency[FrameHeaderSize] = ModeEmergency
		fixCRC(emergency)
		if _, err := DecodeFrame(emergency); err == nil {
			t.Errorf("kind %d accepted in mode E", kind)
		}
	}
}

// TestKind54IsNotAV2Frame: LOSS_RECOVERY is old evidence only (l.169-170).
func TestKind54IsNotAV2Frame(t *testing.T) {
	if err := kindAllowed(RecordLossRecovery, ModeNormal, Minor20); err == nil {
		t.Fatal("kind 54 allowed")
	}
}

// TestIdentityPrefixMustMatchSession covers l.165-168.
func TestIdentityPrefixMustMatchSession(t *testing.T) {
	f := inheritedFrame(t, RecordSession, Minor21)
	id := fxRequest()
	id.ID.Number = 2
	f.Body.(*Inherited).Identity = &id
	if _, err := EncodeFrame(f); err == nil {
		t.Fatal("session identity number 2 accepted")
	}
	id = fxRequest()
	id.ID.Nonce = uid(0x34)
	f.Body.(*Inherited).Identity = &id
	if _, err := EncodeFrame(f); err == nil {
		t.Fatal("session identity with another nonce accepted")
	}
}

// TestAcceptRules: ACCEPT for an EMERGENCY candidate or reporter = owner is
// invalid (l.172-174).
func TestAcceptRules(t *testing.T) {
	f := inheritedFrame(t, RecordAccept, Minor20)
	inh := f.Body.(*Inherited)
	inh.Body.Slots[0].Record = fxRef(EncodingV2, ProtectionEmergency, 1, 0xaa)
	if _, err := EncodeFrame(f); err == nil {
		t.Fatal("ACCEPT of an EMERGENCY candidate accepted")
	}
	f = inheritedFrame(t, RecordAccept, Minor20)
	a := f.Body.(*Inherited).Body.Value.(record.Accept)
	a.Reporter = record.UUID(uid(0x44))
	f.Body.(*Inherited).Body.Value = a
	if _, err := EncodeFrame(f); err == nil {
		t.Fatal("ACCEPT with reporter = owner accepted")
	}
}

// TestNormalBodyRejectsEmergencyAuthority: a mode-NORMAL body holds only
// NORMAL authorities, except exit CONFIGURATION predecessors (l.175-180).
func TestNormalBodyRejectsEmergencyAuthority(t *testing.T) {
	f := inheritedFrame(t, RecordConfiguration, Minor20)
	f.Mode, f.Authority = ModeNormal, fxNormalAuthority()
	inh := f.Body.(*Inherited)
	inh.Body.Slots = autoSlots(t, inh.Body.Value, Minor20, ModeNormal)
	if _, err := EncodeFrame(f); err != nil {
		t.Fatalf("normal configuration: %v", err)
	}
	inh.Body.Slots[0].Authority = fxEmergencyAuthority(t)
	if _, err := EncodeFrame(f); err == nil {
		t.Fatal("emergency predecessor without exit authorization accepted")
	}
	c := inh.Body.Value.(record.Configuration)
	c.Authorization = fxArtifact(12)
	inh.Body.Value = c
	if _, err := EncodeFrame(f); err != nil {
		t.Fatalf("exit configuration with Artifact kind 12: %v", err)
	}
	inh.Body.Slots[1].Authority = fxEmergencyAuthority(t)
	if _, err := EncodeFrame(f); err == nil {
		t.Fatal("emergency successor accepted")
	}
}

// TestArtifactKind12Only20: Artifact kind 12 (ExitCommitted) is invalid in
// 2.1 (D1); kinds 8..11 are T's additions.
func TestArtifactKind12Only20(t *testing.T) {
	f := inheritedFrame(t, RecordConfiguration, Minor21)
	c := f.Body.(*Inherited).Body.Value.(record.Configuration)
	c.Authorization = fxArtifact(12)
	f.Body.(*Inherited).Body.Value = c
	if _, err := EncodeFrame(f); err == nil {
		t.Fatal("Artifact kind 12 accepted in 2.1")
	}
	c.Authorization = fxArtifact(11)
	f.Body.(*Inherited).Body.Value = c
	if _, err := EncodeFrame(f); err != nil {
		t.Fatalf("Artifact kind 11: %v", err)
	}
}
