package emergency

import (
	"bytes"
	"crypto/sha256"
	"fmt"
)

// MembersPerAuthority is the fixed native profile: an emergency authority
// keeps the original three storage members (l.46-47, l.106; D3: R in 2.1).
const MembersPerAuthority = 3

// EmergencyAuthority is object kind 1 (Emergency-format.md l.91-119, D3),
// fields in wire order. Decoding is not authorization: current independent
// control, whole-closure selection/publication and guard coverage are
// verified by the graph, and Launch, Control, Plan and the prospective
// descriptors are resolved there.
type EmergencyAuthority struct {
	Cluster, Run, Generation, Transition UUID
	Designated, Incarnation              UUID
	Launch                               ObjectRef // kind 8 LaunchEvidence
	Closure                              ClosureKey
	Histories                            []Position
	Members                              []UUID
	Predecessors                         []PredecessorAuthority
	Control                              ObjectRef // kind 4, the earlier INTENT
	Plan                                 ObjectRef // kind 2
	Prospective                          []ProspectiveRef
}

// EmergencySuccessor is the tag-2 SuccessorDescriptor body (l.351-354): only
// proposed values and earlier predecessor refs, never serving authority.
type EmergencySuccessor struct {
	Volume, Cluster, Run, Generation, Transition UUID
	Designated, Incarnation, Launch              UUID
	Closure                                      ClosureKey
	Histories                                    []Position
	Members                                      []UUID
	Predecessors                                 []PredecessorAuthority
}

type namedUUID struct {
	name string
	id   UUID
}

func requireUUIDs(fields ...namedUUID) error {
	for _, f := range fields {
		if err := requireUUID(f.name, f.id); err != nil {
			return err
		}
	}
	return nil
}

// checkClosureCore applies the rules EmergencyAuthority and
// EmergencySuccessor share: a valid closure, exactly one history per closure
// volume sorted by volume with a nonzero epoch, the original three members
// with the designated node among them, and one predecessor per volume.
func checkClosureCore(closure ClosureKey, histories []Position, members []UUID, designated UUID, preds []PredecessorAuthority, minor uint16) error {
	if err := closure.Validate(); err != nil {
		return err
	}
	if len(histories) != len(closure.Volumes) {
		return fmt.Errorf("%w: %d histories for %d closure volumes", ErrValue, len(histories), len(closure.Volumes))
	}
	for i, h := range histories {
		if err := h.validate(true); err != nil {
			return err
		}
		if h.Volume != closure.Volumes[i] {
			return fmt.Errorf("%w: history %d is not closure volume %x", ErrValue, i, closure.Volumes[i])
		}
	}
	if len(members) != MembersPerAuthority {
		return fmt.Errorf("%w: %d members, want %d", ErrBound, len(members), MembersPerAuthority)
	}
	if err := checkUUIDSet("member", members, MembersPerAuthority); err != nil {
		return err
	}
	if !containsUUID(members, designated) {
		return fmt.Errorf("%w: designated %x is not a member", ErrValue, designated)
	}
	return checkPredecessors(preds, closure.Volumes, minor)
}

// Validate enforces the object rules for the minor.
func (a EmergencyAuthority) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"cluster", a.Cluster}, namedUUID{"run", a.Run},
		namedUUID{"generation", a.Generation}, namedUUID{"transition", a.Transition},
		namedUUID{"designated", a.Designated}, namedUUID{"incarnation", a.Incarnation}); err != nil {
		return err
	}
	for _, x := range []struct {
		ref  ObjectRef
		kind Kind
	}{{a.Launch, KindLaunchEvidence}, {a.Control, KindControl}, {a.Plan, KindPlan}} {
		if err := x.ref.Expect(x.kind); err != nil {
			return err
		}
	}
	if err := checkClosureCore(a.Closure, a.Histories, a.Members, a.Designated, a.Predecessors, minor); err != nil {
		return err
	}
	// One prospective descriptor per closure volume (descriptors are per
	// volume; decided 2026-12-13 under the owner's delegation).
	if len(a.Prospective) != len(a.Closure.Volumes) {
		return fmt.Errorf("%w: %d prospective refs for %d closure volumes", ErrValue, len(a.Prospective), len(a.Closure.Volumes))
	}
	return checkProspectiveSet(a.Prospective)
}

// EncodeEmergencyAuthority validates a for the minor and returns its payload.
func EncodeEmergencyAuthority(a EmergencyAuthority, minor uint16) ([]byte, error) {
	if err := a.Validate(minor); err != nil {
		return nil, err
	}
	w := &writer{}
	for _, u := range []UUID{a.Cluster, a.Run, a.Generation, a.Transition, a.Designated, a.Incarnation} {
		w.uuid(u)
	}
	w.objectRef(a.Launch)
	w.closureCoreTail(a.Closure, a.Histories, a.Members, a.Predecessors)
	w.objectRef(a.Control)
	w.objectRef(a.Plan)
	w.prospective(a.Prospective)
	return w.b, nil
}

