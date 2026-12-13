package emergency

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Identity admission errors. All are returned before any session lookup or
// pathname resolution (Emergency-format.md l.529-606).
var (
	// ErrUnsupportedNamespace is UNSUPPORTED_ID_NAMESPACE: a capability
	// error, not a TerminalResult and not a claim that an old outcome
	// never occurred.
	ErrUnsupportedNamespace = errors.New("emergency: unsupported ID namespace")
	// ErrBarredNamespace refuses registration under a barred or earlier
	// namespace serial.
	ErrBarredNamespace = errors.New("emergency: barred ID namespace")
	// ErrIndeterminate is missing control, frontier, bars, continuity or
	// route/history: report INDETERMINATE, never fall back.
	ErrIndeterminate = errors.New("emergency: identity authority indeterminate")
)

// RequestID2 tags (l.68-70, D10).
const (
	RequestTagV1        uint8 = 1 // untyped RequestIDV1
	RequestTagEmergency uint8 = 2 // cluster || Namespace || RequestIDV1
	RequestTagNormal3   uint8 = 3 // cluster || NormalNamespace || RequestIDV1 (2.1 only)
)

// MaxNamespaceBars caps the barred namespace set; exhaustion blocks
// another loss (l.536).
const MaxNamespaceBars = 64

// Namespace = registry:uuid || serial:u64. Serial starts at 1, never wraps.
type Namespace struct {
	Registry UUID
	Serial   uint64
}

func (n Namespace) validate() error {
	if err := requireUUID("namespace registry", n.Registry); err != nil {
		return err
	}
	if n.Serial == 0 {
		return fmt.Errorf("%w: namespace serial 0", ErrValue)
	}
	return nil
}

// RequestIDV1 is the exact shared v1 RequestID: principal || anchor ||
// session_nonce || number. Numbers start at 1.
type RequestIDV1 struct {
	Principal Principal
	Anchor    UUID
	Nonce     UUID
	Number    uint64
}

func (id RequestIDV1) validate() error {
	if err := id.Principal.Validate(); err != nil {
		return err
	}
	if err := requireUUID("request anchor", id.Anchor); err != nil {
		return err
	}
	if err := requireUUID("request session nonce", id.Nonce); err != nil {
		return err
	}
	if id.Number == 0 {
		return fmt.Errorf("%w: request number 0", ErrValue)
	}
	return nil
}

// RequestID2 is the typed request identity. Tag 1 uses ID only; tag 2 adds
// Cluster and Namespace; tag 3 adds Cluster and Normal (a normal3
// NormalNamespace). The tags are pairwise disjoint even with equal inner
// bytes: equality and canonical bytes include the tag.
type RequestID2 struct {
	Tag       uint8
	Cluster   UUID
	Namespace Namespace
	Normal    record.NormalNamespace
	ID        RequestIDV1
}

func checkRequestTag(tag uint8, minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if tag == RequestTagV1 || tag == RequestTagEmergency || (minor == Minor21 && tag == RequestTagNormal3) {
		return nil
	}
	return fmt.Errorf("%w: request ID tag %d in 2.%d", ErrUnsupportedTag, tag, minor)
}

// Validate checks the tag for the minor and the body shape.
func (id RequestID2) Validate(minor uint16) error {
	if err := checkRequestTag(id.Tag, minor); err != nil {
		return err
	}
	switch id.Tag {
	case RequestTagEmergency:
		if err := requireUUID("request cluster", id.Cluster); err != nil {
			return err
		}
		if err := id.Namespace.validate(); err != nil {
			return err
		}
	case RequestTagNormal3:
		if err := requireUUID("request cluster", id.Cluster); err != nil {
			return err
		}
		if err := requireUUID("normal namespace registry", UUID(id.Normal.Registry)); err != nil {
			return err
		}
		if err := requireUUID("normal namespace generation", UUID(id.Normal.Generation)); err != nil {
			return err
		}
		if id.Normal.Serial == 0 {
			return fmt.Errorf("%w: normal namespace serial 0", ErrValue)
		}
	}
	return id.ID.validate()
}

