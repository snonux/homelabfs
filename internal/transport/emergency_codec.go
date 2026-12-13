package transport

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Emergency protocol 2.x representation (EM08): the HFSWIRE2 Hello, its
// HFST 2.x HELLO carrier (Versioning rule 2) and the E2 messages kinds 1-5
// (Emergency-format "Reader, transport, boot and whole-unit migration gates"
// and "Transport and objects in 2.1"). Representation only: no Endpoint
// sends or accepts these bytes, decoding is not authorization, and a
// transferred frame or object is checked only for its exact family magic and
// version; its strict decoder runs at the receiver. 2.0 composes with v1
// normal history, 2.1 with normal3 only (Emergency-format D1).

const (
	// MaxEmergencyMessage caps an E2 message length (kind, reserved, body).
	MaxEmergencyMessage = 8 << 20
	// emergencyFrameOverhead is the HFST header plus the E2 length field.
	emergencyFrameOverhead = HeaderSize + 4
	emergencyMagic         = "HFSWIRE2"
	emergencyMajor         = 2
	normalRefSize          = 178
	normalRefKeySize       = 112 // OriginStream || sequence
	maxEmergencyArray      = 4096
	maxVector              = 64
	maxConflicts           = 64
)

// Hello session modes (EM08 decision): the 2.0 payload modes; 2.1 has no
// normal-mode E2 frames (D5), so a 2.1 Hello is always mode emergency.
const (
	EmergencyModeNormal    uint8 = 1
	EmergencyModeEmergency uint8 = 2
)

// EmergencyHello is the HFSWIRE2 Hello. Major, Minor and Features must form
// one supported compat descriptor (2.0 features 1, 2.1 features 3).
type EmergencyHello struct {
	Major, Minor   uint16
	Features       uint64
	Cluster, Run   emergency.UUID
	Node           emergency.NodeLaunch
	Control        emergency.ObjectRef  // kind 4
	Grant          *emergency.ObjectRef // kind 6
	Mode           uint8
	MaximumMessage uint32
}

// Descriptor returns the version part negotiated by internal/compat. Its
// compat.Encode bytes are the Hello's first 20 bytes.
func (h EmergencyHello) Descriptor() compat.Descriptor {
	return compat.Descriptor{Family: compat.FamilyEmergency, Major: h.Major, Minor: h.Minor, Features: h.Features}
}

// EncodeEmergencyHello returns the exact Hello bytes (144, or 182 with grant).
func EncodeEmergencyHello(h EmergencyHello) ([]byte, error) {
	w := &e2w{}
	w.raw([]byte(emergencyMagic))
	w.u16(h.Major)
	w.u16(h.Minor)
	w.u64(h.Features)
	w.uuid(h.Cluster)
	w.uuid(h.Run)
	w.uuid(h.Node.Node)
	w.uuid(h.Node.Incarnation)
	w.uuid(h.Node.Launch)
	w.raw(h.Control.Encode())
	w.flag(h.Grant != nil)
	if h.Grant != nil {
		w.raw(h.Grant.Encode())
	}
	w.u8(h.Mode)
	w.u32(h.MaximumMessage)
	if _, err := DecodeEmergencyHello(w.b); err != nil {
		return nil, err
	}
	return w.b, nil
}

// DecodeEmergencyHello strictly decodes one Hello with exact consumption.
func DecodeEmergencyHello(b []byte) (EmergencyHello, error) {
	r := &e2r{b: b}
	if !bytes.Equal(r.take(8), []byte(emergencyMagic)) {
		return EmergencyHello{}, errors.New("emergency hello magic")
	}
	h := EmergencyHello{Major: r.u16(), Minor: r.u16(), Features: r.u64()}
	if r.err == nil && !compat.Supported(h.Descriptor()) {
		return EmergencyHello{}, fmt.Errorf("unsupported emergency hello %d.%d features %d", h.Major, h.Minor, h.Features)
	}
	h.Cluster, h.Run = r.uuid(true), r.uuid(true)
	h.Node = emergency.NodeLaunch{Node: r.uuid(true), Incarnation: r.uuid(true), Launch: r.uuid(true)}
	h.Control = r.objectRef(emergency.KindControl)
	if r.flag() {
		g := r.objectRef(emergency.KindGrant)
		h.Grant = &g
	}
	h.Mode, h.MaximumMessage = r.u8(), r.u32()
	if h.Mode != EmergencyModeEmergency && (h.Minor != 0 || h.Mode != EmergencyModeNormal) {
		r.fail("emergency hello mode %d", h.Mode)
	}
	if h.MaximumMessage < 1 || h.MaximumMessage > MaxEmergencyMessage {
		r.fail("emergency hello maximum_message %d", h.MaximumMessage)
	}
	if err := r.finish(); err != nil {
		return EmergencyHello{}, err
	}
	return h, nil
}

