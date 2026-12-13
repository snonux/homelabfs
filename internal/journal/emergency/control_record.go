package emergency

import "fmt"

// Phase is the Control phase (l.468-470).
type Phase uint8

// Control phases. Every other value fails closed.
const (
	PhaseEnrolled        Phase = 0
	PhaseIntent          Phase = 1
	PhaseExcluding       Phase = 2
	PhaseSelecting       Phase = 3
	PhaseLocalDurable    Phase = 4
	PhaseActivating      Phase = 5
	PhaseEmergencyActive Phase = 6
	PhaseExitIntent      Phase = 7
	PhasePairDurable     Phase = 8
	PhaseNormalRequired  Phase = 9
	PhaseExitCommitted   Phase = 10
	PhaseGated           Phase = 11
)

// Control is object kind 4 (l.398, l.468-484), the singleton record that
// the host registry CAS-publishes. Decoding is not authority: continuity
// against the enrolled host binding and the RegistryFrontier, and the
// Emergency predicates behind a phase, are checked by the registry.
type Control struct {
	Registry, Cluster, Run UUID
	Revision               uint64
	Previous               *ObjectRef // kind 4
	Transition             UUID
	Generation, Designated UUID
	Current                *NodeLaunch
	Phase                  Phase
	Plan                   *ObjectRef // kind 2
	Approval               *ObjectRef // kind 5
	NamespaceSerial        uint64
	NamespaceBars          []Namespace
	DenyV1                 uint8
	Grants                 []ObjectRef // kind 6
	Revocations            []ObjectRef // kind 9
	Scope                  Scope
	Evidence               []ObjectRef // kinds 1,3,7,8,10..16,18..20
	Coordination           Coordination
	NormalRequired         []RecordRef
	Exit                   *ObjectRef // kind 17
	Budget                 Budget
}

// controlEvidenceKinds are the evidence kinds a Control may cite (l.476).
var controlEvidenceKinds = map[Kind]bool{
	KindEmergencyAuthority: true, KindSelection: true, KindLossIdentity: true, KindLaunchEvidence: true,
	KindCheckpoint: true, KindArchive: true, KindSnapshot: true, KindRetrieval: true, KindRetention: true,
	KindFinalCut: true, KindExitPrepare: true, KindReplacement: true, KindPublication: true, KindMigration: true,
}

// Validate enforces the Control rules that need no other object.
func (c Control) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"registry", c.Registry}, namedUUID{"cluster", c.Cluster},
		namedUUID{"run", c.Run}, namedUUID{"transition", c.Transition},
		namedUUID{"generation", c.Generation}, namedUUID{"designated", c.Designated}); err != nil {
		return err
	}
	if err := c.checkLineage(); err != nil {
		return err
	}
	if err := checkBars(c.Registry, c.NamespaceSerial, c.NamespaceBars, c.DenyV1); err != nil {
		return err
	}
	if err := c.checkRefs(minor); err != nil {
		return err
	}
	if err := c.Scope.Validate(); err != nil {
		return err
	}
	if err := c.Coordination.validate(minor); err != nil {
		return err
	}
	if err := c.Budget.Validate(); err != nil {
		return err
	}
	return c.Budget.CheckScope(c.Scope)
}

// checkLineage: revision 1 is exactly the ENROLLED genesis with no previous,
// plan, approval, launch, exit or allocated namespace; every later record
// has a previous ref, plan and approval and never looks like ENROLLED.
// EXIT_COMMITTED cites its exit object; only it and GATED may carry one.
func (c Control) checkLineage() error {
	if c.Phase > PhaseGated {
		return fmt.Errorf("%w: control phase %d", ErrValue, c.Phase)
	}
	if c.Revision == 0 {
		return fmt.Errorf("%w: control revision 0", ErrValue)
	}
	genesis := c.Revision == 1
	if genesis != (c.Phase == PhaseEnrolled) || genesis != (c.Previous == nil) {
		return fmt.Errorf("%w: revision %d phase %d previous %v", ErrValue, c.Revision, c.Phase, c.Previous != nil)
	}
	if genesis {
		if c.Plan != nil || c.Approval != nil || c.Current != nil || c.Exit != nil || c.NamespaceSerial != 0 {
			return fmt.Errorf("%w: ENROLLED record with plan, approval, launch, exit or namespace", ErrValue)
		}
		return nil
	}
	if c.Plan == nil || c.Approval == nil {
		return fmt.Errorf("%w: non-genesis control without plan and approval", ErrValue)
	}
	if c.Phase == PhaseExitCommitted && c.Exit == nil {
		return fmt.Errorf("%w: EXIT_COMMITTED without its exit object", ErrValue)
	}
	if c.Exit != nil && c.Phase != PhaseExitCommitted && c.Phase != PhaseGated {
		return fmt.Errorf("%w: exit object in phase %d", ErrValue, c.Phase)
	}
	if c.Current != nil {
		if err := c.Current.Validate(); err != nil {
			return err
		}
		if c.Current.Node != c.Designated {
			return fmt.Errorf("%w: current launch is not the designated node", ErrValue)
		}
	}
	return nil
}

