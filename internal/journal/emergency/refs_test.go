package emergency

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

// TestGoldenRecordRefs20 decodes the three 2.0 RecordRef vectors and
// re-encodes them byte for byte.
func TestGoldenRecordRefs20(t *testing.T) {
	for _, c := range []struct {
		name                 string
		encoding, protection uint8
	}{
		{"normal_ref", EncodingV1, ProtectionNormal},
		{"normal_v2_ref", EncodingV2, ProtectionNormal},
		{"emergency_ref", EncodingV2, ProtectionEmergency},
	} {
		raw := golden(t, c.name)
		ref, err := DecodeRecordRef(raw, Minor20)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if ref.Encoding != c.encoding || ref.Protection != c.protection || ref.Frame.StreamKind != StreamOwner {
			t.Fatalf("%s: decoded %+v", c.name, ref)
		}
		back, err := ref.Encode(Minor20)
		if err != nil || !bytes.Equal(back, raw) {
			t.Fatalf("%s: round trip %v\nwant %x\ngot  %x", c.name, err, raw, back)
		}
	}
}

// TestValidateRef20Table copies every validate_ref assert of the 2.0
// generator (Emergency-format.md, first generator).
func TestValidateRef20Table(t *testing.T) {
	normal, emergency := golden(t, "normal_ref"), golden(t, "emergency_ref")
	frame := normal[2:]
	cases := []struct {
		name string
		in   []byte
		want error // nil means DECODED_REQUIRES_GRAPH
	}{
		{"normal_ref", normal, nil},
		{"normal_v2_ref", golden(t, "normal_v2_ref"), nil},
		{"emergency_ref", emergency, nil},
		{"encoding 1 protection 2", cat([]byte{1, 2}, frame), ErrModeConfusion},
		{"encoding 3 in 2.0", cat([]byte{3, 1}, frame), ErrUnsupportedTag},
		{"trailing byte", cat(normal, []byte{0}), ErrTrailing},
	}
	for _, c := range cases {
		_, err := DecodeRecordRef(c.in, Minor20)
		if (c.want == nil && err != nil) || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}
}

// TestValidateRef21Table copies every validate_ref21 assert of the 2.1
// generator (EM01 addendum).
func TestValidateRef21Table(t *testing.T) {
	ref3, emergency := golden(t, "v21/normal3_record_ref"), golden(t, "emergency_ref")
	normal := ref3[2:]
	cases := []struct {
		name string
		in   []byte
		want error
	}{
		{"record_ref3", ref3, nil},
		{"emergency_ref", emergency, nil},
		{"legacy_ref", golden(t, "normal_ref"), ErrUnsupportedTag},
		{"encoding 3 protection 2", cat([]byte{3, 2}, normal), ErrModeConfusion},
		{"encoding 2 protection 1", cat([]byte{2, 1}, emergency[2:]), ErrNoV2Normal},
		{"trailing byte", cat(ref3, []byte{0}), ErrTrailing},
		{"encoding 4", cat([]byte{4, 1}, normal), ErrUnsupportedTag},
		{"empty", nil, ErrTruncated},
		{"one byte", []byte{3}, ErrTruncated},
	}
	for _, c := range cases {
		_, err := DecodeRecordRef(c.in, Minor21)
		if (c.want == nil && err != nil) || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}
	got, err := DecodeRecordRef(ref3, Minor21)
	if err != nil {
		t.Fatal(err)
	}
	if got.Normal.Kind != 4 || got.Normal.Sequence != 4 || got.Normal.Stream.Origin != rfill(0x66) {
		t.Fatalf("normal3 ref fields %+v", got.Normal)
	}
	back, err := got.Encode(Minor21)
	if err != nil || !bytes.Equal(back, ref3) {
		t.Fatalf("round trip: %v", err)
	}
	if _, err := got.Encode(Minor20); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("encoding 3 encoded as 2.0: %v", err)
	}
}