// EmergencyGreeting is the HELLO/HELLO_OK body of an HFST 2.x session: the
// 48-byte layout with journal major 2 and the Hello's minor, then the Hello.
type EmergencyGreeting struct {
	Revision uint64
	Limits   Limits
	Cluster  fsapi.UUID
	Hello    EmergencyHello
}

// EncodeEmergencyGreeting returns the exact greeting body.
func EncodeEmergencyGreeting(g EmergencyGreeting) ([]byte, error) {
	h, err := EncodeEmergencyHello(g.Hello)
	if err != nil {
		return nil, err
	}
	b := append(encodeGreeting(greeting{g.Revision, g.Limits, g.Cluster}), h...)
	binary.BigEndian.PutUint16(b, emergencyMajor)
	binary.BigEndian.PutUint16(b[2:], g.Hello.Minor)
	if _, err := DecodeEmergencyGreeting(b); err != nil {
		return nil, err
	}
	return b, nil
}

// DecodeEmergencyGreeting checks the layout, the Hello, the cluster match and
// that the sender's own layout limit can carry its own maximum message.
func DecodeEmergencyGreeting(b []byte) (EmergencyGreeting, error) {
	if len(b) < helloSize {
		return EmergencyGreeting{}, errors.New("emergency greeting length")
	}
	h, err := DecodeEmergencyHello(b[helloSize:])
	if err != nil {
		return EmergencyGreeting{}, err
	}
	if binary.BigEndian.Uint16(b) != emergencyMajor || binary.BigEndian.Uint16(b[2:]) != h.Minor {
		return EmergencyGreeting{}, errors.New("emergency greeting journal version")
	}
	legacy := bytes.Clone(b[:helloSize])
	binary.BigEndian.PutUint16(legacy, 1) // reuse the 1.0 field checks only
	binary.BigEndian.PutUint16(legacy[2:], 0)
	g, err := decodeGreeting(legacy)
	if err != nil {
		return EmergencyGreeting{}, err
	}
	if fsapi.UUID(h.Cluster) != g.cluster {
		return EmergencyGreeting{}, errors.New("emergency hello cluster differs from greeting")
	}
	if uint64(g.limits.Message) < uint64(HeaderSize+len(b)) || uint64(h.MaximumMessage)+emergencyFrameOverhead > uint64(g.limits.Message) {
		return EmergencyGreeting{}, errors.New("emergency greeting limits cannot carry the hello or its maximum message")
	}
	return EmergencyGreeting{g.revision, g.limits, g.cluster, h}, nil
}

// EmergencyMessageCap returns the session's effective E2 cap E =
// min(dialer max, acceptor max, negotiated message limit - 148). Both Hellos
// must carry the exact same descriptor; E < 1 refuses the session.
func EmergencyMessageCap(dialer, acceptor EmergencyHello, negotiated Limits) (uint32, error) {
	if _, err := compat.Intersect(dialer.Descriptor(), acceptor.Descriptor()); err != nil {
		return 0, err
	}
	if negotiated.Message <= emergencyFrameOverhead {
		return 0, errors.New("negotiated limit leaves no emergency message")
	}
	e := min(dialer.MaximumMessage, acceptor.MaximumMessage, negotiated.Message-emergencyFrameOverhead)
	if e < 1 {
		return 0, errors.New("emergency message cap below 1")
	}
	return e, nil
}

// EmergencyKind is an E2 message kind.
type EmergencyKind uint16

const (
	EmergencyFrame   EmergencyKind = 1 // blob<complete frame>
	EmergencyObject  EmergencyKind = 2 // blob<complete Object>
	EmergencyRequest EmergencyKind = 3 // records, objects (2.1: normal objects)
	EmergencyReport  EmergencyKind = 4 // four vectors, missing refs
	EmergencyStatus  EmergencyKind = 5 // StatusBody
)

