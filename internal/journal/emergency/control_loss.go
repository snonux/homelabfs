package emergency

import "fmt"

// LossIdentity is object kind 7 (l.401, l.531-546; 2.1 excluded per D4).
// Excluded is 2.0 (array<Position>), Exclusions is 2.1 (array<Exclusion>).
type LossIdentity struct {
	Registry, Cluster, Transition UUID
	Previous                      ObjectRef // kind 4
	Plan                          ObjectRef // kind 2
	Approval                      ObjectRef // kind 5
	Namespace                     Namespace
	RejectV1                      uint8 // fixed 1
	ExcludedNamespaces            []Namespace
	Baseline                      []ObjectRef // kinds 10/11/12
	Excluded                      []Position  // 2.0
	Exclusions                    []Exclusion // 2.1
	UnknownOutcomes               uint8       // fixed 1
	Preserved                     []File
}

// Validate enforces the LossIdentity rules: the new namespace belongs to
// the registry, the excluded namespaces are exactly every earlier serial,
// reject_v1 and unknown_outcomes are 1, baselines have kind 10/11/12 and
// exclusions are one per stream.
func (l LossIdentity) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"registry", l.Registry}, namedUUID{"cluster", l.Cluster},
		namedUUID{"transition", l.Transition}); err != nil {
		return err
	}
	if err := expectRefs(typedRef{l.Previous, KindControl}, typedRef{l.Plan, KindPlan},
		typedRef{l.Approval, KindApproval}); err != nil {
		return err
	}
	if err := l.Namespace.validate(); err != nil {
		return err
	}
	if l.Namespace.Registry != l.Registry {
		return fmt.Errorf("%w: loss namespace of another registry", ErrValue)
	}
	if l.RejectV1 != 1 || l.UnknownOutcomes != 1 {
		return fmt.Errorf("%w: reject_v1 %d unknown_outcomes %d", ErrValue, l.RejectV1, l.UnknownOutcomes)
	}
	if err := checkBars(l.Registry, l.Namespace.Serial, l.ExcludedNamespaces, 1); err != nil {
		return err
	}
	if err := CheckObjectRefSet(l.Baseline); err != nil {
		return err
	}
	for _, b := range l.Baseline {
		if err := checkBaselineKind(b); err != nil {
			return err
		}
	}
	if err := l.checkExcluded(minor); err != nil {
		return err
	}
	return CheckFileSet(l.Preserved)
}

func (l LossIdentity) checkExcluded(minor uint16) error {
	if minor == Minor20 {
		if l.Exclusions != nil {
			return fmt.Errorf("%w: 2.1 exclusions in 2.0", ErrValue)
		}
		return checkPositionSet(l.Excluded, MaxArray, true)
	}
	if l.Excluded != nil {
		return fmt.Errorf("%w: 2.0 positions in 2.1", ErrValue)
	}
	return checkExclusionSet(l.Exclusions)
}

// EncodeLossIdentity validates l for the minor and returns its payload.
func EncodeLossIdentity(l LossIdentity, minor uint16) ([]byte, error) {
	if err := l.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(l.Registry)
	w.uuid(l.Cluster)
	w.uuid(l.Transition)
	w.objectRef(l.Previous)
	w.objectRef(l.Plan)
	w.objectRef(l.Approval)
	w.uuid(l.Namespace.Registry)
	w.u64(l.Namespace.Serial)
	w.u8(l.RejectV1)
	w.namespaces(l.ExcludedNamespaces)
	w.objectRefs(l.Baseline)
	if minor == Minor20 {
		w.positions(l.Excluded)
	} else {
		w.u32(uint32(len(l.Exclusions)))
		for _, e := range l.Exclusions {
			w.exclusion(e)
		}
	}
	w.u8(l.UnknownOutcomes)
	w.files(l.Preserved)
	return w.b, w.err
}

// DecodeLossIdentity decodes and validates exactly one LossIdentity payload.
func DecodeLossIdentity(payload []byte, minor uint16) (LossIdentity, error) {
	if err := checkMinor(minor); err != nil {
		return LossIdentity{}, err
	}
	r := &reader{b: payload}
	l := LossIdentity{Registry: r.uuid(), Cluster: r.uuid(), Transition: r.uuid()}
	l.Previous, l.Plan, l.Approval = r.objectRef(), r.objectRef(), r.objectRef()
	l.Namespace = Namespace{Registry: r.uuid(), Serial: r.u64()}
	l.RejectV1 = r.u8()
	l.ExcludedNamespaces = r.namespaces()
	l.Baseline = r.objectRefs()
	if minor == Minor20 {
		l.Excluded = r.positions(MaxArray)
	} else {
		l.Exclusions = r.exclusions()
	}
	l.UnknownOutcomes = r.u8()
	l.Preserved = r.files()
	return finishDecode(r, l, LossIdentity.Validate, minor)
}

// EncodeLossIdentityObject returns the complete kind-7 object of the minor.
func EncodeLossIdentityObject(l LossIdentity, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindLossIdentity, l, minor, EncodeLossIdentity)
}

// DecodeLossIdentityObject decodes a complete kind-7 object of the minor.
func DecodeLossIdentityObject(b []byte, minor uint16) (LossIdentity, error) {
	return decodeTypedObject(b, KindLossIdentity, minor, DecodeLossIdentity)
}
