package loss

import (
	"errors"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// RollbackInput is what rollback-preview binds (SN10; Backup-policy.md
// "Rollback through RESTORE_BASELINE"): the PreviewInput fields, with Cuts
// the recovery set's cuts and Baselines exactly the set's closure
// checkpoint digest, plus the set digest the RESTORE_BASELINE offer names
// and the excluded suffixes, every surveyed stream above the set's floors.
// The preserved copies are the current live trees.
type RollbackInput struct {
	PreviewInput
	Artifact string
	Suffixes []record.LossSuffix
	Terms    record.Hash // SHA-256 of the terms, which the plan has no other place for (internal/recovery/rollback)
}

// PreviewRollback builds an intentional rollback plan (L0: no durable
// change). The report need not be BLOCKED, but it must offer
// RESTORE_BASELINE for Artifact, which the evidence builder does only for a
// set the restore validator accepted while no launch serves; the plan's
// only baseline is that offer's checkpoint. Every former launch must have a
// positive exclusion route, as for accept-loss. L1-L7 then run with the two
// differences that Machine names.
func PreviewRollback(in RollbackInput) (Plan, error) {
	rep, err := admin.DecodeRecoveryEvidence(in.Evidence)
	if err != nil {
		return Plan{}, err
	}
	offer := restoreOffer(rep, func(c admin.EvidenceChoice) bool { return *c.Artifact == in.Artifact })
	if offer == nil {
		return Plan{}, errors.New("loss: the report offers no RESTORE_BASELINE for this set")
	}
	if len(in.Baselines) != 1 || hexOf(in.Baselines[0]) != *offer.Checkpoint {
		return Plan{}, errors.New("loss: the rollback baseline is not the offered set checkpoint")
	}
	if len(in.Cuts) == 0 {
		return Plan{}, errors.New("loss: the rollback plan has no set cut")
	}
	p, err := basePlan(in.PreviewInput, rep)
	if err != nil {
		return Plan{}, err
	}
	p.Suffixes, p.Terms = slices.Clone(in.Suffixes), in.Terms
	if !p.Rollback() {
		return Plan{}, errors.New("loss: a rollback plan needs the hash of its terms")
	}
	return finishPlan(p, rep)
}

// restoreOffer returns the first RESTORE_BASELINE choice that match accepts.
func restoreOffer(rep admin.RecoveryEvidence, match func(admin.EvidenceChoice) bool) *admin.EvidenceChoice {
	for _, c := range rep.Choices {
		if c.Action == "RESTORE_BASELINE" && c.Artifact != nil && c.Checkpoint != nil && c.ExcludedSlots != nil && match(c) {
			return &c
		}
	}
	return nil
}

// RestoreOffer is the set and the slots that the RESTORE_BASELINE choice of rep for the baseline of p names.
func RestoreOffer(rep admin.RecoveryEvidence, p Plan) (artifact string, slots uint64, err error) {
	if slots, err = offeredSlots(admin.ActionRestoreBaseline, rep, p); err != nil {
		return "", 0, err
	}
	offer := restoreOffer(rep, func(c admin.EvidenceChoice) bool { return *c.Checkpoint == hexOf(p.Baselines[0]) })
	return *offer.Artifact, slots, nil
}

// offeredSlots is what loss-approve acknowledges for action: the
// ACCEPT_LOSS offer's count, or for restore-baseline the count of the
// RESTORE_BASELINE choice whose checkpoint is the plan's only baseline.
func offeredSlots(action string, rep admin.RecoveryEvidence, p Plan) (uint64, error) {
	var count string
	switch action {
	case admin.OpAcceptLoss:
		offer := acceptOffer(rep)
		if offer == nil {
			return 0, errors.New("loss: the report offers no ACCEPT_LOSS")
		}
		count = offer.ExcludedSlots
	case admin.ActionRestoreBaseline:
		if len(p.Baselines) != 1 {
			return 0, errors.New("loss: a rollback plan has exactly one baseline")
		}
		offer := restoreOffer(rep, func(c admin.EvidenceChoice) bool { return *c.Checkpoint == hexOf(p.Baselines[0]) })
		if offer == nil {
			return 0, errors.New("loss: the report offers no RESTORE_BASELINE for the plan's baseline")
		}
		count = *offer.ExcludedSlots
	default:
		return 0, errors.New("loss: unknown approval action")
	}
	n, errs := parseU64(count, nil)
	return n, errors.Join(errs...)
}