// EmergencyCode is an E2 status code; every other value is invalid.
type EmergencyCode uint16

const (
	StatusTerminal EmergencyCode = iota
	StatusPending
	StatusIndeterminate
	StatusRetiredID
	StatusIDConflict
	StatusUnsupportedVersion
	StatusUnsupportedNamespace
	StatusUnavailableAuthority
	StatusResourceLimit
)

// RecordRef2 is the tagged RecordRef. Encodings 1 (v1 frame, NORMAL) and 2
// (E2 frame) use Frame; encoding 3 (2.1 only, normal3, NORMAL) uses Normal.
type RecordRef2 struct {
	Encoding, Protection uint8
	Frame                record.FrameRef
	Normal               record.NormalRef
}

// NormalObjectRef names an exact complete HFSNOBJ object (2.1, D2). It is
// the emergency package's type, so both codecs share one set of bounds:
// kind 1 or 2, complete length above 28 and at most record.MaxFrame.
type NormalObjectRef = emergency.NormalObjectRef

// RequestIDV1 is the Journal-format RequestID.
type RequestIDV1 struct {
	Principal     emergency.Principal
	Anchor, Nonce emergency.UUID
	Number        uint64
}

// RequestID2 is the tagged request identity: tag 1 RequestIDV1; tag 2
// cluster || Namespace(registry, serial) || id; tag 3 (2.1 only, D10)
// cluster || NormalNamespace(registry, generation, serial) || id.
type RequestID2 struct {
	Tag                           uint8
	Cluster, Registry, Generation emergency.UUID
	Serial                        uint64
	ID                            RequestIDV1
}

// DecisionRef2 is T(DecisionRef): T(DecisionID) || RecordRef.
type DecisionRef2 struct {
	Coordinator, Generation, Configuration emergency.UUID
	Epoch                                  uint64
	Request                                RequestID2
	Term                                   uint64
	Decision                               RecordRef2
}

// TerminalResult2 is T(TerminalResult). The codec checks shape only (enum
// ranges, nonzero identities, set order). The status-dependent rules of
// Journal-format l.291-294 (committed needs code 0, source, decision, vector
// and visibility; rejected has no decision, visibility or vector; conflicts
// only for code 11) and the owner-stream requirement on the decision ref
// (Journal-format l.158-160) stay with the receiver's semantic validation.
type TerminalResult2 struct {
	Status              uint8
	Code                uint16
	Source, Replacement *fsapi.ObjectID
	Decision            *DecisionRef2
	Committed           record.Vector
	Visibility          *record.Visibility
	Conflicts           []emergency.UUID
}

// StatusBody is message 5.
type StatusBody struct {
	Code                 EmergencyCode
	Request              *RequestID2
	Result               *TerminalResult2
	Historical, Excluded bool
	Control              emergency.ObjectRef // kind 4
}

// EmergencyMessage is one decoded E2 message. Only the fields of its kind
// may be set: Blob (1, 2); Records, Objects, NormalObjects (3, and as the
// missing refs of 4); Received..Applied (4); Status (5).
type EmergencyMessage struct {
	Kind                                  EmergencyKind
	Blob                                  []byte
	Records                               []RecordRef2
	Objects                               []emergency.ObjectRef
	NormalObjects                         []NormalObjectRef
	Received, Durable, Protected, Applied record.Vector
	Status                                *StatusBody
}

// EncodeEmergencyMessage returns length || kind || reserved || body for one
// session minor and effective cap (EmergencyMessageCap).
func EncodeEmergencyMessage(minor uint16, m EmergencyMessage, limit uint32) ([]byte, error) {
	if err := strayFields(minor, m); err != nil {
		return nil, err
	}
	w := &e2w{}
	w.u32(0)
	w.u16(uint16(m.Kind))
	w.u16(0)
	writeMessageBody(w, minor, m)
	if len(w.b)-4 > MaxEmergencyMessage {
		return nil, errors.New("emergency message too large")
	}
	binary.BigEndian.PutUint32(w.b, uint32(len(w.b)-4))
	if _, err := DecodeEmergencyMessage(minor, w.b, limit); err != nil {
		return nil, err
	}
	return w.b, nil
}

