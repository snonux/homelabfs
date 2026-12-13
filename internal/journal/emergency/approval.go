package emergency

import "fmt"

// Action is the Plan/Approval action code (Emergency-format.md l.405-406).
type Action uint8

// Defined actions. Every other value fails closed.
const (
	ActionActivate         Action = 1
	ActionActivateWithLoss Action = 2
	ActionAdmit            Action = 3
	ActionRevoke           Action = 4
	ActionExit             Action = 5
	ActionResume           Action = 6
	ActionSupersede        Action = 7
)

// Known reports whether a is a defined action.
func (a Action) Known() bool { return a >= ActionActivate && a <= ActionSupersede }

// Approval is object kind 5 (Emergency-format.md l.399), fields in wire
// order. The codec checks shape only: the signature, key, approver
// privilege, audit ordinal continuity and the time window against a clock
// are verified by the approval consumer, not here.
type Approval struct {
	Registry     UUID
	Cluster      UUID
	Transition   UUID
	Plan         ObjectRef
	Action       Action
	Approver     Principal
	AdminHost    UUID
	AdminBoot    UUID
	UID          uint32
	Connection   UUID
	PolicySHA256 [32]byte
	Nonce        UUID
	NotBefore    Time
	NotAfter     Time
	AuditOrdinal uint64
	KeyID        UUID
	Signature    [64]byte
}

// Validate enforces the field rules: nonzero identities, plan ref of kind 2,
// a known action, a valid approver, valid times with not_before strictly
// before not_after, and audit_ordinal starting at 1.
func (a Approval) Validate() error {
	for _, f := range []struct {
		name string
		id   UUID
	}{
		{"registry", a.Registry}, {"cluster", a.Cluster}, {"transition", a.Transition},
		{"admin_host", a.AdminHost}, {"admin_boot", a.AdminBoot},
		{"connection", a.Connection}, {"nonce", a.Nonce}, {"key_id", a.KeyID},
	} {
		if err := requireUUID("approval "+f.name, f.id); err != nil {
			return err
		}
	}
	if err := a.Plan.Expect(KindPlan); err != nil {
		return err
	}
	if !a.Action.Known() {
		return fmt.Errorf("%w: action %d", ErrValue, a.Action)
	}
	if err := a.Approver.Validate(); err != nil {
		return err
	}
	if err := a.NotBefore.Validate(); err != nil {
		return err
	}
	if err := a.NotAfter.Validate(); err != nil {
		return err
	}
	if !a.NotBefore.Before(a.NotAfter) {
		return fmt.Errorf("%w: approval window is empty", ErrValue)
	}
	if a.AuditOrdinal == 0 {
		return fmt.Errorf("%w: audit_ordinal is zero", ErrValue)
	}
	return nil
}

// EncodeApproval validates a and returns its exact payload bytes.
func EncodeApproval(a Approval) ([]byte, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	w := &writer{}
	w.uuid(a.Registry)
	w.uuid(a.Cluster)
	w.uuid(a.Transition)
	w.objectRef(a.Plan)
	w.u8(uint8(a.Action))
	w.principal(a.Approver)
	w.uuid(a.AdminHost)
	w.uuid(a.AdminBoot)
	w.u32(a.UID)
	w.uuid(a.Connection)
	w.raw(a.PolicySHA256[:])
	w.uuid(a.Nonce)
	w.time(a.NotBefore)
	w.time(a.NotAfter)
	w.u64(a.AuditOrdinal)
	w.uuid(a.KeyID)
	w.raw(a.Signature[:])
	return w.b, nil
}

// DecodeApproval decodes an exact payload and validates it.
func DecodeApproval(payload []byte) (Approval, error) {
	r := &reader{b: payload}
	var a Approval
	a.Registry, a.Cluster, a.Transition = r.uuid(), r.uuid(), r.uuid()
	a.Plan = r.objectRef()
	a.Action = Action(r.u8())
	a.Approver = r.principal()
	a.AdminHost, a.AdminBoot = r.uuid(), r.uuid()
	a.UID = r.u32()
	a.Connection = r.uuid()
	a.PolicySHA256 = r.hash()
	a.Nonce = r.uuid()
	a.NotBefore, a.NotAfter = r.time(), r.time()
	a.AuditOrdinal = r.u64()
	a.KeyID = r.uuid()
	copy(a.Signature[:], r.take(64))
	if err := r.finish(); err != nil {
		return Approval{}, err
	}
	if err := a.Validate(); err != nil {
		return Approval{}, err
	}
	return a, nil
}

// EncodeApprovalObject returns the complete kind-5 object.
func EncodeApprovalObject(a Approval) ([]byte, error) {
	payload, err := EncodeApproval(a)
	if err != nil {
		return nil, err
	}
	return EncodeObject(KindApproval, payload)
}

// DecodeApprovalObject decodes a complete kind-5 object.
func DecodeApprovalObject(b []byte) (Approval, error) {
	payload, err := decodeTyped(b, KindApproval)
	if err != nil {
		return Approval{}, err
	}
	return DecodeApproval(payload)
}
