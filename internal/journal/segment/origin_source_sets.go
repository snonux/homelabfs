package segment

import "git.buetow.org/homelabfs/internal/journal/record"

// The snapshot sets a stream has begun and not finished (task hc5;
// docs/spec/Checkpoints-W3-cleanup.md, "Room for a snapshot set"). Admission
// closes behind REQUESTED and only the end of the set opens it, and only a
// kind 26 record ends the set's pins. If a full stream refused one of them, no
// trim could make room for it. So REQUESTED counts all later records of its
// set, else it is refused while admission is still open.

const (
	// setAcks is the largest number of hold-acks: one per allowlist entry. The
	// frame has only the allowlist's digest, so the largest number counts.
	setAcks = 256
	// The largest encodings: 4096 floors and 64 cuts; 64 children; 256 refs;
	// twice 4096 floors.
	setCutBytes     = 480 << 10
	setAckBytes     = 20 << 10
	setEndBytes     = 48 << 10
	setReleaseBytes = 900 << 10
)

// setStep is what one record of kind 24 to 26 is to its set.
type setStep uint8

const (
	noSetStep setStep = iota
	setRequested
	setCut
	setAck
	setReleased
	setAborted
	setReplaced
	setDropped // DISCARD or RETIRE: no pins any more
)

// openSet is what a set may still write into this stream.
type openSet struct {
	cut, end       bool
	acks, releases int
}

// setStepOf classifies a payload.
func setStepOf(payload any) (record.UUID, setStep) {
	switch p := payload.(type) {
	case record.SnapshotBarrier:
		return p.Set, map[record.SnapshotPhase]setStep{record.SnapshotRequested: setRequested, record.SnapshotCutTaken: setCut,
			record.SnapshotReleased: setReleased, record.SnapshotAborted: setAborted}[p.Phase]
	case record.SnapshotHoldAck:
		return p.Set, setAck
	case record.BackupRelease:
		if p.Mode == record.ReleaseReplace {
			return p.Set, setReplaced
		}
		return p.Set, setDropped
	}
	return record.UUID{}, noSetStep
}

// finishes reports whether the step ends a set or its pins, whichever stream
// the set began in.
func (p setStep) finishes() bool { return p >= setReleased }

// begins is the set that the step opens in a stream that does not know it. A
// CUT does too: ReserveRelease may find a stream trimmed up to there.
func (p setStep) begins() openSet {
	switch p {
	case setRequested:
		return openSet{cut: true, acks: setAcks, end: true, releases: 2}
	case setCut:
		return openSet{acks: setAcks, end: true, releases: 2}
	}
	return openSet{}
}

// owes reports whether the step is among what o still counts, and its bound.
func (o openSet) owes(p setStep) (int64, bool) {
	switch p {
	case setCut:
		return setCutBytes, o.cut
	case setAck:
		return setAckBytes, o.acks > 0
	case setReleased, setAborted:
		return setEndBytes, o.end
	case setReplaced, setDropped:
		return setReleaseBytes, o.releases > 0
	}
	return 0, false
}

// after is what o counts once the step is written. A REPLACE leaves the pins to
// a RETIRE, a set that aborted can only be discarded, and one without a CUT has
// no pins. Until the end is there, both releases count.
func (o openSet) after(p setStep) openSet {
	switch p {
	case setCut:
		o.cut = false
	case setAck:
		o.acks = max(0, o.acks-1)
	case setReleased:
		return openSet{releases: 2}
	case setAborted:
		if o.cut {
			return openSet{}
		}
		return openSet{releases: 1}
	case setReplaced:
		o.releases = 1
	case setDropped:
		return openSet{}
	}
	return o
}

func (o openSet) demand() demand {
	d := demand{o.acks, int64(o.acks) * setAckBytes, 0}
	if o.acks > 0 {
		d.largest = setAckBytes
	}
	if o.cut {
		d = d.and(demand{1, setCutBytes, setCutBytes})
	}
	if o.end {
		d = d.and(demand{1, setEndBytes, setEndBytes})
	}
	if o.releases > 0 {
		d = d.and(demand{o.releases, int64(o.releases) * setReleaseBytes, setReleaseBytes})
	}
	return d
}

// noteSet applies a written frame to sets.
func (f slotFrame) noteSet(sets map[record.UUID]openSet) {
	if f.setStep == noSetStep {
		return
	}
	o, open := sets[f.set]
	if open {
		o = o.after(f.setStep)
	} else {
		o = f.setStep.begins()
	}
	if o == (openSet{}) {
		delete(sets, f.set)
		return
	}
	sets[f.set] = o
}

// countedSet reports whether f's room is part of what is held back for its set.
func (s *OriginSource) countedSet(f slotFrame) bool {
	size, owed := s.sets[f.set].owes(f.setStep)
	return owed && f.size <= size
}