// DecodeEmergencyMessage strictly decodes exactly one message under the
// session minor (0 or 1) and effective cap. There is no fragmentation.
func DecodeEmergencyMessage(minor uint16, b []byte, limit uint32) (EmergencyMessage, error) {
	if minor > 1 || limit < 1 || limit > MaxEmergencyMessage {
		return EmergencyMessage{}, fmt.Errorf("emergency minor %d or cap %d", minor, limit)
	}
	r := &e2r{b: b, minor: minor}
	n := r.u32()
	if r.err == nil && (n < 4 || n > limit || uint64(len(b)) != 4+uint64(n)) {
		return EmergencyMessage{}, fmt.Errorf("emergency message length %d", n)
	}
	m := EmergencyMessage{Kind: EmergencyKind(r.u16())}
	if r.u16() != 0 {
		r.fail("emergency message reserved")
	}
	switch m.Kind {
	case EmergencyFrame, EmergencyObject:
		m.Blob = r.transferBlob(m.Kind)
	case EmergencyRequest:
		m.Records, m.Objects, m.NormalObjects = r.recordRefs(), r.objectRefs(), r.normalObjectRefs()
	case EmergencyReport:
		m.Received, m.Durable, m.Protected, m.Applied = r.vector(), r.vector(), r.vector(), r.vector()
		m.Records, m.Objects, m.NormalObjects = r.recordRefs(), r.objectRefs(), r.normalObjectRefs()
	case EmergencyStatus:
		m.Status = r.status()
	default:
		r.fail("emergency message kind %d", m.Kind)
	}
	if err := r.finish(); err != nil {
		return EmergencyMessage{}, err
	}
	return m, nil
}

func strayFields(minor uint16, m EmergencyMessage) error {
	blob := m.Kind == EmergencyFrame || m.Kind == EmergencyObject
	refs := m.Kind == EmergencyRequest || m.Kind == EmergencyReport
	vectors := len(m.Received) + len(m.Durable) + len(m.Protected) + len(m.Applied)
	switch {
	case !blob && m.Blob != nil,
		!refs && len(m.Records)+len(m.Objects)+len(m.NormalObjects) > 0,
		minor == 0 && len(m.NormalObjects) > 0,
		m.Kind != EmergencyReport && vectors > 0,
		(m.Kind == EmergencyStatus) != (m.Status != nil):
		return fmt.Errorf("emergency message kind %d has fields of another kind", m.Kind)
	}
	return nil
}

func writeMessageBody(w *e2w, minor uint16, m EmergencyMessage) {
	switch m.Kind {
	case EmergencyFrame, EmergencyObject:
		w.u32(uint32(len(m.Blob)))
		w.raw(m.Blob)
	case EmergencyRequest:
		w.refs(minor, m)
	case EmergencyReport:
		for _, v := range []record.Vector{m.Received, m.Durable, m.Protected, m.Applied} {
			w.vector(v)
		}
		w.refs(minor, m)
	case EmergencyStatus:
		w.status(m.Status)
	}
}

// transferFamily is one (magic, major, minor) a transferred blob may carry.
// anyMinor passes every minor to the strict decoder, used for HFSNREC whose
// minor is per kind.
type transferFamily struct {
	magic        string
	major, minor uint16
}

const anyMinor = 0xffff

// transferFamilies lists, per kind and session minor, the exact families a
// blob may carry (2.0 over v1 normal history; 2.1 normal3 only, D1).
var transferFamilies = map[EmergencyKind]map[uint16][]transferFamily{
	EmergencyFrame: {
		0: {{"HFSJREC\x00", 1, 0}, {"HFSJREC\x00", 2, 0}},
		1: {{"HFSJREC\x00", 2, 1}, {"HFSNREC\x00", 3, anyMinor}},
	},
	EmergencyObject: {
		0: {{"HFS2OBJ\x00", 2, 0}},
		1: {{"HFS2OBJ\x00", 2, 1}, {"HFSNOBJ\x00", 3, 0}},
	},
}

func (r *e2r) transferBlob(kind EmergencyKind) []byte {
	n := r.u32()
	if r.err == nil && uint64(n) != uint64(len(r.b)-r.off) {
		r.fail("emergency transfer blob length %d", n)
	}
	b := bytes.Clone(r.take(int(n)))
	if r.err != nil {
		return nil
	}
	if len(b) >= 12 {
		major, minor := binary.BigEndian.Uint16(b[8:]), binary.BigEndian.Uint16(b[10:])
		for _, f := range transferFamilies[kind][r.minor] {
			if string(b[:8]) == f.magic && major == f.major && (minor == f.minor || f.minor == anyMinor) {
				return b
			}
		}
	}
	r.fail("emergency transfer blob family or version")
	return nil
}

