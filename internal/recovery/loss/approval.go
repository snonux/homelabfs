package loss

import (
	"bytes"
	"encoding/hex"
	"errors"

	"git.buetow.org/homelabfs/internal/admin"
)

// Errors of the decision machine.
var (
	// ErrRefused: a check before L2 failed; nothing changed.
	ErrRefused = errors.New("loss: refused, no change")
	// ErrBarred: a request identity outside the closure's namespace set.
	ErrBarred = errors.New("loss: barred identity")
	// ErrQuarantined: a returning former member offered excluded history.
	ErrQuarantined = errors.New("loss: returning former member quarantined")
)

// Approve writes the accept-loss approval token for exact plan bytes
// (loss-approve); see ApproveAction.
func Approve(plan []byte, confirm string, approver admin.Peer, nonce [32]byte, excludedSlots uint64) ([]byte, error) {
	return ApproveAction(admin.OpAcceptLoss, plan, confirm, approver, nonce, excludedSlots)
}

// ApproveAction writes the approval token of action (accept-loss or, for an
// intentional rollback, restore-baseline) for exact plan bytes. It checks
// the action's confirmation text, binds the kernel-observed approver peer
// and a fresh nonce, and acknowledges the count of known excluded slots,
// the unknown outcomes and the number of excluded suffixes. It changes no
// history.
func ApproveAction(action string, plan []byte, confirm string, approver admin.Peer, nonce [32]byte, excludedSlots uint64) ([]byte, error) {
	p, err := DecodePlan(plan)
	if err != nil {
		return nil, errors.Join(ErrRefused, err)
	}
	if action != p.action() {
		return nil, errors.Join(ErrRefused, errors.New("loss: the plan is for "+p.action()+" and not for "+action))
	}
	digest := admin.LossDigest(plan)
	planHex := hex.EncodeToString(digest[:])
	if err := admin.CheckLossActionConfirm(action, confirm, p.Closure.String(), planHex); err != nil {
		return nil, errors.Join(ErrRefused, err)
	}
	a := admin.LossApproval{Schema: admin.LossApprovalSchema, Action: action, PlanSHA256: planHex,
		Closure: p.Closure.String(), Transition: p.Transition.String(), ExpectedRegistryRevision: u64(p.RegistryRevision),
		EvidenceSHA256: hex.EncodeToString(p.Evidence[:]),
		Acknowledged: admin.LossAcknowledged{ExcludedSlots: u64(excludedSlots), UnknownOutcomes: true,
			ExcludedSuffixes: u64(uint64(len(p.Suffixes)))},
		Approver: approver.Approver(), Nonce: hex.EncodeToString(nonce[:])}
	b, err := admin.EncodeLossApproval(a)
	if err != nil {
		return nil, errors.Join(ErrRefused, err)
	}
	return b, nil
}

// CheckApproval says whether approval is one of exactly these plan bytes. What else L1 compares it does not know.
func CheckApproval(plan, approval []byte) error {
	p, err := DecodePlan(plan)
	if err != nil {
		return errors.Join(ErrRefused, err)
	}
	_, err = verifyApproval(plan, approval, p)
	return err
}

// verifyApproval binds the token to the exact plan bytes: action, plan digest,
// closure, transition, expected registry revision, evidence digest and the
// suffix count. The token grants nothing alone.
func verifyApproval(plan, approval []byte, p Plan) (admin.LossApproval, error) {
	a, err := admin.DecodeLossApproval(approval)
	if err != nil {
		return admin.LossApproval{}, errors.Join(ErrRefused, err)
	}
	digest := admin.LossDigest(plan)
	ok := a.Action == p.action() && a.PlanSHA256 == hex.EncodeToString(digest[:]) && a.Closure == p.Closure.String() && a.Transition == p.Transition.String() &&
		a.ExpectedRegistryRevision == u64(p.RegistryRevision) && a.EvidenceSHA256 == hex.EncodeToString(p.Evidence[:]) &&
		a.Acknowledged.ExcludedSuffixes == u64(uint64(len(p.Suffixes)))
	if !ok {
		return admin.LossApproval{}, errors.Join(ErrRefused, errors.New("loss: approval binds another plan"))
	}
	again, _, err := EncodePlan(p)
	if err != nil || !bytes.Equal(again, plan) {
		return admin.LossApproval{}, errors.Join(ErrRefused, errors.New("loss: plan bytes are not the plan's canonical form"))
	}
	return a, nil
}
