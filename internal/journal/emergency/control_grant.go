package emergency

import "fmt"

// Grant roles and capability bits (l.516-519).
const (
	GrantDesignatedServing uint8 = 1
	GrantRecoveryOnly      uint8 = 2

	CapRecoveryReceive uint64 = 1 << 0
	CapRecoveryReport  uint64 = 1 << 1
	CapWorkloadServe   uint64 = 1 << 2
	capAll                    = CapRecoveryReceive | CapRecoveryReport | CapWorkloadServe
)

// Revocation reasons (l.524).
const (
	RevokeAdministrator uint8 = 1
	RevokeRestart       uint8 = 2
	RevokeSuperseded    uint8 = 3
)

// Grant is object kind 6 (l.400, l.516-527). Decoding is not authority: the
// singleton's current designated launch, fully activated closure authority
// and one-current-launch rules are checked against current control.
type Grant struct {
	Registry, Cluster, Generation, Grant UUID
	Predecessor                          ObjectRef // kind 4
	Plan                                 ObjectRef // kind 2
	Approval                             ObjectRef // kind 5
	Role                                 uint8
	Launch                               NodeLaunch
	Scope                                Scope
	Source                               UUID
	Capabilities                         uint64
	SessionRevision                      uint64
	Staging                              UUID
	TransferPins                         []RecordRef
	Budget                               Budget
}

// Validate enforces the Grant rules: role 2 has exactly the recovery
// receive and report bits and never workload serve; role 1 has workload
// serve; no other bit; session revisions start at 1.
func (g Grant) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"registry", g.Registry}, namedUUID{"cluster", g.Cluster},
		namedUUID{"generation", g.Generation}, namedUUID{"grant", g.Grant},
		namedUUID{"source", g.Source}, namedUUID{"staging", g.Staging}); err != nil {
		return err
	}
	if err := expectRefs(typedRef{g.Predecessor, KindControl}, typedRef{g.Plan, KindPlan},
		typedRef{g.Approval, KindApproval}); err != nil {
		return err
	}
	switch {
	case g.Capabilities&^capAll != 0:
		return fmt.Errorf("%w: capability bits %#x", ErrValue, g.Capabilities)
	case g.Role == GrantRecoveryOnly && g.Capabilities != CapRecoveryReceive|CapRecoveryReport:
		return fmt.Errorf("%w: recovery-only grant with capabilities %#x", ErrValue, g.Capabilities)
	case g.Role == GrantDesignatedServing && g.Capabilities&CapWorkloadServe == 0:
		return fmt.Errorf("%w: serving grant without workload serve", ErrValue)
	case g.Role != GrantRecoveryOnly && g.Role != GrantDesignatedServing:
		return fmt.Errorf("%w: grant role %d", ErrValue, g.Role)
	}
	if g.SessionRevision == 0 {
		return fmt.Errorf("%w: session revision 0", ErrValue)
	}
	if err := g.Launch.Validate(); err != nil {
		return err
	}
	if err := g.Scope.Validate(); err != nil {
		return err
	}
	if err := CheckRecordRefSet(g.TransferPins, minor); err != nil {
		return err
	}
	if err := g.Budget.Validate(); err != nil {
		return err
	}
	return g.Budget.CheckScope(g.Scope)
}

// EncodeGrant validates g for the minor and returns its payload.
func EncodeGrant(g Grant, minor uint16) ([]byte, error) {
	if err := g.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	for _, u := range []UUID{g.Registry, g.Cluster, g.Generation, g.Grant} {
		w.uuid(u)
	}
	w.objectRef(g.Predecessor)
	w.objectRef(g.Plan)
	w.objectRef(g.Approval)
	w.u8(g.Role)
	w.nodeLaunch(g.Launch)
	w.scope(g.Scope)
	w.uuid(g.Source)
	w.u64(g.Capabilities)
	w.u64(g.SessionRevision)
	w.uuid(g.Staging)
	w.recordRefs(g.TransferPins, minor)
	w.budget(g.Budget)
	return w.b, w.err
}

