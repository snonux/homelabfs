package emergency

import (
	"bytes"
	"fmt"
)

// Checkpoint is object kind 10 (l.653). In 2.1 its authorities are tag 2
// only and required_suffix/pins may hold encoding-3 refs to retained normal3
// frames that are not yet imported (D8). Decoding is not acceptance: a
// kind-10 object counts only through a CheckpointAcceptance.
type Checkpoint struct {
	Checkpoint, Cluster, Generation UUID
	Closure                         ClosureKey
	Authorities                     []AuthorityRef
	Roots                           []ObjectID
	Committed, Applied              []Position
	Visibility                      Visibility
	Predecessor                     *ObjectRef // kind 10
	Catalogs, Payloads              []File
	Semantics                       []RecordRef
	Replacements                    []ObjectRef // kind 18
	Pins, RequiredSuffix            []RecordRef
	Control                         ObjectRef // kind 4
	Namespaces                      []Namespace
	DenyV1                          uint8
}

// Validate enforces the Checkpoint rules that need no other object: one
// authority, committed and applied position and catalog per closure volume,
// roots and payloads homed in closure volumes, the visibility of the closure
// (EM06 decision 6).
func (c Checkpoint) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"checkpoint", c.Checkpoint}, namedUUID{"cluster", c.Cluster},
		namedUUID{"generation", c.Generation}); err != nil {
		return err
	}
	if err := c.Closure.Validate(); err != nil {
		return err
	}
	vols := c.Closure.Volumes
	tag := uint8(0)
	if minor == Minor21 {
		tag = AuthorityEmergency
	}
	if err := checkAuthorityVector("checkpoint", c.Authorities, vols, tag, minor); err != nil {
		return err
	}
	if err := checkVector("committed", c.Committed, vols); err != nil {
		return err
	}
	if err := checkVector("applied", c.Applied, vols); err != nil {
		return err
	}
	if err := c.checkVisibility(); err != nil {
		return err
	}
	if err := c.checkFiles(); err != nil {
		return err
	}
	return c.checkRefs(minor)
}

func (c Checkpoint) checkVisibility() error {
	if err := c.Visibility.validate(); err != nil {
		return err
	}
	if c.Visibility.Affinity.Closure != c.Closure.Closure {
		return fmt.Errorf("%w: visibility of closure %x", ErrValue, c.Visibility.Affinity.Closure)
	}
	return nil
}

// checkFiles: roots sorted uniquely by ObjectID and homed in closure
// volumes; exactly one catalog per closure volume (home the volume, id the
// checkpoint UUID); payload bases homed in closure volumes.
func (c Checkpoint) checkFiles() error {
	member := make(map[UUID]bool, len(c.Closure.Volumes))
	for _, v := range c.Closure.Volumes {
		member[v] = true
	}
	if err := checkObjectIDs("checkpoint root", c.Roots, member); err != nil {
		return err
	}
	if err := checkFileRole("catalog", c.Catalogs, FileCatalog); err != nil {
		return err
	}
	if len(c.Catalogs) != len(c.Closure.Volumes) {
		return fmt.Errorf("%w: %d catalogs for %d closure volumes", ErrValue, len(c.Catalogs), len(c.Closure.Volumes))
	}
	for i, f := range c.Catalogs {
		if f.Home != c.Closure.Volumes[i] || f.ID != c.Checkpoint {
			return fmt.Errorf("%w: catalog %d is not the checkpoint catalog of volume %x", ErrValue, i, c.Closure.Volumes[i])
		}
	}
	if err := checkFileRole("payload", c.Payloads, FilePayloadBase); err != nil {
		return err
	}
	for _, f := range c.Payloads {
		if !member[f.Home] {
			return fmt.Errorf("%w: payload home %x outside the closure", ErrValue, f.Home)
		}
	}
	return nil
}