// recordRef decodes one RecordRef under the session minor and returns its
// set key: encoding || the encoded stream key (no protection, no hash).
func (r *e2r) recordRef() (RecordRef2, []byte) {
	start := r.off
	ref := RecordRef2{Encoding: r.u8(), Protection: r.u8()}
	e, p := ref.Encoding, ref.Protection
	switch {
	case r.minor == 0 && (e == 1 && p == 1 || e == 2 && (p == 1 || p == 2)),
		r.minor == 1 && e == 2 && p == 2:
		ref.Frame = r.frameRef()
		if r.err != nil {
			return RecordRef2{}, nil
		}
		raw := r.b[start:r.off]
		return ref, append([]byte{e}, raw[2:len(raw)-32]...)
	case r.minor == 1 && e == 3 && p == 1:
		raw := r.take(normalRefSize)
		if r.err != nil {
			return RecordRef2{}, nil
		}
		n, err := record.DecodeNormalRef(raw)
		if err != nil {
			r.fail("normal ref: %v", err)
			return RecordRef2{}, nil
		}
		ref.Normal = n
		return ref, append([]byte{e}, raw[:normalRefKeySize]...)
	}
	r.fail("record ref encoding %d protection %d under minor %d", e, p, r.minor)
	return RecordRef2{}, nil
}

func (r *e2r) frameRef() record.FrameRef {
	f := record.FrameRef{StreamKind: r.u8()}
	f.Reporter, f.ReporterIncarnation = r.optionalUUID(), r.optionalUUID()
	owner := f.Reporter == nil && f.ReporterIncarnation == nil
	reporter := f.Reporter != nil && f.ReporterIncarnation != nil
	// Stream kind 1 is the owner stream (no reporter identities), kind 2 a
	// reporter stream (both identities); any other pairing is malformed.
	consistent := f.StreamKind == 1 && owner || f.StreamKind == 2 && reporter
	if r.err == nil && !consistent {
		r.fail("frame ref stream kind %d with reporter identities %v/%v", f.StreamKind, f.Reporter != nil, f.ReporterIncarnation != nil)
	}
	f.Position = r.position()
	if r.err == nil && f.Position.Sequence == 0 {
		r.fail("frame ref sequence zero")
	}
	f.SHA256 = record.Hash(r.hash())
	return f
}

func (r *e2r) optionalUUID() *fsapi.UUID {
	if !r.flag() {
		return nil
	}
	u := fsapi.UUID(r.uuid(true))
	return &u
}

func (r *e2r) recordRefs() []RecordRef2 {
	n := r.count(maxEmergencyArray, 2+99)
	var out []RecordRef2
	var prev []byte
	for i := 0; i < n && r.err == nil; i++ {
		ref, key := r.recordRef()
		if r.err == nil && i > 0 && bytes.Compare(prev, key) >= 0 {
			r.fail("record refs not sorted and unique")
		}
		out, prev = append(out, ref), key
	}
	return out
}

func (r *e2r) objectRef(kind emergency.Kind) emergency.ObjectRef {
	raw := r.take(emergency.ObjectRefLength)
	if r.err != nil {
		return emergency.ObjectRef{}
	}
	ref, err := emergency.DecodeObjectRef(raw)
	if err == nil && kind != 0 {
		err = ref.Expect(kind)
	}
	if err != nil {
		r.fail("object ref: %v", err)
	}
	return ref
}

func (r *e2r) objectRefs() []emergency.ObjectRef {
	n := r.count(maxEmergencyArray, emergency.ObjectRefLength)
	var out []emergency.ObjectRef
	for i := 0; i < n && r.err == nil; i++ {
		out = append(out, r.objectRef(0))
	}
	if r.err == nil {
		if err := emergency.CheckObjectRefSet(out); err != nil {
			r.fail("object refs: %v", err)
		}
	}
	return out
}