// DecodeEmergencyAuthority decodes and validates exactly one payload of
// the given minor.
func DecodeEmergencyAuthority(payload []byte, minor uint16) (EmergencyAuthority, error) {
	if err := checkMinor(minor); err != nil {
		return EmergencyAuthority{}, err
	}
	r := &reader{b: payload}
	a := EmergencyAuthority{Cluster: r.uuid(), Run: r.uuid(), Generation: r.uuid(), Transition: r.uuid()}
	a.Designated, a.Incarnation = r.uuid(), r.uuid()
	a.Launch = r.objectRef()
	a.Closure, a.Histories, a.Members, a.Predecessors = r.closureCoreTail(minor)
	a.Control, a.Plan = r.objectRef(), r.objectRef()
	a.Prospective = r.prospective()
	if err := r.finish(); err != nil {
		return EmergencyAuthority{}, err
	}
	return a, a.Validate(minor)
}

// EncodeEmergencyAuthorityObject returns the complete 2.0 HFS2OBJ kind-1
// object. The 2.1 envelope (minor 1) belongs to the object envelope codec.
func EncodeEmergencyAuthorityObject(a EmergencyAuthority) ([]byte, error) {
	payload, err := EncodeEmergencyAuthority(a, Minor20)
	if err != nil {
		return nil, err
	}
	return EncodeObject(KindEmergencyAuthority, payload)
}

// DecodeEmergencyAuthorityObject decodes a complete 2.0 kind-1 object.
func DecodeEmergencyAuthorityObject(b []byte) (EmergencyAuthority, error) {
	payload, err := decodeTyped(b, KindEmergencyAuthority)
	if err != nil {
		return EmergencyAuthority{}, err
	}
	return DecodeEmergencyAuthority(payload, Minor20)
}

// NewEmergencyAuthorityRef returns the tag-2 AuthorityRef selecting volume
// of the complete 2.0 kind-1 object. The volume must be in its closure.
func NewEmergencyAuthorityRef(volume UUID, object []byte) (AuthorityRef, error) {
	a, err := DecodeEmergencyAuthorityObject(object)
	if err != nil {
		return AuthorityRef{}, err
	}
	if !containsUUID(a.Closure.Volumes, volume) {
		return AuthorityRef{}, fmt.Errorf("%w: volume %x not in the authority closure", ErrValue, volume)
	}
	ref, err := RefOf(object)
	if err != nil {
		return AuthorityRef{}, err
	}
	return AuthorityRef{Tag: AuthorityEmergency, VolumeID: volume, Emergency: ref}, nil
}

func (s EmergencySuccessor) validate(minor uint16) error {
	if err := requireUUIDs(namedUUID{"successor volume", s.Volume}, namedUUID{"cluster", s.Cluster},
		namedUUID{"run", s.Run}, namedUUID{"generation", s.Generation}, namedUUID{"transition", s.Transition},
		namedUUID{"designated", s.Designated}, namedUUID{"incarnation", s.Incarnation},
		namedUUID{"launch", s.Launch}); err != nil {
		return err
	}
	if err := checkClosureCore(s.Closure, s.Histories, s.Members, s.Designated, s.Predecessors, minor); err != nil {
		return err
	}
	if !containsUUID(s.Closure.Volumes, s.Volume) {
		return fmt.Errorf("%w: successor volume %x not in its closure", ErrValue, s.Volume)
	}
	return nil
}

// SuccessorDescriptor is the tagged Plan successor (l.355-357, D3). Tag 1
// carries NormalV1 (2.0), tag 2 Emergency, tag 3 VolumeID and Normal3 (2.1,
// the same body as AuthorityRef tag 3).
type SuccessorDescriptor struct {
	Tag       uint8
	NormalV1  NormalAuthorityV1
	Emergency EmergencySuccessor
	VolumeID  UUID
	Normal3   NormalObjectRef
}

// Volume is the explicit volume; descriptor sets sort uniquely by it.
func (d SuccessorDescriptor) Volume() UUID {
	switch d.Tag {
	case AuthorityNormalV1:
		return d.NormalV1.Volume
	case AuthorityEmergency:
		return d.Emergency.Volume
	}
	return d.VolumeID
}

// Validate checks the tag for the minor and the body.
func (d SuccessorDescriptor) Validate(minor uint16) error {
	if err := checkAuthorityTag(d.Tag, minor); err != nil {
		return err
	}
	switch d.Tag {
	case AuthorityNormalV1:
		return d.NormalV1.validate()
	case AuthorityEmergency:
		return d.Emergency.validate(minor)
	}
	return AuthorityRef{Tag: AuthorityNormal3, VolumeID: d.VolumeID, Normal3: d.Normal3}.Validate(minor)
}

