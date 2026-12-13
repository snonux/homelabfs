package emergency

import "fmt"

// Selection is object kind 3 (l.397; 2.1 changes in the D9 summary table).
// Histories are History in 2.0 and History3 in 2.1, one per closure volume.
type Selection struct {
	Plan         ObjectRef // kind 2
	Control      ObjectRef // kind 4
	Closure      ClosureKey
	Histories    []History  // 2.0
	Histories3   []History3 // 2.1
	NormalProofs []RecordRef
	Affinity     []RecordRef
	Prepares     []RecordRef
	Anchors      []RecordRef
	Homes        []UUID
	Fences       []ObjectRef // kind 8
	Loss         *ObjectRef  // kind 7
	Dependencies []RecordRef
}

// Validate enforces the Selection rules that need no other object. In 2.1
// normal proofs are encoding 3, anchors encoding 2, and affinity and
// prepares are empty (no normal3 transactions).
func (s Selection) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := expectRefs(typedRef{s.Plan, KindPlan}, typedRef{s.Control, KindControl}); err != nil {
		return err
	}
	if err := expectOptional(s.Loss, KindLossIdentity); err != nil {
		return err
	}
	if err := s.Closure.Validate(); err != nil {
		return err
	}
	if err := s.checkHistories(minor); err != nil {
		return err
	}
	for _, set := range [][]RecordRef{s.NormalProofs, s.Affinity, s.Prepares, s.Anchors, s.Dependencies} {
		if err := CheckRecordRefSet(set, minor); err != nil {
			return err
		}
	}
	if minor == Minor21 {
		if err := s.check21Refs(); err != nil {
			return err
		}
	}
	if err := checkUUIDSet("home", s.Homes, MaxArray); err != nil {
		return err
	}
	return checkTypedRefSet(s.Fences, KindLaunchEvidence)
}

func (s Selection) checkHistories(minor uint16) error {
	vols := s.Closure.Volumes
	n := len(s.Histories)
	if minor == Minor20 && s.Histories3 != nil || minor == Minor21 && s.Histories != nil {
		return fmt.Errorf("%w: history type of the other minor", ErrValue)
	}
	if minor == Minor21 {
		n = len(s.Histories3)
	}
	if n != len(vols) {
		return fmt.Errorf("%w: %d histories for %d closure volumes", ErrValue, n, len(vols))
	}
	for i, v := range vols {
		var err error
		got := UUID{}
		if minor == Minor20 {
			err, got = s.Histories[i].validate(), s.Histories[i].Volume
		} else {
			err, got = s.Histories3[i].validate(), s.Histories3[i].Volume
		}
		if err != nil {
			return err
		}
		if got != v {
			return fmt.Errorf("%w: history %d is not closure volume %x", ErrValue, i, v)
		}
	}
	return nil
}

func (s Selection) check21Refs() error {
	if len(s.Affinity) != 0 || len(s.Prepares) != 0 {
		return fmt.Errorf("%w: 2.1 selection with affinity or prepares", ErrValue)
	}
	for _, r := range s.NormalProofs {
		if r.Encoding != EncodingNormal3 {
			return fmt.Errorf("%w: 2.1 normal proof encoding %d", ErrModeConfusion, r.Encoding)
		}
	}
	for _, r := range s.Anchors {
		if r.Encoding != EncodingV2 {
			return fmt.Errorf("%w: 2.1 anchor encoding %d", ErrModeConfusion, r.Encoding)
		}
	}
	return nil
}

// EncodeSelection validates s for the minor and returns its payload.
func EncodeSelection(s Selection, minor uint16) ([]byte, error) {
	if err := s.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.objectRef(s.Plan)
	w.objectRef(s.Control)
	w.closureKey(s.Closure)
	if minor == Minor20 {
		w.u32(uint32(len(s.Histories)))
		for _, h := range s.Histories {
			w.history(h)
		}
	} else {
		w.u32(uint32(len(s.Histories3)))
		for _, h := range s.Histories3 {
			w.history3(h)
		}
	}
	for _, set := range [][]RecordRef{s.NormalProofs, s.Affinity, s.Prepares, s.Anchors} {
		w.recordRefs(set, minor)
	}
	w.uuids(s.Homes)
	w.objectRefs(s.Fences)
	w.optionalObjectRef(s.Loss)
	w.recordRefs(s.Dependencies, minor)
	return w.b, w.err
}

// DecodeSelection decodes and validates exactly one Selection payload.
func DecodeSelection(payload []byte, minor uint16) (Selection, error) {
	if err := checkMinor(minor); err != nil {
		return Selection{}, err
	}
	r := &reader{b: payload}
	s := Selection{Plan: r.objectRef(), Control: r.objectRef(), Closure: r.closureKey()}
	if minor == Minor20 {
		s.Histories = r.histories()
	} else {
		s.Histories3 = r.histories3()
	}
	s.NormalProofs, s.Affinity = r.recordRefs(minor), r.recordRefs(minor)
	s.Prepares, s.Anchors = r.recordRefs(minor), r.recordRefs(minor)
	s.Homes = r.uuids(MaxArray)
	s.Fences = r.objectRefs()
	s.Loss = r.optionalObjectRef()
	s.Dependencies = r.recordRefs(minor)
	return finishDecode(r, s, Selection.Validate, minor)
}

// EncodeSelectionObject returns the complete kind-3 object of the minor.
func EncodeSelectionObject(s Selection, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindSelection, s, minor, EncodeSelection)
}

// DecodeSelectionObject decodes a complete kind-3 object of the minor.
func DecodeSelectionObject(b []byte, minor uint16) (Selection, error) {
	return decodeTypedObject(b, KindSelection, minor, DecodeSelection)
}
