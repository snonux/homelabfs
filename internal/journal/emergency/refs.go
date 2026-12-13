package emergency

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Format minors. Every tagged codec takes the minor of the enclosing object
// or frame: 2.0 composes with v1 normal history, 2.1 with normal3 only
// (Emergency-format.md D1). A reader never gives one minor's tags to the other.
const (
	Minor20 uint16 = 0
	Minor21 uint16 = 1
)

// Errors of the tagged codecs.
var (
	ErrUnsupportedTag = errors.New("emergency: unsupported tag")
	ErrModeConfusion  = errors.New("emergency: protection does not match the record encoding")
	ErrNoV2Normal     = errors.New("emergency: 2.1 has no v2 normal frames")
)

// RecordRef encodings and protections (l.59-63, D2).
const (
	EncodingV1          uint8 = 1 // exact v1.0 frame (2.0 only)
	EncodingV2          uint8 = 2 // exact E2 frame
	EncodingNormal3     uint8 = 3 // exact normal3 HFSNREC frame (2.1 only)
	ProtectionNormal    uint8 = 1
	ProtectionEmergency uint8 = 2
)

// FrameRef stream kinds (Journal-format l.155-158).
const (
	StreamOwner    uint8 = 1
	StreamReporter uint8 = 2
)

func checkMinor(minor uint16) error {
	if minor != Minor20 && minor != Minor21 {
		return fmt.Errorf("%w: minor %d", ErrVersion, minor)
	}
	return nil
}

// Position = volume || generation || configuration || epoch:u64 ||
// sequence:u64 (Journal-format l.153-154). It names E2 or v1 streams only;
// normal3 state is never a Position (D4).
type Position struct {
	Volume, Generation, Configuration UUID
	Epoch, Sequence                   uint64
}

const positionLen = 3*uuidLen + 16

// validate requires nonzero identities and epoch; a zero sequence is allowed
// only for a prefix position.
func (p Position) validate(prefix bool) error {
	for _, f := range []struct {
		name string
		id   UUID
	}{{"position volume", p.Volume}, {"position generation", p.Generation}, {"position configuration", p.Configuration}} {
		if err := requireUUID(f.name, f.id); err != nil {
			return err
		}
	}
	if p.Epoch == 0 {
		return fmt.Errorf("%w: position epoch 0", ErrValue)
	}
	if !prefix && p.Sequence == 0 {
		return fmt.Errorf("%w: frame position sequence 0", ErrValue)
	}
	return nil
}

// FrameRefV1 is the exact shared v1 FrameRef. Stream kind 1 (owner) has no
// reporter; kind 2 (reporter evidence) has both reporter and incarnation.
// Absent optionals are the zero UUID here and are encoded as absent.
type FrameRefV1 struct {
	StreamKind          uint8
	Reporter            UUID
	ReporterIncarnation UUID
	Position            Position
	SHA256              [32]byte
}

func (f FrameRefV1) validate() error {
	switch f.StreamKind {
	case StreamOwner:
		if !f.Reporter.IsZero() || !f.ReporterIncarnation.IsZero() {
			return fmt.Errorf("%w: owner frame ref with a reporter", ErrValue)
		}
	case StreamReporter:
		if f.Reporter.IsZero() || f.ReporterIncarnation.IsZero() {
			return fmt.Errorf("%w: reporter frame ref without reporter and incarnation", ErrZeroUUID)
		}
	default:
		return fmt.Errorf("%w: stream kind %d", ErrValue, f.StreamKind)
	}
	return f.Position.validate(false)
}

// RecordRef is the tagged frame reference. Encodings 1 and 2 carry Frame,
// encoding 3 carries Normal (the exact 178-byte normal3 NormalRef).
type RecordRef struct {
	Encoding   uint8
	Protection uint8
	Frame      FrameRefV1
	Normal     record.NormalRef
}

