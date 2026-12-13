package emergency

import (
	"bytes"
	"fmt"
)

// FinalCut is object kind 15 (l.658): the finite cut B after closure
// admission freeze. Both actual prospective nodes durably hold its complete
// graph; their PairReceipts reference earlier checkpoints at B, which never
// reference FinalCut. In 2.1 its authorities are tag 2 and the cut names
// emergency streams only.
type FinalCut struct {
	Exit         UUID
	Plan         ObjectRef // kind 2
	Control      ObjectRef // kind 4
	Cut          []Position
	Closures     []ClosureKey
	Authorities  []AuthorityRef
	Receipts     []PairReceipt
	Obligations  []Obligation
	Fences       []ObjectRef // kind 8
	Coordination Coordination
}

// Validate enforces the FinalCut rules that need no other object: closures
// as in a Scope (one version per closure, volumes in one closure), one
// authority and one cut position per closure volume, an owner and a peer
// receipt for each closure's checkpoint, obligations one per replica.
func (f FinalCut) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUID("exit", f.Exit); err != nil {
		return err
	}
	if err := expectRefs(typedRef{f.Plan, KindPlan}, typedRef{f.Control, KindControl}); err != nil {
		return err
	}
	vols, err := closureVolumes(f.Closures)
	if err != nil {
		return err
	}
	tag := uint8(0)
	if minor == Minor21 {
		tag = AuthorityEmergency
	}
	if err := checkAuthorityVector("final cut", f.Authorities, vols, tag, minor); err != nil {
		return err
	}
	if err := checkVector("final cut", f.Cut, vols); err != nil {
		return err
	}
	if err := checkPairReceipts(f.Receipts, len(f.Closures), minor); err != nil {
		return err
	}
	if err := checkObligationSet(f.Obligations, minor); err != nil {
		return err
	}
	if err := checkTypedRefSet(f.Fences, KindLaunchEvidence); err != nil {
		return err
	}
	return f.Coordination.validate(minor)
}

// closureVolumes validates a nonempty closure set with the Scope rules and
// returns all its volumes sorted by UUID.
func closureVolumes(closures []ClosureKey) ([]UUID, error) {
	if len(closures) == 0 {
		return nil, fmt.Errorf("%w: no closures", ErrValue)
	}
	if err := (Scope{Closures: closures}).Validate(); err != nil {
		return nil, err
	}
	var vols []UUID
	for _, k := range closures {
		vols = append(vols, k.Volumes...)
	}
	sortUUIDs(vols)
	return vols, nil
}

// EncodeFinalCut validates f for the minor and returns its payload.
func EncodeFinalCut(f FinalCut, minor uint16) ([]byte, error) {
	if err := f.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(f.Exit)
	w.objectRef(f.Plan)
	w.objectRef(f.Control)
	w.positions(f.Cut)
	w.closureKeys(f.Closures)
	w.authorityRefs(f.Authorities)
	w.pairReceipts(f.Receipts, minor)
	w.obligations(f.Obligations, minor)
	w.objectRefs(f.Fences)
	w.coordination(f.Coordination, minor)
	return w.b, w.err
}

// DecodeFinalCut decodes and validates exactly one FinalCut payload.
func DecodeFinalCut(payload []byte, minor uint16) (FinalCut, error) {
	if err := checkMinor(minor); err != nil {
		return FinalCut{}, err
	}
	r := &reader{b: payload}
	f := FinalCut{Exit: r.uuid(), Plan: r.objectRef(), Control: r.objectRef()}
	f.Cut = r.positions(MaxClosureVolumes * MaxClosures)
	f.Closures = r.closureKeys()
	f.Authorities = r.authorityRefs(minor, MaxClosureVolumes*MaxClosures)
	f.Receipts = r.pairReceipts(minor)
	f.Obligations = r.obligations(minor)
	f.Fences = r.objectRefs()
	f.Coordination = r.coordination(minor)
	return finishDecode(r, f, FinalCut.Validate, minor)
}

// EncodeFinalCutObject returns the complete kind-15 object of the minor.
func EncodeFinalCutObject(f FinalCut, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindFinalCut, f, minor, EncodeFinalCut)
}

// DecodeFinalCutObject decodes a complete kind-15 object of the minor.
func DecodeFinalCutObject(b []byte, minor uint16) (FinalCut, error) {
	return decodeTypedObject(b, KindFinalCut, minor, DecodeFinalCut)
}

// ExitPrepare is object kind 16 (l.659). Successors are the normal exit
// authorities: tag 1 (distinct real owner/partner) in 2.0, tag 3 normal3
// closure authorities in 2.1 (D7). 2.1 inserts barred after unavailable:
// exactly S minus the pair's nodes, which needs the resolved authority.
type ExitPrepare struct {
	Exit         UUID
	Plan         ObjectRef // kind 2
	Final        ObjectRef // kind 15
	Successors   []AuthorityRef
	Coordination Coordination
	Visibility   []Visibility
	Unavailable  []UUID
	Barred       []UUID      // 2.1 only
	Grants       []ObjectRef // kind 6
	Revocations  []ObjectRef // kind 9
}