func mustRecordRef(t *testing.T, name string, minor uint16) RecordRef {
	t.Helper()
	ref, err := DecodeRecordRef(golden(t, name), minor)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// TestRecordRefSetCorruption pins the set rules: a changed protection tag or
// hash at one key is corruption, not a second record.
func TestRecordRefSetCorruption(t *testing.T) {
	v2normal := mustRecordRef(t, "normal_v2_ref", Minor20)
	retagged := v2normal
	retagged.Protection = ProtectionEmergency
	rehashed := v2normal
	rehashed.Frame.SHA256[0] ^= 1
	later := v2normal
	later.Frame.Position.Sequence++
	v1 := mustRecordRef(t, "normal_ref", Minor20)
	cases := []struct {
		name string
		set  []RecordRef
		want error
	}{
		{"sorted by encoding then key", []RecordRef{v1, v2normal, later}, nil},
		{"protection changed at one key", []RecordRef{v2normal, retagged}, ErrCorrupt},
		{"hash changed at one key", []RecordRef{v2normal, rehashed}, ErrCorrupt},
		{"duplicate", []RecordRef{v2normal, v2normal}, ErrDuplicate},
		{"unsorted", []RecordRef{later, v2normal}, ErrUnsorted},
		{"encoding before key", []RecordRef{v2normal, v1}, ErrUnsorted},
	}
	for _, c := range cases {
		err := CheckRecordRefSet(c.set, Minor20)
		if (c.want == nil && err != nil) || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}

	ref3 := mustRecordRef(t, "v21/normal3_record_ref", Minor21)
	otherKind := ref3
	otherKind.Normal.Kind = 5
	next := ref3
	next.Normal.Sequence++
	e := mustRecordRef(t, "emergency_ref", Minor21)
	if err := CheckRecordRefSet([]RecordRef{e, ref3, next}, Minor21); err != nil {
		t.Fatalf("2.1 set: %v", err)
	}
	if err := CheckRecordRefSet([]RecordRef{ref3, otherKind}, Minor21); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("kind changed at one normal3 key: %v", err)
	}
	if err := CheckRecordRefSet([]RecordRef{ref3, e}, Minor21); !errors.Is(err, ErrUnsorted) {
		t.Fatalf("encoding 3 before 2: %v", err)
	}
	if err := CheckRecordRefSet([]RecordRef{v1}, Minor21); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("encoding 1 in a 2.1 set: %v", err)
	}
}