// checkRecordTags applies the encoding/protection table of the minor. It
// runs before the body is decoded.
func checkRecordTags(encoding, protection uint8, minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if protection != ProtectionNormal && protection != ProtectionEmergency {
		return fmt.Errorf("%w: protection %d", ErrUnsupportedTag, protection)
	}
	switch {
	case minor == Minor20 && encoding == EncodingV1:
		if protection != ProtectionNormal {
			return ErrModeConfusion
		}
	case encoding == EncodingV2:
		if minor == Minor21 && protection != ProtectionEmergency {
			return ErrNoV2Normal
		}
	case minor == Minor21 && encoding == EncodingNormal3:
		if protection != ProtectionNormal {
			return ErrModeConfusion
		}
	default:
		return fmt.Errorf("%w: record encoding %d in 2.%d", ErrUnsupportedTag, encoding, minor)
	}
	return nil
}

// Validate checks the tags for the minor and the body shape. Protection is
// validated against the target's envelope and history only by the graph.
func (r RecordRef) Validate(minor uint16) error {
	if err := checkRecordTags(r.Encoding, r.Protection, minor); err != nil {
		return err
	}
	if r.Encoding == EncodingNormal3 {
		_, err := normalRefBytes(r.Normal)
		return err
	}
	return r.Frame.validate()
}

func normalRefBytes(ref record.NormalRef) ([]byte, error) {
	b, err := record.EncodeNormalRef(ref)
	if err != nil {
		return nil, fmt.Errorf("%w: normal ref: %v", ErrValue, err)
	}
	return b, nil
}

// Encode validates r for the minor and returns its canonical bytes.
func (r RecordRef) Encode(minor uint16) ([]byte, error) {
	if err := r.Validate(minor); err != nil {
		return nil, err
	}
	w := &writer{}
	w.u8(r.Encoding)
	w.u8(r.Protection)
	if r.Encoding == EncodingNormal3 {
		b, err := normalRefBytes(r.Normal)
		if err != nil {
			return nil, err
		}
		w.raw(b)
	} else {
		w.frameRef(r.Frame)
	}
	return w.b, nil
}

// DecodeRecordRef decodes exactly one RecordRef of the given minor.
func DecodeRecordRef(b []byte, minor uint16) (RecordRef, error) {
	r := &reader{b: b}
	ref := r.recordRef(minor)
	if err := r.finish(); err != nil {
		return RecordRef{}, err
	}
	return ref, nil
}

// key is the set key: encoding, then the 2.0 frame key (stream kind,
// reporter, incarnation, Position) or the normal3 (OriginStream, sequence).
// Protection, hash, creator and kind are values at that key.
func (r RecordRef) key(minor uint16) ([]byte, []byte, error) {
	full, err := r.Encode(minor)
	if err != nil {
		return nil, nil, err
	}
	if r.Encoding == EncodingNormal3 {
		// encoding || OriginStream (104) || sequence (8)
		return append([]byte{r.Encoding}, full[2:2+112]...), full, nil
	}
	return append([]byte{r.Encoding}, full[2:len(full)-32]...), full, nil
}

// CheckRecordRefSet validates each ref for the minor and enforces the
// RecordRef set order. A changed protection, hash, creator or kind at one
// key is corruption, not a second record.
func CheckRecordRefSet(refs []RecordRef, minor uint16) error {
	if len(refs) > MaxArray {
		return fmt.Errorf("%w: %d record refs", ErrBound, len(refs))
	}
	keys, full := make([][]byte, len(refs)), make([][]byte, len(refs))
	for i, ref := range refs {
		var err error
		if keys[i], full[i], err = ref.key(minor); err != nil {
			return err
		}
	}
	return checkSet(keys, full)
}

// Normal3 object kinds a NormalObjectRef may name (D2).
const (
	NormalObjectAuthority         uint16 = 1
	NormalObjectClosureCheckpoint uint16 = 2
	normalObjectOverhead                 = 28
)

// NormalObjectRef = kind:u16 || length:u32 || sha256:bytes[32] names an
// exact HFSNOBJ object: length is the complete object length and sha256 the
// hash of its payload, the normal3 identity convention (D2).
type NormalObjectRef struct {
	Kind   uint16
	Length uint32
	SHA256 [32]byte
}

