package rejoin

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Errors.
var (
	// ErrNotReturning: the entry is not a returning former member (same
	// launch, another node, no former role, or the successor still names the
	// old launch or already names this launch). A node the current authority
	// still names is a 7r3 restart, not a rejoin.
	ErrNotReturning = errors.New("rejoin: not a returning former A or B")
	// ErrState: the step is not allowed in the current state.
	ErrState = errors.New("rejoin: step not allowed in this state")
	// ErrQuarantined: a frame or torn tail contradicts the successor manifest.
	ErrQuarantined = errors.New("rejoin: contradictory evidence, closure quarantined")
	// ErrNoFailback: a returning former A never reclaims A by itself; failback
	// is a kz3 demand handoff, a separate cooperative transition.
	ErrNoFailback = errors.New("rejoin: no automatic failback (only kz3 demand handoff)")
)

// State is the rejoin state of a returning former member.
type State uint8

const (
	Recovering  State = iota + 1 // workloads and publication inhibited
	Quarantined                  // CONFLICT: both copies preserved, operator path only
	CatchingUp                   // suffix preserved; catching up from current authority
	Replica                      // passive eligible replica (B' only under the pair rules)
)

func (s State) String() string {
	switch s {
	case Recovering:
		return "RECOVERING"
	case Quarantined:
		return "QUARANTINED"
	case CatchingUp:
		return "CATCHING_UP"
	case Replica:
		return "REPLICA"
	}
	return "UNKNOWN"
}

// Former is the role the node held under the predecessor authority.
type Former uint8

const (
	FormerSequencer Former = iota + 1 // the former A
	FormerPartner                     // the former B
)

// Role is a role the returning node asks to be eligible for.
type Role uint8

const (
	RoleReplica   Role = iota + 1 // passive replica of the installed placement
	RolePartner                   // B' of a later transition
	RoleSequencer                 // A: never by rejoin
)

// Entry starts one rejoin: the node's new recovery-only launch, its revoked
// old launch, its former role and the installed successor authority.
type Entry struct {
	Self, Old record.Launch
	Former    Former
	Successor record.NormalAuthority
}

// Rejoin is one returning former A or B in its new launch. It holds no role
// and serves nothing; it is safe for use by one goroutine.
type Rejoin struct {
	e     Entry
	state State
	plans []Plan
	done  int // plans whose suffix is preserved
}

// Begin enters RECOVERING after checking that the successor authority has
// replaced the old launch's role.
func Begin(e Entry) (*Rejoin, error) {
	s := e.Successor
	switch {
	case e.Self.Node != e.Old.Node || e.Self.Incarnation == e.Old.Incarnation:
		return nil, fmt.Errorf("%w: needs a new launch of the same node", ErrNotReturning)
	case e.Former != FormerSequencer && e.Former != FormerPartner:
		return nil, fmt.Errorf("%w: no former A or B role", ErrNotReturning)
	case s.Sequencer == e.Old || s.OwnerPartner == e.Old:
		return nil, fmt.Errorf("%w: the successor still names the old launch", ErrNotReturning)
	case s.Sequencer == e.Self || s.OwnerPartner == e.Self:
		return nil, fmt.Errorf("%w: the successor already names this launch", ErrNotReturning)
	}
	return &Rejoin{e: e, state: Recovering}, nil
}

// State returns the current state.
func (r *Rejoin) State() State { return r.state }

// Serving is always false: a returning node opens no workload, publication
// or read service; it serves later only as a member of a new authority.
func (r *Rejoin) Serving() bool { return false }

// Classify records the plan of every old local stream. Any CONFLICT moves to
// QUARANTINED: nothing is moved and the selected history is not rewritten.
func (r *Rejoin) Classify(plans ...Plan) error {
	if r.state != Recovering || r.plans != nil {
		return ErrState
	}
	r.plans = append([]Plan{}, plans...)
	for _, p := range plans {
		if p.Quarantined() {
			r.state = Quarantined
			return fmt.Errorf("%w: stream of origin %x", ErrQuarantined, p.Stream.Origin[:4])
		}
	}
	return nil
}

// Preserver preserves one plan's divergent suffix (for a real disk,
// segment.QuarantineOriginSuffix) so the stream continues at Plan.From.
type Preserver func(context.Context, Plan) error

// Preserve runs the preserver for every plan with a divergent suffix, in
// order, then moves to CATCHING_UP. An error stops in RECOVERING; a retry
// resumes at the failed plan.
func (r *Rejoin) Preserve(ctx context.Context, preserve Preserver) error {
	if r.state != Recovering || r.plans == nil {
		return ErrState
	}
	for ; r.done < len(r.plans); r.done++ {
		if p := r.plans[r.done]; p.From != 0 {
			if err := preserve(ctx, p); err != nil {
				return err
			}
		}
	}
	r.state = CatchingUp
	return nil
}

// CatchUpStep runs one bounded catch-up pass from current authority (R15
// receiver, R16 sender, or a pinned checkpoint plus suffix) and reports
// whether the node is current.
type CatchUpStep func(context.Context) (bool, error)

// CatchUp runs one step; when it reports current the node is a passive
// eligible replica.
func (r *Rejoin) CatchUp(ctx context.Context, step CatchUpStep) error {
	if r.state != CatchingUp {
		return ErrState
	}
	current, err := step(ctx)
	if err != nil {
		return err
	}
	if current {
		r.state = Replica
	}
	return nil
}

// Eligible reports whether the node may hold role. A is always refused;
// replica and B' need a completed catch-up (B' still needs the
// MATERIALIZING predicate of its transition).
func (r *Rejoin) Eligible(role Role) error {
	switch {
	case role == RoleSequencer:
		return ErrNoFailback
	case role != RoleReplica && role != RolePartner:
		return fmt.Errorf("rejoin: unknown role %d", role)
	case r.state != Replica:
		return ErrState
	}
	return nil
}

// AdmitPair checks a prospective pair (A', B') against this returning node:
// naming it A' is refused, naming it B' needs Eligible(RolePartner).
func (r *Rejoin) AdmitPair(a, b record.Launch) error {
	switch r.e.Self.Node {
	case a.Node:
		return ErrNoFailback
	case b.Node:
		return r.Eligible(RolePartner)
	}
	return nil
}

// CheckPair refuses an A' that is a replaced former owner of the closure: a
// takeover never names the former A as A' because it was the former owner.
func CheckPair(aPrime record.UUID, replaced []record.UUID) error {
	if slices.Contains(replaced, aPrime) {
		return ErrNoFailback
	}
	return nil
}