// Encode validates d for the minor and returns its canonical bytes, the
// input of ProspectiveRef.descriptor_sha256.
func (d SuccessorDescriptor) Encode(minor uint16) ([]byte, error) {
	if err := d.Validate(minor); err != nil {
		return nil, err
	}
	w := &writer{}
	w.u8(d.Tag)
	switch d.Tag {
	case AuthorityNormalV1:
		w.normalAuthorityV1(d.NormalV1)
	case AuthorityEmergency:
		s := d.Emergency
		for _, u := range []UUID{s.Volume, s.Cluster, s.Run, s.Generation, s.Transition, s.Designated, s.Incarnation, s.Launch} {
			w.uuid(u)
		}
		w.closureCoreTail(s.Closure, s.Histories, s.Members, s.Predecessors)
	default:
		w.uuid(d.VolumeID)
		w.normalObjectRef(d.Normal3)
	}
	return w.b, nil
}

// DecodeSuccessorDescriptor decodes and validates exactly one descriptor.
func DecodeSuccessorDescriptor(b []byte, minor uint16) (SuccessorDescriptor, error) {
	r := &reader{b: b}
	d := SuccessorDescriptor{Tag: r.u8()}
	if r.err == nil {
		r.err = checkAuthorityTag(d.Tag, minor)
	}
	if r.err != nil {
		return SuccessorDescriptor{}, r.err
	}
	switch d.Tag {
	case AuthorityNormalV1:
		d.NormalV1 = r.normalAuthorityV1()
	case AuthorityEmergency:
		s := EmergencySuccessor{Volume: r.uuid(), Cluster: r.uuid(), Run: r.uuid(), Generation: r.uuid()}
		s.Transition, s.Designated, s.Incarnation, s.Launch = r.uuid(), r.uuid(), r.uuid(), r.uuid()
		s.Closure, s.Histories, s.Members, s.Predecessors = r.closureCoreTail(minor)
		d.Emergency = s
	default:
		d.VolumeID, d.Normal3 = r.uuid(), r.normalObjectRef()
	}
	if err := r.finish(); err != nil {
		return SuccessorDescriptor{}, err
	}
	return d, d.Validate(minor)
}

// CheckSuccessorSet validates each descriptor and enforces the set order:
// sorted by explicit volume, one per volume.
func CheckSuccessorSet(set []SuccessorDescriptor, minor uint16) error {
	if len(set) > MaxArray {
		return fmt.Errorf("%w: %d descriptors", ErrBound, len(set))
	}
	keys, full := make([][]byte, len(set)), make([][]byte, len(set))
	for i, d := range set {
		b, err := d.Encode(minor)
		if err != nil {
			return err
		}
		v := d.Volume()
		keys[i], full[i] = v[:], b
	}
	return checkSet(keys, full)
}

// CheckProspective verifies that a's prospective refs select, by index and
// exact descriptor hash, tag-2 descriptors of the Plan's successors (the
// exact canonical bytes in Plan order) that match a in every proposed field,
// with launch the actual launch UUID resolved from a's LaunchEvidence, and
// that they cover each closure volume once in order (l.365-375).
func CheckProspective(a EmergencyAuthority, successors [][]byte, launch UUID, minor uint16) error {
	if err := a.Validate(minor); err != nil {
		return err
	}
	for i, p := range a.Prospective {
		if int(p.Index) >= len(successors) {
			return fmt.Errorf("%w: prospective index %d of %d successors", ErrBound, p.Index, len(successors))
		}
		raw := successors[p.Index]
		if sha256.Sum256(raw) != p.DescriptorSHA256 {
			return fmt.Errorf("%w: descriptor %d hash", ErrRefMismatch, p.Index)
		}
		want, err := SuccessorDescriptor{Tag: AuthorityEmergency, Emergency: EmergencySuccessor{
			Volume: a.Closure.Volumes[i], Cluster: a.Cluster, Run: a.Run, Generation: a.Generation,
			Transition: a.Transition, Designated: a.Designated, Incarnation: a.Incarnation, Launch: launch,
			Closure: a.Closure, Histories: a.Histories, Members: a.Members, Predecessors: a.Predecessors,
		}}.Encode(minor)
		if err != nil {
			return err
		}
		if !bytes.Equal(raw, want) {
			return fmt.Errorf("%w: descriptor %d does not match the authority for volume %x", ErrValue, p.Index, a.Closure.Volumes[i])
		}
	}
	return nil
}

// closureCoreTail writes closure || histories || members || predecessors.
func (w *writer) closureCoreTail(k ClosureKey, histories []Position, members []UUID, preds []PredecessorAuthority) {
	w.closureKey(k)
	w.positions(histories)
	w.uuids(members)
	w.predecessors(preds)
}

func (r *reader) closureCoreTail(minor uint16) (ClosureKey, []Position, []UUID, []PredecessorAuthority) {
	k := r.closureKey()
	histories := r.positions(MaxClosureVolumes)
	members := r.uuids(MembersPerAuthority)
	return k, histories, members, r.predecessors(minor)
}
