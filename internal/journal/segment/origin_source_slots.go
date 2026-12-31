package segment

import (
	"math/bits"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The slots a stream has begun and not finished. A grant leads to a fixed set
// of later frames, each in the stream of the node that writes it. As long as
// one is missing the closure checkpoint lists the grant as unresolved and
// nothing is trimmed, so their room is counted from the first frame on.

// slotStep is one kind of later frame of a slot.
type slotStep uint8

const (
	stepFragment slotStep = 1 << iota
	stepChoice
	stepSelection
	stepResult
	stepPrepared // MemoryAcceptance phases 1 to 3
	stepChosen
	stepKept

	// A slot's last frame in every stream is one of these.
	stepsLast = stepResult | stepKept
)

// openSlot is one grant with frames still to come in this stream, of at most
// size bytes each. first is the sequence of the slot's first frame here.
type openSlot struct {
	first uint64
	owed  slotStep
	size  int64
}

// slotFrame is what one frame means to the slots.
type slotFrame struct {
	ref      record.NormalRef
	size     int64
	grant    record.NormalRef    // the slot it belongs to, if any
	step     slotStep            // the owed step it is
	opens    slotStep            // the later steps, when it begins a slot here
	finishes bool                // it finishes something, counted or not
	about    record.OriginStream // the stream a checkpoint covers
	heldBack bool                // a checkpoint that takes held-back room
	set      record.UUID         // the snapshot set it belongs to, if any
	setStep  setStep             // what it is to that set
}

// finishesUncounted names the kinds that finish a transaction or a recovery, and
// those a participant writes before it installs an authority: they must not wait
// for the peers that only this install names. Their room is not counted here. A run
// of the phase engine has the room of its frames (KeepRun). The report of a takeover and its recovery go
// into an own stream of a node that is stopped for good, so no slot waits for that room.
func finishesUncounted(kind uint16) bool {
	switch kind {
	case record.TxnResultKind, record.TxnInstallKind, record.TxnViewBarrierKind, record.TxnCompleteKind, record.NormalRecoveryKind,
		record.NormalPromiseKind, record.NormalPlacementReadinessKind, record.NormalPlacementTransitionKind, record.NormalTransitionManifestKind, record.NormalPartnerKeptKind,
		record.NormalSequencerJournalsKind:
		return true
	}
	return false
}

// classify derives a frame's class from its bytes alone.
func classify(stream record.OriginStream, data []byte) (slotFrame, error) {
	ref, err := record.NormalReference(data)
	f := slotFrame{ref: ref, size: int64(len(data))}
	if err != nil {
		return f, err
	}
	switch ref.Kind {
	case record.NormalFrontierKind:
		r, err := record.DecodeNormal(data)
		if err == nil {
			f.about = r.Payload.(record.NormalFrontier).Stream
		}
		return f, err
	case record.NormalSnapshotBarrierKind, record.NormalSnapshotHoldAckKind, record.NormalBackupReleaseKind:
		r, err := record.DecodeNormal(data)
		if err == nil {
			f.set, f.setStep = setStepOf(r.Payload)
			f.finishes = f.setStep.finishes()
		}
		return f, err
	case record.NormalGrantKind, record.NormalFragmentKind, record.NormalChoiceKind, record.NormalAcceptanceKind, record.NormalSelectionKind, record.NormalResultKind:
	default:
		f.finishes = finishesUncounted(ref.Kind)
		return f, nil
	}
	r, err := record.DecodeNormal(data)
	if err != nil {
		return f, err
	}
	return f.ofSlot(stream, r.Payload)
}

// ofSlot classifies f, a frame of the slot protocol with this payload.
func (f slotFrame) ofSlot(stream record.OriginStream, payload any) (_ slotFrame, err error) {
	f.finishes = true
	switch p := payload.(type) {
	case record.NormalGrant:
		f.finishes, f.grant, f.opens = false, f.ref, stepPrepared|stepChosen|stepSelection|stepKept
		if p.Origin == stream {
			f.opens = stepFragment | stepChoice | stepSelection | stepResult
		}
	case record.OriginFragment:
		f.step, f.opens = stepFragment, stepChoice|stepResult
		f.grant, err = record.NormalReference(p.GrantBytes)
	case record.OriginChoice:
		f.grant, f.step = p.Grant, stepChoice
	case record.SlotSelection:
		f.grant, f.step = p.Grant, stepSelection
	case record.NormalResult:
		f.grant, f.step = p.Grant, stepResult
	case record.MemoryAcceptance:
		f.grant, f.step = p.Grant, stepPrepared<<(p.Phase-1)
		if f.opens = stepKept; f.step == stepPrepared {
			f.opens |= stepChosen
		} else if f.step == stepKept {
			f.opens = 0
		}
	}
	return f, err
}

// opened is the room of the later frames when f begins a slot or a set.
func (f slotFrame) opened() demand {
	n := bits.OnesCount8(uint8(f.opens))
	size := f.size + SlotFrameOverhead
	if n == 0 {
		return f.setStep.begins().demand()
	}
	return demand{n, int64(n) * size, size}
}

// note applies a written frame to slots.
func (f slotFrame) note(slots map[record.NormalRef]openSlot) {
	o, open := slots[f.grant]
	switch {
	case f.step&stepsLast != 0:
		delete(slots, f.grant)
	case open:
		o.owed &^= f.step
		slots[f.grant] = o
	case f.opens != 0:
		slots[f.grant] = openSlot{first: f.ref.Sequence, owed: f.opens, size: f.size + SlotFrameOverhead}
	}
}

// counted reports whether f's room is part of what is held back for its slot.
func (s *OriginSource) counted(f slotFrame) bool {
	if f.setStep != noSetStep {
		return s.countedSet(f)
	}
	if s.countedRun(f) {
		return true
	}
	if o, open := s.slots[f.grant]; open {
		return o.owed&f.step != 0
	}
	return f.step == stepFragment && s.expected > 0
}

// owed is the room of every frame that open sets and slots still need. An
// announced grant has no known size yet, so its frames count in full.
func (s *OriginSource) owed() demand {
	var d demand
	for grant, o := range s.slots {
		if s.run != nil && phaseKind(grant.Kind) {
			continue // the run's room has it
		}
		n := bits.OnesCount8(uint8(o.owed))
		d = d.and(demand{n, int64(n) * o.size, o.size})
	}
	for _, o := range s.sets {
		d = d.and(o.demand())
	}
	if s.run != nil {
		d = d.and(s.run.demand)
	}
	if s.expected > 0 {
		size := min(record.MaxFrame, s.limit.Bytes)
		d = d.and(demand{3 * s.expected, 3 * int64(s.expected) * size, size})
	}
	return d
}

// wrote accounts for one appended frame.
func (s *OriginSource) wrote(f slotFrame, ref record.NormalRef) {
	if ref.Kind == record.NormalFragmentKind && s.expected > 0 {
		s.expected--
	}
	if s.reserve {
		f.note(s.slots)
		f.noteSet(s.sets)
		s.noteRun(f)
		s.noteCheckpoint(f)
	}
}

// forgetReleased drops the slots that began below the base: a trim went past
// them, so the checkpoint has them resolved. A snapshot set stays: its end and
// its releases come whether its first record is still here or not.
func (s *OriginSource) forgetReleased() {
	for grant, o := range s.slots {
		if o.first < s.first {
			delete(s.slots, grant)
		}
	}
}