// Expect validates the bounds and requires the typed kind.
func (r NormalObjectRef) Expect(kind uint16) error {
	if r.Kind != NormalObjectAuthority && r.Kind != NormalObjectClosureCheckpoint {
		return fmt.Errorf("%w: normal object kind %d", ErrUnknownKind, r.Kind)
	}
	if r.Kind != kind {
		return fmt.Errorf("%w: normal object kind %d, want %d", ErrKindMismatch, r.Kind, kind)
	}
	if r.Length <= normalObjectOverhead || r.Length > record.MaxFrame {
		return fmt.Errorf("%w: normal object length %d", ErrLength, r.Length)
	}
	return nil
}

// AuthorityRef tags (l.64-66, D3).
const (
	AuthorityNormalV1  uint8 = 1 // NormalAuthorityV1 (2.0 only)
	AuthorityEmergency uint8 = 2 // volume || ObjectRef(1)
	AuthorityNormal3   uint8 = 3 // volume || NormalObjectRef(1) (2.1 only)
)

// NormalAuthorityV1 is the exact shared v1 normal Authority. The owner and
// partner are distinct admitted members with their real incarnations.
type NormalAuthorityV1 struct {
	Volume, Generation, Configuration    UUID
	Epoch                                uint64
	Owner, Partner                       UUID
	Members                              []UUID
	CoordinatorTerm                      uint64
	OwnerIncarnation, PartnerIncarnation UUID
}

func (a NormalAuthorityV1) validate() error {
	for _, f := range []struct {
		name string
		id   UUID
	}{
		{"authority volume", a.Volume}, {"authority generation", a.Generation},
		{"authority configuration", a.Configuration}, {"owner", a.Owner}, {"partner", a.Partner},
		{"owner incarnation", a.OwnerIncarnation}, {"partner incarnation", a.PartnerIncarnation},
	} {
		if err := requireUUID(f.name, f.id); err != nil {
			return err
		}
	}
	if a.Epoch == 0 || a.CoordinatorTerm == 0 {
		return fmt.Errorf("%w: authority epoch %d term %d", ErrValue, a.Epoch, a.CoordinatorTerm)
	}
	if len(a.Members) < 3 {
		return fmt.Errorf("%w: authority has %d members", ErrBound, len(a.Members))
	}
	if err := checkUUIDSet("authority member", a.Members, MaxArray); err != nil {
		return err
	}
	if a.Owner == a.Partner || !containsUUID(a.Members, a.Owner) || !containsUUID(a.Members, a.Partner) {
		return fmt.Errorf("%w: owner and partner must be distinct members", ErrValue)
	}
	return nil
}

func containsUUID(set []UUID, u UUID) bool {
	for _, v := range set {
		if v == u {
			return true
		}
	}
	return false
}

// AuthorityRef is the tagged authority. Tag 1 carries NormalV1; tags 2 and
// 3 carry VolumeID plus Emergency (an ObjectRef of kind 1) or Normal3 (a
// NormalObjectRef of kind 1). It is not independently executable.
type AuthorityRef struct {
	Tag       uint8
	NormalV1  NormalAuthorityV1
	VolumeID  UUID
	Emergency ObjectRef
	Normal3   NormalObjectRef
}

// Volume is the explicit volume the authority selects; authority vectors
// sort uniquely by it.
func (a AuthorityRef) Volume() UUID {
	if a.Tag == AuthorityNormalV1 {
		return a.NormalV1.Volume
	}
	return a.VolumeID
}

func checkAuthorityTag(tag uint8, minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	switch {
	case tag == AuthorityEmergency,
		minor == Minor20 && tag == AuthorityNormalV1,
		minor == Minor21 && tag == AuthorityNormal3:
		return nil
	}
	return fmt.Errorf("%w: authority tag %d in 2.%d", ErrUnsupportedTag, tag, minor)
}