func (c Control) checkRefs(minor uint16) error {
	for _, x := range []struct {
		ref  *ObjectRef
		kind Kind
	}{{c.Previous, KindControl}, {c.Plan, KindPlan}, {c.Approval, KindApproval}, {c.Exit, KindExitCommitted}} {
		if err := expectOptional(x.ref, x.kind); err != nil {
			return err
		}
	}
	if err := checkTypedRefSet(c.Grants, KindGrant); err != nil {
		return err
	}
	if err := checkTypedRefSet(c.Revocations, KindRevocation); err != nil {
		return err
	}
	if err := CheckObjectRefSet(c.Evidence); err != nil {
		return err
	}
	for _, e := range c.Evidence {
		if !controlEvidenceKinds[e.Kind] {
			return fmt.Errorf("%w: control evidence kind %d", ErrKindMismatch, e.Kind)
		}
	}
	return CheckRecordRefSet(c.NormalRequired, minor)
}

// EncodeControl validates c for the minor and returns its payload.
func EncodeControl(c Control, minor uint16) ([]byte, error) {
	if err := c.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(c.Registry)
	w.uuid(c.Cluster)
	w.uuid(c.Run)
	w.u64(c.Revision)
	w.optionalObjectRef(c.Previous)
	w.uuid(c.Transition)
	w.uuid(c.Generation)
	w.uuid(c.Designated)
	w.optionalNodeLaunch(c.Current)
	w.u8(uint8(c.Phase))
	w.optionalObjectRef(c.Plan)
	w.optionalObjectRef(c.Approval)
	w.u64(c.NamespaceSerial)
	w.namespaces(c.NamespaceBars)
	w.u8(c.DenyV1)
	w.objectRefs(c.Grants)
	w.objectRefs(c.Revocations)
	w.scope(c.Scope)
	w.objectRefs(c.Evidence)
	w.coordination(c.Coordination, minor)
	w.recordRefs(c.NormalRequired, minor)
	w.optionalObjectRef(c.Exit)
	w.budget(c.Budget)
	return w.b, w.err
}

// DecodeControl decodes and validates exactly one Control payload.
func DecodeControl(payload []byte, minor uint16) (Control, error) {
	if err := checkMinor(minor); err != nil {
		return Control{}, err
	}
	r := &reader{b: payload}
	c := Control{Registry: r.uuid(), Cluster: r.uuid(), Run: r.uuid(), Revision: r.u64()}
	c.Previous = r.optionalObjectRef()
	c.Transition, c.Generation, c.Designated = r.uuid(), r.uuid(), r.uuid()
	c.Current = r.optionalNodeLaunch()
	c.Phase = Phase(r.u8())
	c.Plan, c.Approval = r.optionalObjectRef(), r.optionalObjectRef()
	c.NamespaceSerial = r.u64()
	c.NamespaceBars = r.namespaces()
	c.DenyV1 = r.u8()
	c.Grants, c.Revocations = r.objectRefs(), r.objectRefs()
	c.Scope = r.scope()
	c.Evidence = r.objectRefs()
	c.Coordination = r.coordination(minor)
	c.NormalRequired = r.recordRefs(minor)
	c.Exit = r.optionalObjectRef()
	c.Budget = r.budget()
	return finishDecode(r, c, Control.Validate, minor)
}

// EncodeControlObject returns the complete kind-4 object of the minor.
func EncodeControlObject(c Control, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindControl, c, minor, EncodeControl)
}

// DecodeControlObject decodes a complete kind-4 object of the minor.
func DecodeControlObject(b []byte, minor uint16) (Control, error) {
	return decodeTypedObject(b, KindControl, minor, DecodeControl)
}