// normalObjectRefs is present only under minor 1 (appended in 2.1).
func (r *e2r) normalObjectRefs() []NormalObjectRef {
	if r.minor == 0 {
		return nil
	}
	n := r.count(maxEmergencyArray, 38)
	var out []NormalObjectRef
	for i := 0; i < n && r.err == nil; i++ {
		ref := NormalObjectRef{Kind: r.u16(), Length: r.u32(), SHA256: r.hash()}
		if err := ref.Expect(ref.Kind); r.err == nil && err != nil {
			r.fail("normal object ref: %v", err)
		}
		if i > 0 {
			p := out[i-1]
			if p.Kind > ref.Kind || p.Kind == ref.Kind && bytes.Compare(p.SHA256[:], ref.SHA256[:]) >= 0 {
				r.fail("normal object refs not sorted and unique")
			}
		}
		out = append(out, ref)
	}
	return out
}

func (r *e2r) position() record.Position {
	p := record.Position{Volume: fsapi.UUID(r.uuid(false)), Generation: fsapi.UUID(r.uuid(false)),
		Configuration: fsapi.UUID(r.uuid(false)), Epoch: r.u64(), Sequence: r.u64()}
	if r.err == nil && !p.Valid() {
		r.fail("position identities or epoch")
	}
	return p
}

func (r *e2r) vector() record.Vector {
	n := r.count(maxVector, 64)
	var out record.Vector
	for i := 0; i < n && r.err == nil; i++ {
		p := r.position()
		if i > 0 && bytes.Compare(out[i-1].Volume[:], p.Volume[:]) >= 0 {
			r.fail("vector not sorted by volume")
		}
		out = append(out, p)
	}
	return out
}

func (r *e2r) requestV1() RequestIDV1 {
	id := RequestIDV1{Principal: emergency.Principal{Realm: r.uuid(true)}}
	n := r.u32()
	id.Principal.Subject = bytes.Clone(r.take(int(min(n, emergency.MaxSubject+1))))
	if r.err == nil {
		if err := id.Principal.Validate(); err != nil {
			r.fail("request principal: %v", err)
		}
	}
	id.Anchor, id.Nonce, id.Number = r.uuid(true), r.uuid(true), r.u64()
	if r.err == nil && id.Number == 0 {
		r.fail("request number zero")
	}
	return id
}

func (r *e2r) request2() RequestID2 {
	id := RequestID2{Tag: r.u8()}
	switch {
	case id.Tag == 1:
	case id.Tag == 2:
		id.Cluster, id.Registry, id.Serial = r.uuid(true), r.uuid(true), r.u64()
	case id.Tag == 3 && r.minor == 1:
		id.Cluster, id.Registry, id.Generation, id.Serial = r.uuid(true), r.uuid(true), r.uuid(true), r.u64()
	default:
		r.fail("request id tag %d under minor %d", id.Tag, r.minor)
		return RequestID2{}
	}
	if id.Tag != 1 && id.Serial == 0 {
		r.fail("request namespace serial zero")
	}
	id.ID = r.requestV1()
	return id
}

func (r *e2r) decision() *DecisionRef2 {
	d := &DecisionRef2{Coordinator: r.uuid(true), Generation: r.uuid(true), Configuration: r.uuid(true), Epoch: r.u64()}
	d.Request, d.Term = r.request2(), r.u64()
	if r.err == nil && d.Term == 0 {
		r.fail("decision term zero")
	}
	d.Decision, _ = r.recordRef()
	return d
}

func (r *e2r) objectID() *fsapi.ObjectID {
	if !r.flag() {
		return nil
	}
	return &fsapi.ObjectID{Home: fsapi.UUID(r.uuid(true)), Allocation: fsapi.UUID(r.uuid(true))}
}

func (r *e2r) terminal() *TerminalResult2 {
	t := &TerminalResult2{Status: r.u8(), Code: r.u16()}
	if r.err == nil && (t.Status < 1 || t.Status > 3 || t.Code > 15) {
		r.fail("terminal status %d code %d", t.Status, t.Code)
	}
	t.Source, t.Replacement = r.objectID(), r.objectID()
	if r.flag() {
		t.Decision = r.decision()
	}
	t.Committed = r.vector()
	if r.flag() {
		v := record.Visibility{Affinity: record.AffinityRef{Closure: fsapi.UUID(r.uuid(true)), ManifestVersion: r.u64(), ManifestSHA256: record.Hash(r.hash())}, Generation: r.u64()}
		if r.err == nil && (v.Affinity.ManifestVersion == 0 || v.Generation == 0) {
			r.fail("visibility version or generation zero")
		}
		t.Visibility = &v
	}
	n := r.count(maxConflicts, 16)
	for i := 0; i < n && r.err == nil; i++ {
		u := r.uuid(true)
		if i > 0 && bytes.Compare(t.Conflicts[i-1][:], u[:]) >= 0 {
			r.fail("conflicts not sorted and unique")
		}
		t.Conflicts = append(t.Conflicts, u)
	}
	return t
}

