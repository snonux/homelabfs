package exit

import "errors"

var (
	// ErrPlan refuses an exit plan or approval: wrong action, digest,
	// transition, window, predecessor, pair or scope.
	ErrPlan = errors.New("exit: plan refused")
	// ErrConflict refuses a different exit while another attempt is open.
	ErrConflict = errors.New("exit: another attempt is open")
	// ErrReceipt refuses a PairReceipt that does not prove durable storage
	// of F (or of the MODE_INSTALL vector) at the exact prospective launch.
	ErrReceipt = errors.New("exit: pair receipt refused")
	// ErrSuccessor refuses a successor authority or rebuilt coordination
	// that does not satisfy D7.
	ErrSuccessor = errors.New("exit: successor authority refused")
	// ErrStepConflict refuses replacing an output already stored.
	ErrStepConflict = errors.New("exit: step output already stored")
	// ErrNoRecord is a step output that is not stored yet.
	ErrNoRecord = errors.New("exit: no step output")
	// ErrIncarnation refuses a participant request addressed to another
	// launch of the node (a restart is a new incarnation).
	ErrIncarnation = errors.New("exit: request for another incarnation")
	// ErrNormalRequired refuses local-only (emergency) completion after the
	// node persisted NORMAL_REQUIRED (l.667).
	ErrNormalRequired = errors.New("exit: NORMAL_REQUIRED installed, no local-only completion")
	// ErrGated keeps workload gates closed: EXIT_COMMITTED is not durable
	// at this node, or its predicates do not revalidate.
	ErrGated = errors.New("exit: gates stay closed")
	// ErrBarred refuses a launch of a node in the exit exclusion set, in
	// every role, before any session data (D7).
	ErrBarred = errors.New("exit: node barred by the exit exclusion set")
	// ErrInstall refuses a participant installation.
	ErrInstall = errors.New("exit: installation refused")
)
