package emergency

import "fmt"

// Retention is object kind 14 (l.657). Reclamation needs both this object
// and the full protected journal RETENTION, serialized with transitions,
// checkpoint, restore and GC; the object alone reclaims nothing.
type Retention struct {
	Retention      UUID
	Predecessor    *ObjectRef // kind 14
	Plan           ObjectRef  // kind 2
	Checkpoint     ObjectRef  // kind 10
	Acceptances    []CheckpointAcceptance
	Published      []ObjectRef // kind 19
	ReclaimThrough []Position
	Obligations    []Obligation
	SnapshotPins   []RecordRef
	TransferPins   []RecordRef
	Control        ObjectRef   // kind 4
	Replacements   []ObjectRef // kind 18
	Budget         Budget
}

// Validate enforces the Retention rules that need no other object:
// acceptances sorted uniquely by (volume, checkpoint, manifest.sha256), at
// least one primary entry (manifest equal to Retention.checkpoint) and at
// most one per volume, obligations one per replica.
func (t Retention) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUID("retention", t.Retention); err != nil {
		return err
	}
	if err := expectRefs(typedRef{t.Plan, KindPlan}, typedRef{t.Checkpoint, KindCheckpoint},
		typedRef{t.Control, KindControl}); err != nil {
		return err
	}
	if err := expectOptional(t.Predecessor, KindRetention); err != nil {
		return err
	}
	if err := t.checkAcceptances(minor); err != nil {
		return err
	}
	if err := checkTypedRefSet(t.Published, KindPublication); err != nil {
		return err
	}
	if err := checkVector("reclaim_through", t.ReclaimThrough, nil); err != nil {
		return err
	}
	if err := checkObligationSet(t.Obligations, minor); err != nil {
		return err
	}
	for _, set := range [][]RecordRef{t.SnapshotPins, t.TransferPins} {
		if err := CheckRecordRefSet(set, minor); err != nil {
			return err
		}
	}
	if err := checkTypedRefSet(t.Replacements, KindReplacement); err != nil {
		return err
	}
	return t.Budget.Validate()
}

func (t Retention) checkAcceptances(minor uint16) error {
	if err := checkAcceptanceSet(t.Acceptances, minor); err != nil {
		return err
	}
	primary := make(map[UUID]bool)
	for _, a := range t.Acceptances {
		if a.Manifest != t.Checkpoint {
			continue
		}
		if primary[a.Volume] {
			return fmt.Errorf("%w: two primary acceptances of volume %x", ErrValue, a.Volume)
		}
		primary[a.Volume] = true
	}
	if len(primary) == 0 {
		return fmt.Errorf("%w: no primary acceptance of the retention checkpoint", ErrValue)
	}
	return nil
}

// CheckRetentionCheckpoint binds a Retention to its resolved kind-10
// checkpoint (l.725-730): exactly one primary acceptance per volume of the
// checkpoint's full closure, each naming the checkpoint UUID. Additional
// historical entries are allowed for retained Obligation sources.
func CheckRetentionCheckpoint(t Retention, c Checkpoint, minor uint16) error {
	if err := t.Validate(minor); err != nil {
		return err
	}
	if err := c.Validate(minor); err != nil {
		return err
	}
	seen := make(map[UUID]bool)
	for _, a := range t.Acceptances {
		if a.Manifest != t.Checkpoint {
			continue
		}
		if a.Checkpoint != c.Checkpoint || !containsUUID(c.Closure.Volumes, a.Volume) {
			return fmt.Errorf("%w: primary acceptance of volume %x is not of the checkpoint", ErrValue, a.Volume)
		}
		seen[a.Volume] = true
	}
	if len(seen) != len(c.Closure.Volumes) {
		return fmt.Errorf("%w: %d primary acceptances for %d closure volumes", ErrValue, len(seen), len(c.Closure.Volumes))
	}
	return nil
}

// EncodeRetention validates t for the minor and returns its payload.
func EncodeRetention(t Retention, minor uint16) ([]byte, error) {
	if err := t.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(t.Retention)
	w.optionalObjectRef(t.Predecessor)
	w.objectRef(t.Plan)
	w.objectRef(t.Checkpoint)
	w.acceptances(t.Acceptances, minor)
	w.objectRefs(t.Published)
	w.positions(t.ReclaimThrough)
	w.obligations(t.Obligations, minor)
	w.recordRefs(t.SnapshotPins, minor)
	w.recordRefs(t.TransferPins, minor)
	w.objectRef(t.Control)
	w.objectRefs(t.Replacements)
	w.budget(t.Budget)
	return w.b, w.err
}

// DecodeRetention decodes and validates exactly one Retention payload.
func DecodeRetention(payload []byte, minor uint16) (Retention, error) {
	if err := checkMinor(minor); err != nil {
		return Retention{}, err
	}
	r := &reader{b: payload}
	t := Retention{Retention: r.uuid(), Predecessor: r.optionalObjectRef(), Plan: r.objectRef(), Checkpoint: r.objectRef()}
	t.Acceptances = r.acceptances(minor)
	t.Published = r.objectRefs()
	t.ReclaimThrough = r.positions(MaxArray)
	t.Obligations = r.obligations(minor)
	t.SnapshotPins, t.TransferPins = r.recordRefs(minor), r.recordRefs(minor)
	t.Control = r.objectRef()
	t.Replacements = r.objectRefs()
	t.Budget = r.budget()
	return finishDecode(r, t, Retention.Validate, minor)
}

// EncodeRetentionObject returns the complete kind-14 object of the minor.
func EncodeRetentionObject(t Retention, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindRetention, t, minor, EncodeRetention)
}

// DecodeRetentionObject decodes a complete kind-14 object of the minor.
func DecodeRetentionObject(b []byte, minor uint16) (Retention, error) {
	return decodeTypedObject(b, KindRetention, minor, DecodeRetention)
}