func (c Checkpoint) checkRefs(minor uint16) error {
	if err := expectOptional(c.Predecessor, KindCheckpoint); err != nil {
		return err
	}
	if err := c.Control.Expect(KindControl); err != nil {
		return err
	}
	if err := checkTypedRefSet(c.Replacements, KindReplacement); err != nil {
		return err
	}
	for _, set := range [][]RecordRef{c.Semantics, c.Pins, c.RequiredSuffix} {
		if err := CheckRecordRefSet(set, minor); err != nil {
			return err
		}
	}
	if err := checkNamespaceSet(c.Namespaces); err != nil {
		return err
	}
	if c.DenyV1 > 1 {
		return fmt.Errorf("%w: deny_v1 %d", ErrValue, c.DenyV1)
	}
	return nil
}

// checkObjectIDs enforces nonzero ObjectIDs sorted uniquely by (home,
// allocation) with every home in member.
func checkObjectIDs(field string, set []ObjectID, member map[UUID]bool) error {
	if len(set) > MaxArray {
		return fmt.Errorf("%w: %d %s ids", ErrBound, len(set), field)
	}
	for i, id := range set {
		if err := requireUUIDs(namedUUID{field + " home", id.Home}, namedUUID{field + " allocation", id.Allocation}); err != nil {
			return err
		}
		if !member[id.Home] {
			return fmt.Errorf("%w: %s home %x outside the closure", ErrValue, field, id.Home)
		}
		if i > 0 {
			prev := append(append([]byte(nil), set[i-1].Home[:]...), set[i-1].Allocation[:]...)
			cur := append(append([]byte(nil), id.Home[:]...), id.Allocation[:]...)
			if bytes.Compare(prev, cur) >= 0 {
				return fmt.Errorf("%w: %s ids not sorted uniquely", ErrUnsorted, field)
			}
		}
	}
	return nil
}

// EncodeCheckpoint validates c for the minor and returns its payload.
func EncodeCheckpoint(c Checkpoint, minor uint16) ([]byte, error) {
	if err := c.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(c.Checkpoint)
	w.uuid(c.Cluster)
	w.uuid(c.Generation)
	w.closureKey(c.Closure)
	w.authorityRefs(c.Authorities)
	w.objectIDs(c.Roots)
	w.positions(c.Committed)
	w.positions(c.Applied)
	w.visibility(c.Visibility)
	w.optionalObjectRef(c.Predecessor)
	w.files(c.Catalogs)
	w.files(c.Payloads)
	w.recordRefs(c.Semantics, minor)
	w.objectRefs(c.Replacements)
	w.recordRefs(c.Pins, minor)
	w.recordRefs(c.RequiredSuffix, minor)
	w.objectRef(c.Control)
	w.namespaces(c.Namespaces)
	w.u8(c.DenyV1)
	return w.b, w.err
}

// DecodeCheckpoint decodes and validates exactly one Checkpoint payload.
func DecodeCheckpoint(payload []byte, minor uint16) (Checkpoint, error) {
	if err := checkMinor(minor); err != nil {
		return Checkpoint{}, err
	}
	r := &reader{b: payload}
	c := Checkpoint{Checkpoint: r.uuid(), Cluster: r.uuid(), Generation: r.uuid()}
	c.Closure = r.closureKey()
	c.Authorities = r.authorityRefs(minor, MaxClosureVolumes)
	c.Roots = r.objectIDs(MaxArray)
	c.Committed, c.Applied = r.positions(MaxClosureVolumes), r.positions(MaxClosureVolumes)
	c.Visibility = r.visibility()
	c.Predecessor = r.optionalObjectRef()
	c.Catalogs, c.Payloads = r.files(), r.files()
	c.Semantics = r.recordRefs(minor)
	c.Replacements = r.objectRefs()
	c.Pins, c.RequiredSuffix = r.recordRefs(minor), r.recordRefs(minor)
	c.Control = r.objectRef()
	c.Namespaces = r.namespaces()
	c.DenyV1 = r.u8()
	return finishDecode(r, c, Checkpoint.Validate, minor)
}

// EncodeCheckpointObject returns the complete kind-10 object of the minor.
func EncodeCheckpointObject(c Checkpoint, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindCheckpoint, c, minor, EncodeCheckpoint)
}

// DecodeCheckpointObject decodes a complete kind-10 object of the minor.
func DecodeCheckpointObject(b []byte, minor uint16) (Checkpoint, error) {
	return decodeTypedObject(b, KindCheckpoint, minor, DecodeCheckpoint)
}