// Validate checks the tag for the minor and the body shape.
func (a AuthorityRef) Validate(minor uint16) error {
	if err := checkAuthorityTag(a.Tag, minor); err != nil {
		return err
	}
	switch a.Tag {
	case AuthorityNormalV1:
		return a.NormalV1.validate()
	case AuthorityEmergency:
		if err := requireUUID("authority volume", a.VolumeID); err != nil {
			return err
		}
		return a.Emergency.Expect(KindEmergencyAuthority)
	default:
		if err := requireUUID("authority volume", a.VolumeID); err != nil {
			return err
		}
		return a.Normal3.Expect(NormalObjectAuthority)
	}
}

// Encode validates a for the minor and returns its canonical bytes.
func (a AuthorityRef) Encode(minor uint16) ([]byte, error) {
	if err := a.Validate(minor); err != nil {
		return nil, err
	}
	w := &writer{}
	w.authorityRef(a)
	return w.b, nil
}

// DecodeAuthorityRef decodes exactly one AuthorityRef of the given minor.
func DecodeAuthorityRef(b []byte, minor uint16) (AuthorityRef, error) {
	r := &reader{b: b}
	a := r.authorityRef(minor)
	if err := r.finish(); err != nil {
		return AuthorityRef{}, err
	}
	return a, a.Validate(minor)
}

// CheckNormal3Authority resolves a tag-3 AuthorityRef against the complete
// HFSNOBJ bytes it names (D3): the object decodes as a normal3 authority,
// its length matches, the hash is NormalAuthorityHash (over the payload) and
// the selected volume is one of its Volumes.
func CheckNormal3Authority(ref AuthorityRef, object []byte) (record.NormalAuthority, error) {
	if ref.Tag != AuthorityNormal3 {
		return record.NormalAuthority{}, fmt.Errorf("%w: authority tag %d is not normal3", ErrUnsupportedTag, ref.Tag)
	}
	if err := ref.Validate(Minor21); err != nil {
		return record.NormalAuthority{}, err
	}
	a, err := record.DecodeNormalAuthority(object)
	if err != nil {
		return record.NormalAuthority{}, fmt.Errorf("%w: normal authority object: %v", ErrValue, err)
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return record.NormalAuthority{}, fmt.Errorf("%w: normal authority hash: %v", ErrValue, err)
	}
	if uint64(ref.Normal3.Length) != uint64(len(object)) || ref.Normal3.SHA256 != [32]byte(hash) {
		return record.NormalAuthority{}, ErrRefMismatch
	}
	for _, v := range a.Volumes {
		if UUID(v.Volume) == ref.VolumeID {
			return a, nil
		}
	}
	return record.NormalAuthority{}, fmt.Errorf("%w: volume %x not in the normal3 authority", ErrValue, ref.VolumeID)
}

// PredecessorAuthority = volume:uuid || authority:AuthorityRef.
type PredecessorAuthority struct {
	Volume    UUID
	Authority AuthorityRef
}

// checkPredecessors enforces one entry per volume of want, sorted by volume,
// each naming its own volume with a tag valid for the minor.
func checkPredecessors(preds []PredecessorAuthority, want []UUID, minor uint16) error {
	if len(preds) != len(want) {
		return fmt.Errorf("%w: %d predecessors for %d volumes", ErrValue, len(preds), len(want))
	}
	for i, p := range preds {
		if err := p.Authority.Validate(minor); err != nil {
			return err
		}
		if p.Volume != want[i] || p.Authority.Volume() != p.Volume {
			return fmt.Errorf("%w: predecessor %d does not select volume %x", ErrValue, i, want[i])
		}
	}
	return nil
}

// ProspectiveRef = index:u16 || descriptor_sha256:bytes[32]: the zero-based
// index into the Plan's successors and the hash of that exact descriptor.
type ProspectiveRef struct {
	Index            uint16
	DescriptorSHA256 [32]byte
}

const prospectiveRefLen = 2 + 32

