package activation

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/admin"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Controller errors. Every refusal leaves the registry and every store as
// it was before the refused call.
var (
	// ErrConfig refuses an incomplete controller configuration.
	ErrConfig = errors.New("activation: configuration incomplete")
	// ErrPlan refuses plan bytes that do not decode as a 2.1 Plan.
	ErrPlan = errors.New("activation: plan refused")
	// ErrApproval refuses an approval of another plan, action, transition,
	// registry, cluster or policy.
	ErrApproval = errors.New("activation: approval refused")
	// ErrAction refuses a plan whose action is not ACTIVATE.
	ErrAction = errors.New("activation: action is not an activation")
	// ErrWindow means the approval's execution window is not open.
	ErrWindow = errors.New("activation: approval window closed")
	// ErrPredecessor means the plan does not extend the current record.
	ErrPredecessor = errors.New("activation: plan predecessor is not current")
	// ErrConflict refuses a different plan while an attempt is open.
	ErrConflict = errors.New("activation: another attempt is open")
	// ErrUnknownTransition means the registry holds no such attempt.
	ErrUnknownTransition = errors.New("activation: unknown transition")
	// ErrGated means the attempt is GATED; only a superseding plan moves it.
	ErrGated = errors.New("activation: attempt gated")
	// ErrGuard means the broker launch-guard state is unknown.
	ErrGuard = errors.New("activation: launch guard unknown")
	// ErrExclusion means positive exclusion is not proved.
	ErrExclusion = errors.New("activation: exclusion not proved")
	// ErrSurvey refuses an unreadable survey or one that names an origin
	// the plan did not fence.
	ErrSurvey = errors.New("activation: survey refused")
	// ErrBlocked means a closure's all-origin selection is blocked.
	ErrBlocked = errors.New("activation: selection blocked")
	// ErrStepConflict means a step store already holds another output for
	// the same step of the same attempt.
	ErrStepConflict = errors.New("activation: step output conflict")
	// ErrNoRecord is a step store miss.
	ErrNoRecord = errors.New("activation: no step record")
)

// BlockedError is a SELECTING wait: the closure stays gated. Report is the
// encoded recovery evidence report (homelabfs.recovery-evidence/1).
type BlockedError struct {
	Closure  em.UUID
	Decision selection.Decision
	Report   []byte
	Evidence admin.RecoveryEvidence
}

func (e *BlockedError) Error() string {
	return fmt.Sprintf("%v: closure %x: %d blocks, wait reason %s", ErrBlocked, e.Closure[:4], len(e.Decision.Blocks), e.Evidence.WaitReason)
}

func (e *BlockedError) Unwrap() error { return ErrBlocked }