// DecodeGrant decodes and validates exactly one Grant payload.
func DecodeGrant(payload []byte, minor uint16) (Grant, error) {
	if err := checkMinor(minor); err != nil {
		return Grant{}, err
	}
	r := &reader{b: payload}
	g := Grant{Registry: r.uuid(), Cluster: r.uuid(), Generation: r.uuid(), Grant: r.uuid()}
	g.Predecessor, g.Plan, g.Approval = r.objectRef(), r.objectRef(), r.objectRef()
	g.Role = r.u8()
	g.Launch = r.nodeLaunch()
	g.Scope = r.scope()
	g.Source = r.uuid()
	g.Capabilities, g.SessionRevision = r.u64(), r.u64()
	g.Staging = r.uuid()
	g.TransferPins = r.recordRefs(minor)
	g.Budget = r.budget()
	return finishDecode(r, g, Grant.Validate, minor)
}

// EncodeGrantObject returns the complete kind-6 object of the minor.
func EncodeGrantObject(g Grant, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindGrant, g, minor, EncodeGrant)
}

// DecodeGrantObject decodes a complete kind-6 object of the minor.
func DecodeGrantObject(b []byte, minor uint16) (Grant, error) {
	return decodeTypedObject(b, KindGrant, minor, DecodeGrant)
}

// Revocation is object kind 9 (l.403). Revocations never expire or
// disappear at exit; the old launch stays barred.
type Revocation struct {
	Registry, Cluster, Generation UUID
	Grant                         ObjectRef // kind 6
	Predecessor                   ObjectRef // kind 4
	Plan                          ObjectRef // kind 2
	Approval                      ObjectRef // kind 5
	SessionRevision               uint64
	Reason                        uint8
	ExcludedLaunch                NodeLaunch
	Evidence                      ObjectRef // kind 8
}

// Validate enforces the Revocation shape: a known reason and session
// revisions above the first grant's revision 1.
func (v Revocation) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"registry", v.Registry}, namedUUID{"cluster", v.Cluster},
		namedUUID{"generation", v.Generation}); err != nil {
		return err
	}
	if err := expectRefs(typedRef{v.Grant, KindGrant}, typedRef{v.Predecessor, KindControl},
		typedRef{v.Plan, KindPlan}, typedRef{v.Approval, KindApproval},
		typedRef{v.Evidence, KindLaunchEvidence}); err != nil {
		return err
	}
	if v.Reason < RevokeAdministrator || v.Reason > RevokeSuperseded {
		return fmt.Errorf("%w: revocation reason %d", ErrValue, v.Reason)
	}
	if v.SessionRevision < 2 {
		return fmt.Errorf("%w: revocation session revision %d", ErrValue, v.SessionRevision)
	}
	return v.ExcludedLaunch.Validate()
}

// EncodeRevocation validates v for the minor and returns its payload.
func EncodeRevocation(v Revocation, minor uint16) ([]byte, error) {
	if err := v.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(v.Registry)
	w.uuid(v.Cluster)
	w.uuid(v.Generation)
	for _, ref := range []ObjectRef{v.Grant, v.Predecessor, v.Plan, v.Approval} {
		w.objectRef(ref)
	}
	w.u64(v.SessionRevision)
	w.u8(v.Reason)
	w.nodeLaunch(v.ExcludedLaunch)
	w.objectRef(v.Evidence)
	return w.b, w.err
}

// DecodeRevocation decodes and validates exactly one Revocation payload.
func DecodeRevocation(payload []byte, minor uint16) (Revocation, error) {
	if err := checkMinor(minor); err != nil {
		return Revocation{}, err
	}
	r := &reader{b: payload}
	v := Revocation{Registry: r.uuid(), Cluster: r.uuid(), Generation: r.uuid()}
	v.Grant, v.Predecessor, v.Plan, v.Approval = r.objectRef(), r.objectRef(), r.objectRef(), r.objectRef()
	v.SessionRevision = r.u64()
	v.Reason = r.u8()
	v.ExcludedLaunch = r.nodeLaunch()
	v.Evidence = r.objectRef()
	return finishDecode(r, v, Revocation.Validate, minor)
}

// EncodeRevocationObject returns the complete kind-9 object of the minor.
func EncodeRevocationObject(v Revocation, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindRevocation, v, minor, EncodeRevocation)
}

// DecodeRevocationObject decodes a complete kind-9 object of the minor.
func DecodeRevocationObject(b []byte, minor uint16) (Revocation, error) {
	return decodeTypedObject(b, KindRevocation, minor, DecodeRevocation)
}