// status decodes message 5. EM08 decision: codes 0-4 classify one request
// and require it; codes 5-8 may omit it.
func (r *e2r) status() *StatusBody {
	s := &StatusBody{Code: EmergencyCode(r.u16())}
	if r.err == nil && s.Code > StatusResourceLimit {
		r.fail("emergency status code %d", s.Code)
	}
	if r.flag() {
		q := r.request2()
		s.Request = &q
	}
	if r.flag() {
		s.Result = r.terminal()
	}
	s.Historical, s.Excluded = r.flag(), r.flag()
	s.Control = r.objectRef(emergency.KindControl)
	switch {
	case r.err != nil:
	case (s.Code == StatusTerminal) != (s.Result != nil):
		r.fail("status code %d with result %v", s.Code, s.Result != nil)
	case s.Code <= StatusIDConflict && s.Request == nil:
		r.fail("status code %d without request", s.Code)
	case s.Excluded && !s.Historical:
		r.fail("excluded status not historical")
	}
	return s
}

// e2r is a bounded big-endian reader with a sticky error.
type e2r struct {
	b     []byte
	off   int
	err   error
	minor uint16
}

func (r *e2r) fail(format string, args ...any) {
	if r.err == nil {
		r.err = fmt.Errorf(format, args...)
	}
}

func (r *e2r) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n < 0 || n > len(r.b)-r.off {
		r.fail("truncated emergency bytes")
		return nil
	}
	v := r.b[r.off : r.off+n]
	r.off += n
	return v
}

func (r *e2r) u8() uint8 {
	if v := r.take(1); v != nil {
		return v[0]
	}
	return 0
}

func (r *e2r) u16() uint16 {
	if v := r.take(2); v != nil {
		return binary.BigEndian.Uint16(v)
	}
	return 0
}

func (r *e2r) u32() uint32 {
	if v := r.take(4); v != nil {
		return binary.BigEndian.Uint32(v)
	}
	return 0
}

func (r *e2r) u64() uint64 {
	if v := r.take(8); v != nil {
		return binary.BigEndian.Uint64(v)
	}
	return 0
}

func (r *e2r) hash() (h [32]byte) {
	copy(h[:], r.take(32))
	return h
}

func (r *e2r) uuid(required bool) (u emergency.UUID) {
	copy(u[:], r.take(16))
	if r.err == nil && required && u.IsZero() {
		r.fail("required uuid is zero")
	}
	return u
}

// flag reads an optional-present or boolean byte, which must be 0 or 1.
func (r *e2r) flag() bool {
	v := r.u8()
	if v > 1 {
		r.fail("flag byte %d", v)
	}
	return v == 1
}

// count reads an array count and refuses it before allocation when it
// exceeds max or cannot fit the remaining bytes at minSize each.
func (r *e2r) count(max, minSize int) int {
	n := r.u32()
	if r.err == nil && (uint64(n) > uint64(max) || uint64(n)*uint64(minSize) > uint64(len(r.b)-r.off)) {
		r.fail("array count %d", n)
	}
	if r.err != nil {
		return 0
	}
	return int(n)
}

func (r *e2r) finish() error {
	if r.err == nil && r.off != len(r.b) {
		r.fail("trailing emergency bytes")
	}
	return r.err
}

// e2w is the matching writer. Validation happens by decoding its output.
type e2w struct{ b []byte }

func (w *e2w) raw(v []byte)                    { w.b = append(w.b, v...) }
func (w *e2w) u8(v uint8)                      { w.b = append(w.b, v) }
func (w *e2w) u16(v uint16)                    { w.b = binary.BigEndian.AppendUint16(w.b, v) }
func (w *e2w) u32(v uint32)                    { w.b = binary.BigEndian.AppendUint32(w.b, v) }
func (w *e2w) u64(v uint64)                    { w.b = binary.BigEndian.AppendUint64(w.b, v) }
func (w *e2w) uuid(v [16]byte)                 { w.raw(v[:]) }
func (w *e2w) flag(v bool)                     { w.u8(uint8(btoi(v))) }
func (w *e2w) count(n int)                     { w.u32(uint32(n)) }
func (w *e2w) hash(v [32]byte)                 { w.raw(v[:]) }
func (w *e2w) objectRef(o emergency.ObjectRef) { w.raw(o.Encode()) }