// ProspectiveOf selects the descriptor bytes at index of a Plan.
func ProspectiveOf(index uint16, descriptor []byte) ProspectiveRef {
	return ProspectiveRef{Index: index, DescriptorSHA256: sha256.Sum256(descriptor)}
}

// Encode returns the 34-byte encoding.
func (p ProspectiveRef) Encode() []byte {
	w := &writer{}
	w.u16(p.Index)
	w.raw(p.DescriptorSHA256[:])
	return w.b
}

// DecodeProspectiveRef decodes exactly one ProspectiveRef.
func DecodeProspectiveRef(b []byte) (ProspectiveRef, error) {
	r := &reader{b: b}
	p := ProspectiveRef{Index: r.u16(), DescriptorSHA256: r.hash()}
	return p, r.finish()
}

// checkProspectiveSet enforces sorted unique indexes.
func checkProspectiveSet(set []ProspectiveRef) error {
	for i := 1; i < len(set); i++ {
		if set[i-1].Index >= set[i].Index {
			return fmt.Errorf("%w: prospective refs not sorted uniquely by index", ErrValue)
		}
	}
	return nil
}

func (w *writer) position(p Position) {
	w.uuid(p.Volume)
	w.uuid(p.Generation)
	w.uuid(p.Configuration)
	w.u64(p.Epoch)
	w.u64(p.Sequence)
}

func (w *writer) optionalUUID(u UUID) {
	if u.IsZero() {
		w.u8(0)
		return
	}
	w.u8(1)
	w.uuid(u)
}

func (w *writer) frameRef(f FrameRefV1) {
	w.u8(f.StreamKind)
	w.optionalUUID(f.Reporter)
	w.optionalUUID(f.ReporterIncarnation)
	w.position(f.Position)
	w.raw(f.SHA256[:])
}

func (w *writer) normalAuthorityV1(a NormalAuthorityV1) {
	w.uuid(a.Volume)
	w.uuid(a.Generation)
	w.uuid(a.Configuration)
	w.u64(a.Epoch)
	w.uuid(a.Owner)
	w.uuid(a.Partner)
	w.uuids(a.Members)
	w.u64(a.CoordinatorTerm)
	w.uuid(a.OwnerIncarnation)
	w.uuid(a.PartnerIncarnation)
}

func (w *writer) normalObjectRef(r NormalObjectRef) {
	w.u16(r.Kind)
	w.u32(r.Length)
	w.raw(r.SHA256[:])
}

// authorityRef writes a validated AuthorityRef.
func (w *writer) authorityRef(a AuthorityRef) {
	w.u8(a.Tag)
	switch a.Tag {
	case AuthorityNormalV1:
		w.normalAuthorityV1(a.NormalV1)
	case AuthorityEmergency:
		w.uuid(a.VolumeID)
		w.objectRef(a.Emergency)
	default:
		w.uuid(a.VolumeID)
		w.normalObjectRef(a.Normal3)
	}
}

func (w *writer) positions(set []Position) {
	w.u32(uint32(len(set)))
	for _, p := range set {
		w.position(p)
	}
}

func (w *writer) predecessors(set []PredecessorAuthority) {
	w.u32(uint32(len(set)))
	for _, p := range set {
		w.uuid(p.Volume)
		w.authorityRef(p.Authority)
	}
}

func (w *writer) prospective(set []ProspectiveRef) {
	w.u32(uint32(len(set)))
	for _, p := range set {
		w.raw(p.Encode())
	}
}

func (r *reader) position() Position {
	return Position{Volume: r.uuid(), Generation: r.uuid(), Configuration: r.uuid(), Epoch: r.u64(), Sequence: r.u64()}
}

// optionalUUID reads a strict 0/1 presence byte.
func (r *reader) optionalUUID() UUID {
	switch r.u8() {
	case 0:
		return UUID{}
	case 1:
		u := r.uuid()
		if r.err == nil && u.IsZero() {
			r.err = fmt.Errorf("%w: present optional UUID", ErrZeroUUID)
		}
		return u
	}
	if r.err == nil {
		r.err = fmt.Errorf("%w: optional presence byte", ErrValue)
	}
	return UUID{}
}

