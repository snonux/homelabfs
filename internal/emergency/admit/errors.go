package admit

import "errors"

// Errors. A refused Admit or Revoke leaves the registry as it was.
var (
	// ErrConfig refuses an incomplete configuration.
	ErrConfig = errors.New("admit: configuration incomplete")
	// ErrPlan refuses plan bytes that do not decode or do not match the
	// current emergency (generation, designated node, scope).
	ErrPlan = errors.New("admit: plan refused")
	// ErrApproval refuses an approval of another plan, action, transition,
	// registry, cluster or policy.
	ErrApproval = errors.New("admit: approval refused")
	// ErrAction refuses a plan of another action.
	ErrAction = errors.New("admit: wrong plan action")
	// ErrWindow means the approval's execution window is not open.
	ErrWindow = errors.New("admit: approval window closed")
	// ErrPredecessor means the plan does not extend the current record.
	ErrPredecessor = errors.New("admit: plan predecessor is not current")
	// ErrInactive means no emergency with a designated current launch is active.
	ErrInactive = errors.New("admit: no active emergency")
	// ErrPeer refuses the named peer: missing, not an enrolled member, the
	// designated node, an old or revoked launch, or a second peer.
	ErrPeer = errors.New("admit: peer refused")
	// ErrGuard means the broker launch-guard state is unknown.
	ErrGuard = errors.New("admit: launch guard unknown")
	// ErrNoGrant means no such recovery-only grant is cited by the current record.
	ErrNoGrant = errors.New("admit: no current recovery-only grant")
	// ErrRevoked means the grant is revoked.
	ErrRevoked = errors.New("admit: grant revoked")
	// ErrIncarnation means the presenting launch is not exactly the granted
	// one. A changed incarnation needs a new admit, never a handshake edit.
	ErrIncarnation = errors.New("admit: launch is not the granted launch")
	// ErrEvidence means a cited object is missing, corrupt or of another kind.
	ErrEvidence = errors.New("admit: evidence refused")
	// ErrConflict means a repeated request differs from what was published.
	ErrConflict = errors.New("admit: request conflicts with the published transition")
	// ErrPinned refuses to release transfer pins without full reconciliation.
	ErrPinned = errors.New("admit: transfer pins not reconciled")
	// ErrFence means the boot gate does not bar this node as a
	// non-designated member of an active emergency.
	ErrFence = errors.New("admit: node is not a barred emergency member")
	// ErrRecoveryOnly refuses everything but recovery receive and report.
	ErrRecoveryOnly = errors.New("admit: recovery-only grant")
	// ErrState means the step is not allowed yet (classify before staging).
	ErrState = errors.New("admit: step not allowed in this state")
	// ErrQuarantined means an old suffix contradicts the selected history;
	// both copies are preserved and nothing is staged.
	ErrQuarantined = errors.New("admit: contradictory old evidence, quarantined")
	// ErrScope refuses a volume or frame outside the grant.
	ErrScope = errors.New("admit: outside the grant scope")
	// ErrPublished means the staging backend reports installed state; a
	// recovery-only peer never installs.
	ErrPublished = errors.New("admit: staging was published")
	// ErrGap refuses a suffix frame beyond the verified durable coverage.
	ErrGap = errors.New("admit: suffix frame skips a gap")
	// ErrMismatch refuses frame bytes that are not the pinned frame.
	ErrMismatch = errors.New("admit: frame does not match its pin")
	// ErrStagingBlocked means a present staged file fails verification.
	ErrStagingBlocked = errors.New("admit: staging blocked")
)