func btoi(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (w *e2w) refs(minor uint16, m EmergencyMessage) {
	w.count(len(m.Records))
	for _, r := range m.Records {
		w.recordRef(r)
	}
	w.count(len(m.Objects))
	for _, o := range m.Objects {
		w.objectRef(o)
	}
	if minor == 0 {
		return // 2.1 appends the normal-object array; 2.0 has none
	}
	w.count(len(m.NormalObjects))
	for _, n := range m.NormalObjects {
		w.u16(n.Kind)
		w.u32(n.Length)
		w.hash(n.SHA256)
	}
}

func (w *e2w) recordRef(r RecordRef2) {
	w.u8(r.Encoding)
	w.u8(r.Protection)
	if r.Encoding == 3 {
		b, err := record.EncodeNormalRef(r.Normal)
		if err != nil {
			b = nil // the validating decode then fails on the short ref
		}
		w.raw(b)
		return
	}
	f := r.Frame
	w.u8(f.StreamKind)
	w.flag(f.Reporter != nil)
	if f.Reporter != nil {
		w.uuid(*f.Reporter)
	}
	w.flag(f.ReporterIncarnation != nil)
	if f.ReporterIncarnation != nil {
		w.uuid(*f.ReporterIncarnation)
	}
	w.position(f.Position)
	w.hash(f.SHA256)
}

func (w *e2w) position(p record.Position) {
	w.uuid(p.Volume)
	w.uuid(p.Generation)
	w.uuid(p.Configuration)
	w.u64(p.Epoch)
	w.u64(p.Sequence)
}

func (w *e2w) vector(v record.Vector) {
	w.count(len(v))
	for _, p := range v {
		w.position(p)
	}
}

func (w *e2w) requestV1(id RequestIDV1) {
	w.uuid(id.Principal.Realm)
	w.count(len(id.Principal.Subject))
	w.raw(id.Principal.Subject)
	w.uuid(id.Anchor)
	w.uuid(id.Nonce)
	w.u64(id.Number)
}

func (w *e2w) request2(id RequestID2) {
	w.u8(id.Tag)
	switch id.Tag {
	case 2:
		w.uuid(id.Cluster)
		w.uuid(id.Registry)
		w.u64(id.Serial)
	case 3:
		w.uuid(id.Cluster)
		w.uuid(id.Registry)
		w.uuid(id.Generation)
		w.u64(id.Serial)
	}
	w.requestV1(id.ID)
}

func (w *e2w) objectID(o *fsapi.ObjectID) {
	w.flag(o != nil)
	if o != nil {
		w.uuid(o.Home)
		w.uuid(o.Allocation)
	}
}

func (w *e2w) terminal(t *TerminalResult2) {
	w.u8(t.Status)
	w.u16(t.Code)
	w.objectID(t.Source)
	w.objectID(t.Replacement)
	w.flag(t.Decision != nil)
	if d := t.Decision; d != nil {
		w.uuid(d.Coordinator)
		w.uuid(d.Generation)
		w.uuid(d.Configuration)
		w.u64(d.Epoch)
		w.request2(d.Request)
		w.u64(d.Term)
		w.recordRef(d.Decision)
	}
	w.vector(t.Committed)
	w.flag(t.Visibility != nil)
	if v := t.Visibility; v != nil {
		w.uuid(v.Affinity.Closure)
		w.u64(v.Affinity.ManifestVersion)
		w.hash(v.Affinity.ManifestSHA256)
		w.u64(v.Generation)
	}
	w.count(len(t.Conflicts))
	for _, c := range t.Conflicts {
		w.uuid(c)
	}
}

func (w *e2w) status(s *StatusBody) {
	w.u16(uint16(s.Code))
	w.flag(s.Request != nil)
	if s.Request != nil {
		w.request2(*s.Request)
	}
	w.flag(s.Result != nil)
	if s.Result != nil {
		w.terminal(s.Result)
	}
	w.flag(s.Historical)
	w.flag(s.Excluded)
	w.objectRef(s.Control)
}