// Validate enforces the ExitPrepare rules that need no other object:
// successors of the minor's normal tag sorted uniquely by volume and
// disjoint from unavailable volumes, visibilities sorted uniquely by
// closure, barred empty in 2.0.
func (e ExitPrepare) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUID("exit", e.Exit); err != nil {
		return err
	}
	if err := expectRefs(typedRef{e.Plan, KindPlan}, typedRef{e.Final, KindFinalCut}); err != nil {
		return err
	}
	if err := e.checkSuccessors(minor); err != nil {
		return err
	}
	if err := e.Coordination.validate(minor); err != nil {
		return err
	}
	if err := checkVisibilitySet(e.Visibility); err != nil {
		return err
	}
	if minor == Minor20 && e.Barred != nil {
		return fmt.Errorf("%w: barred set in 2.0", ErrValue)
	}
	if err := checkUUIDSet("barred", e.Barred, MaxArray); err != nil {
		return err
	}
	if err := checkTypedRefSet(e.Grants, KindGrant); err != nil {
		return err
	}
	return checkTypedRefSet(e.Revocations, KindRevocation)
}

func (e ExitPrepare) checkSuccessors(minor uint16) error {
	tag := AuthorityNormalV1
	if minor == Minor21 {
		tag = AuthorityNormal3
	}
	if len(e.Successors) == 0 || len(e.Successors) > MaxClosureVolumes*MaxClosures {
		return fmt.Errorf("%w: %d successors", ErrBound, len(e.Successors))
	}
	vols := make([]UUID, len(e.Successors))
	for i, a := range e.Successors {
		vols[i] = a.Volume()
	}
	if err := checkAuthorityVector("successor", e.Successors, vols, tag, minor); err != nil {
		return err
	}
	if err := checkUUIDSet("successor volume", vols, MaxClosureVolumes*MaxClosures); err != nil {
		return err
	}
	if err := checkUUIDSet("unavailable volume", e.Unavailable, MaxArray); err != nil {
		return err
	}
	for _, v := range e.Unavailable {
		if containsUUID(vols, v) {
			return fmt.Errorf("%w: volume %x both reopening and unavailable", ErrDuplicate, v)
		}
	}
	return nil
}

func checkVisibilitySet(set []Visibility) error {
	if len(set) > MaxClosures {
		return fmt.Errorf("%w: %d visibilities", ErrBound, len(set))
	}
	for i, v := range set {
		if err := v.validate(); err != nil {
			return err
		}
		if i > 0 && bytes.Compare(set[i-1].Affinity.Closure[:], v.Affinity.Closure[:]) >= 0 {
			return fmt.Errorf("%w: visibilities not sorted uniquely by closure", ErrUnsorted)
		}
	}
	return nil
}

// EncodeExitPrepare validates e for the minor and returns its payload.
func EncodeExitPrepare(e ExitPrepare, minor uint16) ([]byte, error) {
	if err := e.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(e.Exit)
	w.objectRef(e.Plan)
	w.objectRef(e.Final)
	w.authorityRefs(e.Successors)
	w.coordination(e.Coordination, minor)
	w.visibilities(e.Visibility)
	w.uuids(e.Unavailable)
	if minor == Minor21 {
		w.uuids(e.Barred)
	}
	w.objectRefs(e.Grants)
	w.objectRefs(e.Revocations)
	return w.b, w.err
}

// DecodeExitPrepare decodes and validates exactly one ExitPrepare payload.
func DecodeExitPrepare(payload []byte, minor uint16) (ExitPrepare, error) {
	if err := checkMinor(minor); err != nil {
		return ExitPrepare{}, err
	}
	r := &reader{b: payload}
	e := ExitPrepare{Exit: r.uuid(), Plan: r.objectRef(), Final: r.objectRef()}
	e.Successors = r.authorityRefs(minor, MaxClosureVolumes*MaxClosures)
	e.Coordination = r.coordination(minor)
	e.Visibility = r.visibilities()
	e.Unavailable = r.uuids(MaxArray)
	if minor == Minor21 {
		e.Barred = r.uuids(MaxArray)
	}
	e.Grants, e.Revocations = r.objectRefs(), r.objectRefs()
	return finishDecode(r, e, ExitPrepare.Validate, minor)
}

// EncodeExitPrepareObject returns the complete kind-16 object of the minor.
func EncodeExitPrepareObject(e ExitPrepare, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindExitPrepare, e, minor, EncodeExitPrepare)
}

// DecodeExitPrepareObject decodes a complete kind-16 object of the minor.
func DecodeExitPrepareObject(b []byte, minor uint16) (ExitPrepare, error) {
	return decodeTypedObject(b, KindExitPrepare, minor, DecodeExitPrepare)
}

