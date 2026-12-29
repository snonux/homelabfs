package segment

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrWorkEnded refuses a frame behind EndWork. Nothing was written, and the source goes on.
var ErrWorkEnded = errors.New("this journal was sealed for the report of a takeover and takes no more work")

// EndWork ends the work of a node's own stream for the life of this source (step S1 of a takeover, task ad5,
// T8). A sealed report includes every frame that is there, so none may come after it, whoever writes: not every
// writer has a right that a step stops. An append that runs is waited for. Only what a recovery itself writes
// is taken behind it, see RecoveryKind.
func (s *OriginSource) EndWork() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.worked = true
}

// RecoveryKind reports whether a frame of kind is written by the steps of a takeover alone: the reports and what
// a recovery makes of them. None of them says anything new of the old authority's slots.
func RecoveryKind(kind uint16) bool {
	switch kind {
	case record.NormalCloseKind, record.NormalForwardedReportKind, record.NormalRecoveryKind, record.NormalTransitionManifestKind:
		return true
	}
	return false
}

func (s *OriginSource) afterWork(ref record.NormalRef) error {
	if s.worked && !RecoveryKind(ref.Kind) {
		return fmt.Errorf("frame %d of kind %d: %w", ref.Sequence, ref.Kind, ErrWorkEnded)
	}
	return nil
}