// Encode validates id for the minor and returns its canonical bytes.
func (id RequestID2) Encode(minor uint16) ([]byte, error) {
	if err := id.Validate(minor); err != nil {
		return nil, err
	}
	w := &writer{}
	w.u8(id.Tag)
	switch id.Tag {
	case RequestTagEmergency:
		w.uuid(id.Cluster)
		w.uuid(id.Namespace.Registry)
		w.u64(id.Namespace.Serial)
	case RequestTagNormal3:
		w.uuid(id.Cluster)
		w.uuid(UUID(id.Normal.Registry))
		w.uuid(UUID(id.Normal.Generation))
		w.u64(id.Normal.Serial)
	}
	w.principal(id.ID.Principal)
	w.uuid(id.ID.Anchor)
	w.uuid(id.ID.Nonce)
	w.u64(id.ID.Number)
	return w.b, nil
}

// DecodeRequestID2 decodes exactly one RequestID2 of the given minor,
// checking the tag before the body.
func DecodeRequestID2(b []byte, minor uint16) (RequestID2, error) {
	r := &reader{b: b}
	id := RequestID2{Tag: r.u8()}
	if r.err == nil {
		r.err = checkRequestTag(id.Tag, minor)
	}
	switch id.Tag {
	case RequestTagEmergency:
		id.Cluster = r.uuid()
		id.Namespace = Namespace{Registry: r.uuid(), Serial: r.u64()}
	case RequestTagNormal3:
		id.Cluster = r.uuid()
		id.Normal = record.NormalNamespace{Registry: record.UUID(r.uuid()), Generation: record.UUID(r.uuid()), Serial: r.u64()}
	}
	id.ID = RequestIDV1{Principal: r.principal(), Anchor: r.uuid(), Nonce: r.uuid(), Number: r.u64()}
	if err := r.finish(); err != nil {
		return RequestID2{}, err
	}
	return id, id.Validate(minor)
}

// IdentityControl is the identity state of the current independent control
// record that admission reads before routing: the enrolled registry, the
// permanent namespace serial frontier, the barred namespaces, deny_v1, and
// whether registry continuity and the anchor's route/history are complete.
type IdentityControl struct {
	Registry   UUID
	Serial     uint64
	Bars       []Namespace
	DenyV1     bool
	Continuity bool
	History    bool
}

// check requires complete control: continuity, history, a registry and
// exactly the bars {(registry, 1) .. (registry, Serial-1)}, sorted. Only a
// loss allocates after serial 1 and each loss bars every earlier serial, so
// a missing bar is a lost frontier, not a live namespace.
func (c IdentityControl) check() error {
	if !c.Continuity {
		return fmt.Errorf("%w: registry continuity lost", ErrIndeterminate)
	}
	if !c.History {
		return fmt.Errorf("%w: anchor route or history missing", ErrIndeterminate)
	}
	if c.Registry.IsZero() {
		return fmt.Errorf("%w: no enrolled registry", ErrIndeterminate)
	}
	want := uint64(0)
	if c.Serial > 0 {
		want = c.Serial - 1
	}
	if want > MaxNamespaceBars || uint64(len(c.Bars)) != want {
		return fmt.Errorf("%w: %d bars below serial %d", ErrIndeterminate, len(c.Bars), c.Serial)
	}
	for i, bar := range c.Bars {
		if bar != (Namespace{Registry: c.Registry, Serial: uint64(i) + 1}) {
			return fmt.Errorf("%w: bar %d is not serial %d of the registry", ErrIndeterminate, i, i+1)
		}
	}
	return nil
}

// emergencyNamespace classifies a tag-2 namespace against complete control:
// nil for the current serial, ErrBarredNamespace for an earlier one and
// ErrUnsupportedNamespace for another registry or a future serial.
func (c IdentityControl) emergencyNamespace(ns Namespace) error {
	switch {
	case ns.Registry != c.Registry:
		return fmt.Errorf("%w: unknown registry %x", ErrUnsupportedNamespace, ns.Registry)
	case ns.Serial > c.Serial:
		return fmt.Errorf("%w: future serial %d above %d", ErrUnsupportedNamespace, ns.Serial, c.Serial)
	case ns.Serial < c.Serial:
		return fmt.Errorf("%w: serial %d below frontier %d", ErrBarredNamespace, ns.Serial, c.Serial)
	}
	return nil
}