func (r *reader) frameRef() FrameRefV1 {
	return FrameRefV1{
		StreamKind: r.u8(), Reporter: r.optionalUUID(), ReporterIncarnation: r.optionalUUID(),
		Position: r.position(), SHA256: r.hash(),
	}
}

// recordRef reads one RecordRef, checking the tags before the body.
func (r *reader) recordRef(minor uint16) RecordRef {
	ref := RecordRef{Encoding: r.u8(), Protection: r.u8()}
	if r.err != nil {
		return RecordRef{}
	}
	if err := checkRecordTags(ref.Encoding, ref.Protection, minor); err != nil {
		r.err = err
		return RecordRef{}
	}
	if ref.Encoding == EncodingNormal3 {
		b := r.take(record.NormalRefSize)
		if r.err != nil {
			return RecordRef{}
		}
		n, err := record.DecodeNormalRef(b)
		if err != nil {
			r.err = fmt.Errorf("%w: normal ref: %v", ErrValue, err)
			return RecordRef{}
		}
		ref.Normal = n
	} else {
		ref.Frame = r.frameRef()
	}
	if r.err == nil {
		r.err = ref.Validate(minor)
	}
	return ref
}

func (r *reader) normalAuthorityV1() NormalAuthorityV1 {
	a := NormalAuthorityV1{Volume: r.uuid(), Generation: r.uuid(), Configuration: r.uuid(), Epoch: r.u64()}
	a.Owner, a.Partner = r.uuid(), r.uuid()
	a.Members = r.uuids(MaxArray)
	a.CoordinatorTerm = r.u64()
	a.OwnerIncarnation, a.PartnerIncarnation = r.uuid(), r.uuid()
	return a
}

func (r *reader) normalObjectRef() NormalObjectRef {
	return NormalObjectRef{Kind: r.u16(), Length: r.u32(), SHA256: r.hash()}
}

// authorityRef reads one AuthorityRef, checking the tag before the body.
// Body validation is left to the caller.
func (r *reader) authorityRef(minor uint16) AuthorityRef {
	a := AuthorityRef{Tag: r.u8()}
	if r.err != nil {
		return AuthorityRef{}
	}
	if err := checkAuthorityTag(a.Tag, minor); err != nil {
		r.err = err
		return AuthorityRef{}
	}
	switch a.Tag {
	case AuthorityNormalV1:
		a.NormalV1 = r.normalAuthorityV1()
	case AuthorityEmergency:
		a.VolumeID, a.Emergency = r.uuid(), r.objectRef()
	default:
		a.VolumeID, a.Normal3 = r.uuid(), r.normalObjectRef()
	}
	return a
}

// minAuthorityRef is the smallest AuthorityRef (tags 2 and 3).
const minAuthorityRef = 1 + uuidLen + ObjectRefLength

func (r *reader) positions(max int) []Position {
	n := r.count(max, positionLen)
	if n == 0 {
		return nil
	}
	out := make([]Position, n)
	for i := range out {
		out[i] = r.position()
	}
	return out
}

func (r *reader) predecessors(minor uint16) []PredecessorAuthority {
	n := r.count(MaxClosureVolumes, uuidLen+minAuthorityRef)
	if n == 0 {
		return nil
	}
	out := make([]PredecessorAuthority, n)
	for i := range out {
		out[i] = PredecessorAuthority{Volume: r.uuid(), Authority: r.authorityRef(minor)}
	}
	return out
}

func (r *reader) prospective() []ProspectiveRef {
	n := r.count(MaxClosureVolumes, prospectiveRefLen)
	if n == 0 {
		return nil
	}
	out := make([]ProspectiveRef, n)
	for i := range out {
		out[i] = ProspectiveRef{Index: r.u16(), DescriptorSHA256: r.hash()}
	}
	return out
}