// TestFrameRefShape pins the v1 FrameRef stream-kind/optional rules.
func TestFrameRefShape(t *testing.T) {
	owner := mustRecordRef(t, "emergency_ref", Minor20)
	reporter := owner
	reporter.Frame.StreamKind = StreamReporter
	reporter.Frame.Reporter, reporter.Frame.ReporterIncarnation = fill(0x55), fill(0x88)
	b, err := reporter.Encode(Minor20)
	if err != nil || len(b) != 2+131 {
		t.Fatalf("reporter ref: %d bytes, %v", len(b), err)
	}
	back, err := DecodeRecordRef(b, Minor20)
	if err != nil || back != reporter {
		t.Fatalf("reporter round trip: %v", err)
	}
	ownerWithReporter := owner
	ownerWithReporter.Frame.Reporter = fill(0x55)
	reporterMissing := reporter
	reporterMissing.Frame.ReporterIncarnation = UUID{}
	zeroSeq := owner
	zeroSeq.Frame.Position.Sequence = 0
	zeroEpoch := owner
	zeroEpoch.Frame.Position.Epoch = 0
	kind3 := owner
	kind3.Frame.StreamKind = 3
	for name, r := range map[string]RecordRef{
		"owner with reporter": ownerWithReporter, "reporter without incarnation": reporterMissing,
		"zero sequence": zeroSeq, "zero epoch": zeroEpoch, "stream kind 3": kind3,
	} {
		if _, err := r.Encode(Minor20); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	raw := golden(t, "emergency_ref")
	badPresence := append([]byte(nil), raw...)
	badPresence[3] = 2 // reporter optional presence byte
	if _, err := DecodeRecordRef(badPresence, Minor20); !errors.Is(err, ErrValue) {
		t.Fatalf("presence byte 2: %v", err)
	}
}

func TestAuthorityRefGoldens(t *testing.T) {
	v1 := golden(t, "normal_authority")
	a, err := DecodeAuthorityRef(v1, Minor20)
	if err != nil {
		t.Fatal(err)
	}
	if a.Tag != AuthorityNormalV1 || a.Volume() != fill(0x11) || a.NormalV1.Owner != fill(0x44) || a.NormalV1.PartnerIncarnation != fill(0x88) {
		t.Fatalf("tag-1 fields %+v", a)
	}
	e := golden(t, "emergency_authority")
	b, err := DecodeAuthorityRef(e, Minor20)
	if err != nil {
		t.Fatal(err)
	}
	if b.Tag != AuthorityEmergency || b.Volume() != fill(0x11) || b.Emergency.Kind != KindEmergencyAuthority {
		t.Fatalf("tag-2 fields %+v", b)
	}
	n3 := golden(t, "v21/normal3_authority_ref")
	c, err := DecodeAuthorityRef(n3, Minor21)
	if err != nil {
		t.Fatal(err)
	}
	if c.Tag != AuthorityNormal3 || c.Volume() != fill(0x11) || c.Normal3.Kind != NormalObjectAuthority {
		t.Fatalf("tag-3 fields %+v", c)
	}
	for _, x := range []struct {
		ref   AuthorityRef
		minor uint16
		want  []byte
	}{{a, Minor20, v1}, {b, Minor20, e}, {b, Minor21, e}, {c, Minor21, n3}} {
		got, err := x.ref.Encode(x.minor)
		if err != nil || !bytes.Equal(got, x.want) {
			t.Errorf("tag %d minor %d round trip: %v", x.ref.Tag, x.minor, err)
		}
	}
	if _, err := DecodeAuthorityRef(v1, Minor21); !errors.Is(err, ErrUnsupportedTag) {
		t.Errorf("tag 1 in 2.1: %v", err)
	}
	if _, err := DecodeAuthorityRef(n3, Minor20); !errors.Is(err, ErrUnsupportedTag) {
		t.Errorf("tag 3 in 2.0: %v", err)
	}
	if _, err := DecodeAuthorityRef(cat([]byte{4}, e[1:]), Minor21); !errors.Is(err, ErrUnsupportedTag) {
		t.Errorf("tag 4: %v", err)
	}
	if _, err := DecodeAuthorityRef(cat(e, []byte{0}), Minor20); !errors.Is(err, ErrTrailing) {
		t.Errorf("trailing: %v", err)
	}
}

func TestAuthorityRefNegatives(t *testing.T) {
	a, _ := DecodeAuthorityRef(golden(t, "normal_authority"), Minor20)
	b, _ := DecodeAuthorityRef(golden(t, "emergency_authority"), Minor20)
	c, _ := DecodeAuthorityRef(golden(t, "v21/normal3_authority_ref"), Minor21)
	samePair := a
	samePair.NormalV1.Partner = samePair.NormalV1.Owner
	ownerOutside := a
	ownerOutside.NormalV1.Owner = fill(0x99)
	twoMembers := a
	twoMembers.NormalV1.Members = twoMembers.NormalV1.Members[:2]
	zeroTerm := a
	zeroTerm.NormalV1.CoordinatorTerm = 0
	wrongKind := b
	wrongKind.Emergency.Kind = KindPlan
	zeroVolume := b
	zeroVolume.VolumeID = UUID{}
	checkpointKind := c
	checkpointKind.Normal3.Kind = NormalObjectClosureCheckpoint
	shortLength := c
	shortLength.Normal3.Length = 28
	cases := []struct {
		name  string
		ref   AuthorityRef
		minor uint16
		want  error
	}{
		{"owner equals partner", samePair, Minor20, ErrValue},
		{"owner not a member", ownerOutside, Minor20, ErrValue},
		{"two members", twoMembers, Minor20, ErrBound},
		{"zero coordinator term", zeroTerm, Minor20, ErrValue},
		{"tag 2 ref of a plan", wrongKind, Minor20, ErrKindMismatch},
		{"tag 2 zero volume", zeroVolume, Minor20, ErrZeroUUID},
		{"tag 3 checkpoint object", checkpointKind, Minor21, ErrKindMismatch},
		{"tag 3 length 28", shortLength, Minor21, ErrLength},
	}
	for _, x := range cases {
		if _, err := x.ref.Encode(x.minor); !errors.Is(err, x.want) {
			t.Errorf("%s: got %v, want %v", x.name, err, x.want)
		}
	}
}

// TestCheckNormal3Authority pins the D3 rules for a tag-3 ref against the
// resolved HFSNOBJ authority object.
func TestCheckNormal3Authority(t *testing.T) {
	object := golden(t, "v21/normal3_authority_object")
	ref, err := DecodeAuthorityRef(golden(t, "v21/normal3_authority_ref"), Minor21)
	if err != nil {
		t.Fatal(err)
	}
	a, err := CheckNormal3Authority(ref, object)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil || hex.EncodeToString(hash[:]) != "a9679eb3009a636456c10903aee5c1e90e69e98eae041c5f9b93bf1d0e8d19e5" {
		t.Fatalf("authority hash %x %v", hash, err)
	}
	otherVolume := ref
	otherVolume.VolumeID = fill(0x12)
	wholeObjectHash := ref
	wholeObjectHash.Normal3.SHA256 = sha256.Sum256(object)
	wrongLength := ref
	wrongLength.Normal3.Length++
	emergencyTag, _ := DecodeAuthorityRef(golden(t, "emergency_authority"), Minor21)
	for name, c := range map[string]struct {
		ref  AuthorityRef
		want error
	}{
		"volume not in Volumes": {otherVolume, ErrValue},
		"hash over the object":  {wholeObjectHash, ErrRefMismatch},
		"length mismatch":       {wrongLength, ErrRefMismatch},
		"tag 2":                 {emergencyTag, ErrUnsupportedTag},
	} {
		if _, err := CheckNormal3Authority(c.ref, object); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
	corrupt := append([]byte(nil), object...)
	corrupt[len(corrupt)-1] ^= 1
	if _, err := CheckNormal3Authority(ref, corrupt); err == nil {
		t.Error("corrupt object accepted")
	}
}
