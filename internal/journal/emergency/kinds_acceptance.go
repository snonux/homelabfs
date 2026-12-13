package emergency

import "bytes"

// The CheckpointAcceptance type, its tags and Validate are EM06's
// (checkpoint_types.go). This file holds only the frame codec's own
// writer/reader for it and kind 65's set order.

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

// checkFrameAcceptanceSet enforces kind 65's set sorted uniquely by
// (volume, checkpoint) (decision 4);
// decided 2026-12-13 under the owner's delegation; the owner may override.
func checkFrameAcceptanceSet(set []CheckpointAcceptance) error {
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
