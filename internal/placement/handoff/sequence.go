package handoff

import (
	"fmt"
	"maps"
)

type holdKey struct {
	phase  Phase
	hold   Hold
	reason string
}

// sequence enforces the log rules of PlacementRecord on every record, at
// load and before every append: phases complete in order; a phase writes at
// most its INTENT, one HOLD per distinct (Hold, Reason), one RESUME after a
// HOLD, and its COMPLETE; CANCELED only before phase 2's INTENT; FINISHED
// only after phase 5's COMPLETE; nothing after an ending.
type sequence struct {
	intents, completes, resumed, held map[Phase]bool
	holds                             map[holdKey]bool
	ended                             uint8
	ordinal                           uint64
}

func newSequence() sequence {
	return sequence{intents: map[Phase]bool{}, completes: map[Phase]bool{}, resumed: map[Phase]bool{}, held: map[Phase]bool{}, holds: map[holdKey]bool{}}
}

func (s sequence) clone() sequence {
	return sequence{intents: maps.Clone(s.intents), completes: maps.Clone(s.completes), resumed: maps.Clone(s.resumed), held: maps.Clone(s.held),
		holds: maps.Clone(s.holds), ended: s.ended, ordinal: s.ordinal}
}

func (s *sequence) apply(r Record) error {
	if s.ended != 0 {
		return fmt.Errorf("%w: record after ending %d", ErrCorrupt, s.ended)
	}
	if r.Ordinal != s.ordinal+1 {
		return fmt.Errorf("%w: ordinal %d after %d", ErrCorrupt, r.Ordinal, s.ordinal)
	}
	if err := s.check(r); err != nil {
		return err
	}
	s.ordinal = r.Ordinal
	switch r.Type {
	case TypeIntent:
		s.intents[r.Phase] = true
	case TypeComplete:
		s.completes[r.Phase] = true
	case TypeHold:
		s.holds[holdKey{r.Phase, r.Hold, r.Reason}], s.held[r.Phase] = true, true
	case TypeResume:
		s.resumed[r.Phase] = true
	case TypeCanceled, TypeSuperseded, TypeFinished:
		s.ended = r.Type
	}
	return nil
}

func (s *sequence) check(r Record) error {
	open := s.intents[r.Phase] && !s.completes[r.Phase]
	switch r.Type {
	case TypeAttempt:
		if s.ordinal != 0 {
			return fmt.Errorf("%w: second ATTEMPT", ErrCorrupt)
		}
	case TypeIntent:
		if s.intents[r.Phase] || r.Phase > Reserve && !s.completes[r.Phase-1] {
			return fmt.Errorf("%w: INTENT of %s out of order", ErrCorrupt, r.Phase)
		}
	case TypeHold:
		if !open || s.holds[holdKey{r.Phase, r.Hold, r.Reason}] {
			return fmt.Errorf("%w: HOLD of %s", ErrCorrupt, r.Phase)
		}
	case TypeResume:
		if !open || !s.held[r.Phase] || s.resumed[r.Phase] {
			return fmt.Errorf("%w: RESUME of %s", ErrCorrupt, r.Phase)
		}
	case TypeComplete:
		if !open {
			return fmt.Errorf("%w: COMPLETE of %s without an open INTENT", ErrCorrupt, r.Phase)
		}
	case TypeCanceled:
		if s.intents[Close] {
			return fmt.Errorf("%w: CANCELED after the close INTENT", ErrCorrupt)
		}
	case TypeFinished:
		if !s.completes[Reopen] {
			return fmt.Errorf("%w: FINISHED before reopen completed", ErrCorrupt)
		}
	}
	if r.Type != TypeAttempt && s.ordinal == 0 {
		return fmt.Errorf("%w: log does not start with ATTEMPT", ErrCorrupt)
	}
	return nil
}
