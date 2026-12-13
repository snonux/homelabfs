package emergency

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"testing"
)

func goldenAuthority(t *testing.T) EmergencyAuthority {
	t.Helper()
	ea, err := DecodeEmergencyAuthorityObject(golden(t, "emergency_object"))
	if err != nil {
		t.Fatal(err)
	}
	return ea
}

// TestGoldenEmergencyAuthority decodes the generator's kind-1 object,
// checks its fields and re-encodes it byte for byte, and rebuilds the tag-2
// AuthorityRef vector from it.
func TestGoldenEmergencyAuthority(t *testing.T) {
	raw := golden(t, "emergency_object")
	ea := goldenAuthority(t)
	desc := golden(t, "successor_descriptor")
	if ea.Cluster != fill(1) || ea.Designated != fill(0x44) || ea.Incarnation != fill(0x77) ||
		ea.Launch.Kind != KindLaunchEvidence || ea.Control.Kind != KindControl || ea.Plan.Kind != KindPlan ||
		len(ea.Members) != 3 || len(ea.Histories) != 1 || ea.Histories[0].Epoch != 8 ||
		len(ea.Predecessors) != 1 || ea.Predecessors[0].Authority.Tag != AuthorityNormalV1 ||
		len(ea.Prospective) != 1 || ea.Prospective[0].DescriptorSHA256 != sha256.Sum256(desc) {
		t.Fatalf("decoded %+v", ea)
	}
	back, err := EncodeEmergencyAuthorityObject(ea)
	if err != nil || !bytes.Equal(back, raw) {
		t.Fatalf("object round trip: %v", err)
	}
	ref, err := NewEmergencyAuthorityRef(fill(0x11), raw)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := ref.Encode(Minor20)
	if err != nil || !bytes.Equal(enc, golden(t, "emergency_authority")) {
		t.Fatalf("tag-2 AuthorityRef: %v", err)
	}
	if _, err := NewEmergencyAuthorityRef(fill(0x12), raw); !errors.Is(err, ErrValue) {
		t.Fatalf("ref for a volume outside the closure: %v", err)
	}
	if _, err := DecodeEmergencyAuthority(golden(t, "emergency_object")[20:len(raw)-4], Minor21); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("2.0 payload with a tag-1 predecessor read as 2.1: %v", err)
	}
}

func TestGoldenSuccessorDescriptors(t *testing.T) {
	raw := golden(t, "successor_descriptor")
	d, err := DecodeSuccessorDescriptor(raw, Minor20)
	if err != nil {
		t.Fatal(err)
	}
	if d.Tag != AuthorityEmergency || d.Volume() != fill(0x11) || d.Emergency.Launch != fill(0x78) {
		t.Fatalf("descriptor %+v", d)
	}
	back, err := d.Encode(Minor20)
	if err != nil || !bytes.Equal(back, raw) {
		t.Fatalf("descriptor round trip: %v", err)
	}
	p := ProspectiveOf(0, raw)
	if !bytes.Equal(p.Encode(), golden(t, "prospective_ref")) {
		t.Fatal("prospective_ref mismatch")
	}
	gotP, err := DecodeProspectiveRef(golden(t, "prospective_ref"))
	if err != nil || gotP != p {
		t.Fatalf("decode prospective_ref: %v", err)
	}

	raw3 := golden(t, "v21/normal3_authority_ref")
	d3, err := DecodeSuccessorDescriptor(raw3, Minor21)
	if err != nil || d3.Tag != AuthorityNormal3 || d3.Volume() != fill(0x11) {
		t.Fatalf("tag-3 descriptor %+v %v", d3, err)
	}
	back3, err := d3.Encode(Minor21)
	if err != nil || !bytes.Equal(back3, raw3) {
		t.Fatalf("tag-3 descriptor round trip: %v", err)
	}
	if !bytes.Equal(ProspectiveOf(0, raw3).Encode(), golden(t, "v21/normal3_prospective_ref")) {
		t.Fatal("normal3_prospective_ref mismatch")
	}
	if _, err := DecodeSuccessorDescriptor(golden(t, "normal_authority"), Minor21); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("tag-1 descriptor in 2.1: %v", err)
	}
	if _, err := DecodeSuccessorDescriptor(raw3, Minor20); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("tag-3 descriptor in 2.0: %v", err)
	}
}

