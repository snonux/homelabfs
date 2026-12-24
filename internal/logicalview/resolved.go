package logicalview

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// CheckResolved holds a claim that left the view, and that a checkpoint keeps, to itself:
// its digest is that of its stage, and its evidence is that of this stage and selects its
// slot. It needs no view, so it says nothing about authority or limits.
func (c Claim) CheckResolved() error {
	_, err := c.resolved()
	return err
}

// resolved is CheckResolved, and returns the size of the stage.
func (c Claim) resolved() (int64, error) {
	digest, n, err := digestStage(c.Stage)
	if err != nil {
		return 0, err
	}
	e := c.Evidence
	if !c.Stage.Claim.Valid() || digest != c.Digest || e == nil || e.Digest != digest || e.Selected.Slot != c.Stage.Slot || !validCut(e.Selected) {
		return 0, fmt.Errorf("the claim of slot %d is not whole: %w", c.Stage.Slot.Serial, fsapi.Stale)
	}
	return n, nil
}

// CheckRetired wants c to be a claim that this view could have retired: whole, of its own
// authority, within its limits and with evidence that the view would accept. A restore
// asks it for the claims that the checkpoint keeps beside the view.
func (s *Store) CheckRetired(c Claim) error {
	n, err := c.resolved()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Stage.Slot.Authority != s.hash || n > s.config.Limits.MaxClaimBytes || s.ledger.state(c.Stage.Claim) != 3 {
		return fmt.Errorf("the claim of slot %d is none that this view retired: %w", c.Stage.Slot.Serial, fsapi.Stale)
	}
	return s.validateEvidence(c.Stage, *c.Evidence)
}
