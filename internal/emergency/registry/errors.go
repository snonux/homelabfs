package registry

import "errors"

// Registry errors. Every refusal leaves the registry and both stores as
// they were; ErrPending and ErrContinuity also gate every read.
var (
	// ErrNotEnrolled means neither pointer exists: nothing is created on boot.
	ErrNotEnrolled = errors.New("registry: not enrolled")
	// ErrEnrolled refuses a second enrollment over an existing registry.
	ErrEnrolled = errors.New("registry: already enrolled")
	// ErrContinuity means the frontier and CURRENT disagree in a way no
	// pending publish explains. It is permanent for this Registry value.
	ErrContinuity = errors.New("registry: continuity lost")
	// ErrPending means a publish may have half completed; Reconcile first.
	ErrPending = errors.New("registry: publish pending reconciliation")
	// ErrConflict means the expected predecessor is not current.
	ErrConflict = errors.New("registry: predecessor conflict")
	// ErrIdentity means a record names another registry, cluster or run.
	ErrIdentity = errors.New("registry: identity mismatch")
	// ErrTransition refuses a phase or transition edge.
	ErrTransition = errors.New("registry: transition refused")
	// ErrPlanBinding means the record does not match its plan.
	ErrPlanBinding = errors.New("registry: plan binding refused")
	// ErrApproval refuses a missing, mismatching or unverified approval.
	ErrApproval = errors.New("registry: approval refused")
	// ErrNamespace refuses a namespace serial, bar or deny_v1 change.
	ErrNamespace = errors.New("registry: namespace refused")
	// ErrGrant refuses a grant or revocation change.
	ErrGrant = errors.New("registry: grant refused")
	// ErrMissingObject means a referenced object is not stored or supplied.
	ErrMissingObject = errors.New("registry: referenced object missing")
	// ErrLossHold refuses while coordination holds loss_hold on a scope
	// closure, or while the policy mode or revision forbids the action.
	ErrLossHold = errors.New("registry: refused by coordination policy")
	// ErrCoordination means the coordination policy cannot be read.
	ErrCoordination = errors.New("registry: coordination unreadable")
	// ErrNotFound is a store miss.
	ErrNotFound = errors.New("registry: not found")
	// ErrCorrupt means stored bytes do not match their name.
	ErrCorrupt = errors.New("registry: stored object corrupt")
)