// TestSuccessorSet pins per-volume sort and uniqueness of a descriptor set.
func TestSuccessorSet(t *testing.T) {
	d, _ := DecodeSuccessorDescriptor(golden(t, "successor_descriptor"), Minor20)
	v1, _ := DecodeAuthorityRef(golden(t, "normal_authority"), Minor20)
	flat := SuccessorDescriptor{Tag: AuthorityNormalV1, NormalV1: v1.NormalV1}
	if err := CheckSuccessorSet([]SuccessorDescriptor{flat, d}, Minor20); !errors.Is(err, ErrDuplicate) && !errors.Is(err, ErrCorrupt) {
		t.Fatalf("two descriptors for one volume: %v", err)
	}
	other := flat
	other.NormalV1.Volume = fill(0x12)
	if err := CheckSuccessorSet([]SuccessorDescriptor{d, other}, Minor20); err != nil {
		t.Fatalf("sorted set: %v", err)
	}
	if err := CheckSuccessorSet([]SuccessorDescriptor{other, d}, Minor20); !errors.Is(err, ErrUnsorted) {
		t.Fatalf("unsorted set: %v", err)
	}
}

func TestCheckProspective(t *testing.T) {
	ea := goldenAuthority(t)
	desc := golden(t, "successor_descriptor")
	if err := CheckProspective(ea, [][]byte{desc}, fill(0x78), Minor20); err != nil {
		t.Fatal(err)
	}
	d, _ := DecodeSuccessorDescriptor(desc, Minor20)
	d.Emergency.Designated = fill(0x55)
	moved, err := d.Encode(Minor20)
	if err != nil {
		t.Fatal(err)
	}
	outOfRange := ea
	outOfRange.Prospective = []ProspectiveRef{{Index: 1, DescriptorSHA256: ea.Prospective[0].DescriptorSHA256}}
	rehashed := ea
	rehashed.Prospective = []ProspectiveRef{ProspectiveOf(0, moved)}
	for name, c := range map[string]struct {
		ea     EmergencyAuthority
		descs  [][]byte
		launch UUID
		want   error
	}{
		"other launch":                      {ea, [][]byte{desc}, fill(0x79), ErrValue},
		"descriptor bytes changed":          {ea, [][]byte{moved}, fill(0x78), ErrRefMismatch},
		"index outside the plan successors": {outOfRange, [][]byte{desc}, fill(0x78), ErrBound},
		"descriptor disagrees with object":  {rehashed, [][]byte{moved}, fill(0x78), ErrValue},
		"flat normal descriptor selected":   {ProspectiveAuthority(ea, golden(t, "normal_authority")), [][]byte{golden(t, "normal_authority")}, fill(0x78), ErrValue},
	} {
		if err := CheckProspective(c.ea, c.descs, c.launch, Minor20); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
}

// ProspectiveAuthority returns ea selecting descriptor index 0 by hash.
func ProspectiveAuthority(ea EmergencyAuthority, descriptor []byte) EmergencyAuthority {
	ea.Prospective = []ProspectiveRef{ProspectiveOf(0, descriptor)}
	return ea
}

func TestEmergencyAuthorityNegatives(t *testing.T) {
	good := goldenAuthority(t)
	mut := func(f func(*EmergencyAuthority)) EmergencyAuthority {
		ea := good
		ea.Members = append([]UUID(nil), good.Members...)
		ea.Histories = append([]Position(nil), good.Histories...)
		ea.Predecessors = append([]PredecessorAuthority(nil), good.Predecessors...)
		ea.Prospective = append([]ProspectiveRef(nil), good.Prospective...)
		f(&ea)
		return ea
	}
	cases := map[string]struct {
		ea   EmergencyAuthority
		want error
	}{
		"zero cluster":            {mut(func(e *EmergencyAuthority) { e.Cluster = UUID{} }), ErrZeroUUID},
		"two members":             {mut(func(e *EmergencyAuthority) { e.Members = e.Members[:2] }), ErrBound},
		"designated not a member": {mut(func(e *EmergencyAuthority) { e.Designated = fill(0x99) }), ErrValue},
		"history of other volume": {mut(func(e *EmergencyAuthority) { e.Histories[0].Volume = fill(0x12) }), ErrValue},
		"no history":              {mut(func(e *EmergencyAuthority) { e.Histories = nil }), ErrValue},
		"zero history epoch":      {mut(func(e *EmergencyAuthority) { e.Histories[0].Epoch = 0 }), ErrValue},
		"predecessor volume differs from its authority": {mut(func(e *EmergencyAuthority) { e.Predecessors[0].Volume = fill(0x12) }), ErrValue},
		"no predecessor":           {mut(func(e *EmergencyAuthority) { e.Predecessors = nil }), ErrValue},
		"no prospective ref":       {mut(func(e *EmergencyAuthority) { e.Prospective = nil }), ErrValue},
		"launch ref of a control":  {mut(func(e *EmergencyAuthority) { e.Launch.Kind = KindControl }), ErrKindMismatch},
		"control ref of a plan":    {mut(func(e *EmergencyAuthority) { e.Control.Kind = KindPlan }), ErrKindMismatch},
		"plan ref of a control":    {mut(func(e *EmergencyAuthority) { e.Plan.Kind = KindControl }), ErrKindMismatch},
		"closure without volumes":  {mut(func(e *EmergencyAuthority) { e.Closure.Volumes = nil }), ErrBound},
		"duplicate prospective":    {mut(func(e *EmergencyAuthority) { e.Prospective = append(e.Prospective, e.Prospective[0]) }), ErrValue},
		"tag-1 predecessor in 2.1": {good, ErrUnsupportedTag},
	}
	for name, c := range cases {
		minor := Minor20
		if name == "tag-1 predecessor in 2.1" {
			minor = Minor21
		}
		if _, err := EncodeEmergencyAuthority(c.ea, minor); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
	raw := golden(t, "emergency_object")
	payload := raw[20 : len(raw)-4]
	if _, err := DecodeEmergencyAuthority(cat(payload, []byte{0}), Minor20); !errors.Is(err, ErrTrailing) {
		t.Errorf("trailing payload byte: %v", err)
	}
	if _, err := DecodeEmergencyAuthority(payload[:len(payload)-1], Minor20); !errors.Is(err, ErrTruncated) {
		t.Errorf("short payload: %v", err)
	}
	plan, _ := EncodeObject(KindPlan, payload)
	if _, err := DecodeEmergencyAuthorityObject(plan); !errors.Is(err, ErrKindMismatch) {
		t.Errorf("kind-2 envelope: %v", err)
	}
}

// TestEmergencyAuthority21 encodes a 2.1 authority whose predecessor is the
// tag-3 normal3 authority of the 2.1 fixture.
func TestEmergencyAuthority21(t *testing.T) {
	ea := goldenAuthority(t)
	n3, err := DecodeAuthorityRef(golden(t, "v21/normal3_authority_ref"), Minor21)
	if err != nil {
		t.Fatal(err)
	}
	ea.Predecessors = []PredecessorAuthority{{Volume: fill(0x11), Authority: n3}}
	payload, err := EncodeEmergencyAuthority(ea, Minor21)
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeEmergencyAuthority(payload, Minor21)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncodeEmergencyAuthority(back, Minor21)
	if err != nil || !bytes.Equal(again, payload) {
		t.Fatalf("2.1 round trip: %v", err)
	}
	if _, err := DecodeEmergencyAuthority(payload, Minor20); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("2.1 payload read as 2.0: %v", err)
	}
	if _, err := EncodeEmergencyAuthorityObject(ea); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("2.1 authority in a 2.0 envelope: %v", err)
	}
}
