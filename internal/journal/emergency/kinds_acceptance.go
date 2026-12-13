package emergency

import "bytes"

// CheckpointAcceptance tags (Emergency-format.md l.624-627, D8).
const (
	AcceptanceNormal    uint8 = 1
	AcceptanceEmergency uint8 = 2
)

// CheckpointAcceptance = tag:u8 || volume:uuid || checkpoint:uuid ||
// manifest:ObjectRef(10) || body. Tag 1 (2.0 only) has one NORMAL
// acceptance ref; tag 2 has an EMERGENCY acceptance and its EMERGENCY
// protection ref. It replaces the FrameRef list of kind 65 (l.163-164).
type CheckpointAcceptance struct {
	Tag        uint8
	Volume     UUID
	Checkpoint UUID
	Manifest   ObjectRef
	Acceptance RecordRef
	Protection RecordRef
}

// Validate checks the tag for the minor, the identities, the manifest kind
// and the protection tags of both refs.
func (a CheckpointAcceptance) Validate(minor uint16) error {
	switch {
	case a.Tag == AcceptanceEmergency, a.Tag == AcceptanceNormal && minor == Minor20:
	default:
		return errorf(ErrUnsupportedTag, "checkpoint acceptance tag %d in 2.%d", a.Tag, minor)
	}
	if err := requireUUID("acceptance volume", a.Volume); err != nil {
		return err
	}
	if err := requireUUID("acceptance checkpoint", a.Checkpoint); err != nil {
		return err
	}
	if err := a.Manifest.Expect(KindCheckpoint); err != nil {
		return err
	}
	if err := a.Acceptance.Validate(minor); err != nil {
		return err
	}
	if a.Acceptance.Protection != a.Tag {
		return errorf(ErrModeConfusion, "acceptance tag %d with protection %d", a.Tag, a.Acceptance.Protection)
	}
	if a.Tag == AcceptanceNormal {
		return nil
	}
	if err := a.Protection.Validate(minor); err != nil {
		return err
	}
	if a.Protection.Protection != ProtectionEmergency {
		return errorf(ErrModeConfusion, "acceptance proof relabelled NORMAL")
	}
	return nil
}

func (a CheckpointAcceptance) encode(minor uint16) ([]byte, error) {
	if err := a.Validate(minor); err != nil {
		return nil, err
	}
	w := &writer{}
	w.u8(a.Tag)
	w.uuid(a.Volume)
	w.uuid(a.Checkpoint)
	w.objectRef(a.Manifest)
	for _, ref := range []RecordRef{a.Acceptance, a.Protection}[:a.Tag] {
		b, err := ref.Encode(minor)
		if err != nil {
			return nil, err
		}
		w.raw(b)
	}
	return w.b, nil
}

func (r *reader) checkpointAcceptance(minor uint16) CheckpointAcceptance {
	a := CheckpointAcceptance{Tag: r.u8(), Volume: r.uuid(), Checkpoint: r.uuid(), Manifest: r.objectRef()}
	if r.err == nil && a.Tag != AcceptanceNormal && a.Tag != AcceptanceEmergency {
		r.err = errorf(ErrUnsupportedTag, "checkpoint acceptance tag %d", a.Tag)
	}
	a.Acceptance = r.recordRef(minor)
	if a.Tag == AcceptanceEmergency {
		a.Protection = r.recordRef(minor)
	}
	if r.err == nil {
		r.err = a.Validate(minor)
	}
	return a
}

// checkAcceptanceSet enforces a set sorted uniquely by (volume, checkpoint);
// decided 2026-12-13 under the owner's delegation; the owner may override.
func checkAcceptanceSet(set []CheckpointAcceptance) error {
	for i := 1; i < len(set); i++ {
		prev := append(set[i-1].Volume[:], set[i-1].Checkpoint[:]...)
		cur := append(set[i].Volume[:], set[i].Checkpoint[:]...)
		switch bytes.Compare(prev, cur) {
		case 1:
			return errorf(ErrUnsorted, "checkpoint acceptance %d", i)
		case 0:
			return errorf(ErrDuplicate, "checkpoint acceptance %d", i)
		}
	}
	return nil
}