// MayRegister is the pure registration predicate (fixture may_register,
// Emergency-format.md first generator). It accepts only a tag-2 identity
// whose namespace is exactly the current serial of the enrolled registry,
// with registry continuity and the anchor's route/history complete, and
// never a barred serial. Tag 1 never registers (new work requires a
// version-2 registration, and after any loss tag 1 is excluded as a
// whole); tag 3 registers only through normal3. It takes no pathname and
// runs before path resolution; a nil result admits only the registration
// lookup, not an effect.
func MayRegister(id RequestID2, c IdentityControl) error {
	if err := id.Validate(Minor21); err != nil {
		return err
	}
	if id.Tag != RequestTagEmergency {
		return fmt.Errorf("%w: registration with tag %d", ErrUnsupportedNamespace, id.Tag)
	}
	if err := c.check(); err != nil {
		return err
	}
	return c.emergencyNamespace(id.Namespace)
}

// NormalIdentity is the normal3 view of a tag-1 or tag-3 identity, with the
// normal3 tags (1 untyped, 2 typed) of NormalRequestID.
type NormalIdentity struct {
	Tag       uint8
	Cluster   UUID
	Namespace record.NormalNamespace
	ID        RequestIDV1
}

// NormalIdentityGate is the normal3 identity namespace set of the routed
// closure (recovery/loss NamespaceSet behind an adapter). AdmitNormal
// returns nil when the set accepts the identity and an error when it is
// barred. The emergency side never interprets normal3 namespaces itself.
type NormalIdentityGate interface {
	AdmitNormal(id NormalIdentity) error
}

// Route is the pre-path routing class of an identity.
type Route uint8

const (
	// RouteCurrent is a tag-2 identity in the current namespace: consult
	// rejection/floor/claim/binding/result, then the mode predicate.
	RouteCurrent Route = iota + 1
	// RouteNormal is a tag-1 or tag-3 identity the normal3 set accepts:
	// existing claims and status under normal rules; never a new
	// emergency registration.
	RouteNormal
	// RouteExcluded is a barred identity: exact preserved result,
	// RETIRED_ID where proved, otherwise INDETERMINATE(EXCLUDED_HISTORY).
	// It never executes or registers.
	RouteExcluded
)

// RouteIdentity classifies id before any lookup or pathname resolution.
// Tag 2 is decided by the emergency control alone and tags 1 and 3 by
// deny_v1 and then the normal3 gate alone, so the E2 and normal3
// namespaces stay disjoint. After an emergency loss deny_v1 bars tags 1
// and 3 (D10). Missing control or gate is ErrIndeterminate; an unknown
// registry or future serial is ErrUnsupportedNamespace.
func RouteIdentity(id RequestID2, c IdentityControl, normal NormalIdentityGate) (Route, error) {
	if err := id.Validate(Minor21); err != nil {
		return 0, err
	}
	if err := c.check(); err != nil {
		return 0, err
	}
	if id.Tag == RequestTagEmergency {
		err := c.emergencyNamespace(id.Namespace)
		if errors.Is(err, ErrBarredNamespace) {
			return RouteExcluded, nil
		}
		if err != nil {
			return 0, err
		}
		return RouteCurrent, nil
	}
	if c.DenyV1 {
		return RouteExcluded, nil
	}
	if normal == nil {
		return 0, fmt.Errorf("%w: no normal3 identity set", ErrIndeterminate)
	}
	view := NormalIdentity{Tag: 1, ID: id.ID}
	if id.Tag == RequestTagNormal3 {
		view = NormalIdentity{Tag: 2, Cluster: id.Cluster, Namespace: id.Normal, ID: id.ID}
	}
	if normal.AdmitNormal(view) != nil {
		return RouteExcluded, nil
	}
	return RouteNormal, nil
}
