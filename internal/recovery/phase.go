package recovery

import (
	"bytes"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Phase is one node-local restart phase of a closure (Takeover.md, R17
// addendum, "Restart phases and readiness mapping"). Phases run in this order.
type Phase uint8

const (
	Starting    Phase = iota + 1 // fresh lifetime, hints loaded; nothing of the old journal read
	Excluding                    // positive exclusion of the old lifetime
	LocalVerify                  // read-only verification of every local origin stream
	Discovering                  // verified authority and sequencer; scope classified
	Reconciling                  // LifetimeReport against A's ledger, A's LifetimeSeal
	Installing                   // sealed tails released, reports appended, successor installed
	Serving                      // eligible origin; CATCHING_UP runs in the background
)

var phaseNames = map[Phase]string{Starting: "STARTING", Excluding: "EXCLUDING", LocalVerify: "LOCAL_VERIFY", Discovering: "DISCOVERING",
	Reconciling: "RECONCILING", Installing: "INSTALLING", Serving: "SERVING"}

func (p Phase) String() string {
	if s, ok := phaseNames[p]; ok {
		return s
	}
	return "UNKNOWN"
}

// Hold is a state that stops a phase without leaving it.
type Hold uint8

const (
	Running       Hold = iota // no hold
	Waiting                   // WAITING(reason): a missing fact; never a liveness failure
	NeedsOperator             // NEEDS_OPERATOR(reason)
	Quarantined               // QUARANTINED: conflicting or missing durable evidence
)

// Wait and quarantine reasons named by the addendum.
const (
	ReasonExclusion       = "exclusion"
	ReasonCoordination    = "coordination"
	ReasonSequencer       = "sequencer-transition"
	ReasonPartner         = "partner-transition"
	ReasonGrantNotDurable = "origin-grant-not-durable"
	ReasonUnknownBoundary = "unknown-boundary"
	ReasonLocalStorage    = "local-storage"
	ReasonNotMember       = "not-member"
	ReasonUnknownStatus   = "unknown-status" // R22: a status outside the defined phases and holds
	quarantinePrefix      = "quarantined:"
	adminRecovering       = "RECOVERING"
	adminServing          = "SERVING"
	adminBlocked          = "BLOCKED"
)

// Status is the restart state of one closure. RecoveryReady is carried
// unchanged into a WAITING hold from the phase that entered it.
type Status struct {
	Closure       record.UUID
	Phase         Phase
	Hold          Hold
	Reason        string
	RecoveryReady bool
	// LocalEvidence marks a QUARANTINED hold over local evidence, which
	// withdraws RecoveryReady; remote-only quarantine keeps it.
	LocalEvidence bool
}

// Readiness is the three independent readiness conditions plus the admin
// projection of one closure.
type Readiness struct {
	Alive, RecoveryReady, ServingReady bool
	Admin, WaitReason                  string
}

// Valid reports whether the phase and the hold are ones the addendum defines.
func (s Status) Valid() bool {
	return s.Phase >= Starting && s.Phase <= Serving && s.Hold <= Quarantined
}

// Readiness maps a status onto the addendum's readiness table. Alive is always
// true: waiting is not a liveness failure. A status outside the defined
// phases and holds fails closed (R22): neither RecoveryReady nor
// ServingReady, RECOVERING with reason ReasonUnknownStatus.
func (s Status) Readiness() Readiness {
	r := Readiness{Alive: true}
	if !s.Valid() {
		r.Admin, r.WaitReason = adminRecovering, ReasonUnknownStatus
		return r
	}
	switch s.Hold {
	case Waiting:
		r.RecoveryReady, r.Admin, r.WaitReason = s.RecoveryReady, adminRecovering, s.Reason
	case NeedsOperator:
		r.RecoveryReady, r.Admin, r.WaitReason = s.Reason != ReasonLocalStorage, adminBlocked, s.Reason
	case Quarantined:
		r.RecoveryReady, r.Admin, r.WaitReason = !s.LocalEvidence, adminBlocked, quarantinePrefix+s.Reason
	default:
		r.RecoveryReady = s.Phase >= Discovering
		r.ServingReady = s.Phase == Serving
		r.Admin, r.WaitReason = adminRecovering, s.Phase.String()
		if r.ServingReady {
			r.Admin, r.WaitReason = adminServing, s.Reason // empty, or catch-up lag
		}
	}
	return r
}

// Summarize is the node-wide admin value: BLOCKED if any closure is blocked,
// else RECOVERING if any recovers, else SERVING. The reason names the first
// non-serving closure in UUID order, followed by its reason.
func Summarize(all []Status) (admin, reason string) {
	sorted := slices.Clone(all)
	slices.SortFunc(sorted, func(a, b Status) int { return bytes.Compare(a.Closure[:], b.Closure[:]) })
	admin = adminServing
	for _, s := range sorted {
		r := s.Readiness()
		if r.Admin == adminServing {
			continue
		}
		if reason == "" {
			reason = s.Closure.String() + " " + r.WaitReason
		}
		if r.Admin == adminBlocked || admin == adminServing {
			admin = r.Admin
		}
	}
	return admin, reason
}