// ExitCommitted is object kind 17 (l.660). It requires the complete pair's
// MODE_INSTALL vector, verified durable at both nodes by its two new
// PairReceipts; partial exit stays gated and never falls back to E
// protection after NORMAL_REQUIRED.
type ExitCommitted struct {
	Exit               UUID
	Prepared           ObjectRef // kind 16
	NormalRequired     []RecordRef
	Receipts           []PairReceipt
	NormalProtection   []RecordRef
	Publications       []ObjectRef // kind 19
	Barriers           []RecordRef
	PredecessorControl ObjectRef // kind 4
}

// Validate enforces the ExitCommitted rules that need no other object:
// a nonempty MODE_INSTALL vector with one E2 frame per volume (mode NORMAL
// (2,1) in 2.0, the emergency stream's (2,2) in 2.1, D7), an owner and a
// peer receipt, normal protection evidence with NORMAL protection
// (encoding 3 in 2.1).
func (e ExitCommitted) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUID("exit", e.Exit); err != nil {
		return err
	}
	if err := expectRefs(typedRef{e.Prepared, KindExitPrepare}, typedRef{e.PredecessorControl, KindControl}); err != nil {
		return err
	}
	if err := checkModeInstall(e.NormalRequired, minor); err != nil {
		return err
	}
	if err := checkPairReceipts(e.Receipts, 0, minor); err != nil {
		return err
	}
	if err := CheckRecordRefSet(e.NormalProtection, minor); err != nil {
		return err
	}
	for _, r := range e.NormalProtection {
		if r.Protection != ProtectionNormal || minor == Minor21 && r.Encoding != EncodingNormal3 {
			return fmt.Errorf("%w: normal protection ref (%d,%d)", ErrModeConfusion, r.Encoding, r.Protection)
		}
	}
	if err := checkTypedRefSet(e.Publications, KindPublication); err != nil {
		return err
	}
	return CheckRecordRefSet(e.Barriers, minor)
}

// checkModeInstall: one MODE_INSTALL owner record per volume, each an E2
// frame (encoding 2) of the minor's protection.
func checkModeInstall(set []RecordRef, minor uint16) error {
	if len(set) == 0 {
		return fmt.Errorf("%w: empty NORMAL_REQUIRED vector", ErrValue)
	}
	if err := CheckRecordRefSet(set, minor); err != nil {
		return err
	}
	protection := ProtectionNormal
	if minor == Minor21 {
		protection = ProtectionEmergency
	}
	seen := make(map[UUID]bool, len(set))
	for _, r := range set {
		if r.Encoding != EncodingV2 || r.Protection != protection || r.Frame.StreamKind != StreamOwner {
			return fmt.Errorf("%w: MODE_INSTALL ref (%d,%d)", ErrModeConfusion, r.Encoding, r.Protection)
		}
		if seen[r.Frame.Position.Volume] {
			return fmt.Errorf("%w: two MODE_INSTALL records of volume %x", ErrDuplicate, r.Frame.Position.Volume)
		}
		seen[r.Frame.Position.Volume] = true
	}
	return nil
}

// EncodeExitCommitted validates e for the minor and returns its payload.
func EncodeExitCommitted(e ExitCommitted, minor uint16) ([]byte, error) {
	if err := e.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(e.Exit)
	w.objectRef(e.Prepared)
	w.recordRefs(e.NormalRequired, minor)
	w.pairReceipts(e.Receipts, minor)
	w.recordRefs(e.NormalProtection, minor)
	w.objectRefs(e.Publications)
	w.recordRefs(e.Barriers, minor)
	w.objectRef(e.PredecessorControl)
	return w.b, w.err
}

// DecodeExitCommitted decodes and validates exactly one ExitCommitted payload.
func DecodeExitCommitted(payload []byte, minor uint16) (ExitCommitted, error) {
	if err := checkMinor(minor); err != nil {
		return ExitCommitted{}, err
	}
	r := &reader{b: payload}
	e := ExitCommitted{Exit: r.uuid(), Prepared: r.objectRef()}
	e.NormalRequired = r.recordRefs(minor)
	e.Receipts = r.pairReceipts(minor)
	e.NormalProtection = r.recordRefs(minor)
	e.Publications = r.objectRefs()
	e.Barriers = r.recordRefs(minor)
	e.PredecessorControl = r.objectRef()
	return finishDecode(r, e, ExitCommitted.Validate, minor)
}

// EncodeExitCommittedObject returns the complete kind-17 object of the minor.
func EncodeExitCommittedObject(e ExitCommitted, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindExitCommitted, e, minor, EncodeExitCommitted)
}

// DecodeExitCommittedObject decodes a complete kind-17 object of the minor.
func DecodeExitCommittedObject(b []byte, minor uint16) (ExitCommitted, error) {
	return decodeTypedObject(b, KindExitCommitted, minor, DecodeExitCommitted)
}
