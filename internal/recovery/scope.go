package recovery

import (
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Path is the per-closure restart path of the restarting node (Takeover.md,
// R17 addendum, "Restart scope for 7r3").
type Path uint8

const (
	// Restart is the 7r3 origin-only or replica-only restart under a
	// continuous A.
	Restart Path = iota + 1
	// SequencerTransition: the node is A; only the full crash transition
	// (er3) resumes the closure.
	SequencerTransition
	// PartnerTransition: the node is B; only fr3 installs a replacement.
	PartnerTransition
	// NotMember: the node is not in S for this closure.
	NotMember
)

// Scope classifies one closure for the restarting node. Replica reports
// membership in R of any closure volume (it adds CATCHING_UP after SERVING).
type Scope struct {
	Path    Path
	Replica bool
}

// ScopeOf classifies a closure by the verified installed authority. The
// sequencer and partner roles are decided by node, not incarnation: a
// restart of A's or B's node always changes that incarnation.
func ScopeOf(a record.NormalAuthority, node record.UUID) Scope {
	var s Scope
	for _, v := range a.Volumes {
		s.Replica = s.Replica || slices.Contains(v.Replicas, node)
	}
	switch {
	case !slices.Contains(a.Admitted, node):
		s.Path = NotMember
	case node == a.Sequencer.Node:
		s.Path = SequencerTransition
	case node == a.OwnerPartner.Node:
		s.Path = PartnerTransition
	default:
		s.Path = Restart
	}
	return s
}

// hold returns the WAITING reason that a non-restart path imposes, or "".
func (s Scope) hold() (Hold, string) {
	switch s.Path {
	case Restart:
		return Running, ""
	case SequencerTransition:
		return Waiting, ReasonSequencer
	case PartnerTransition:
		return Waiting, ReasonPartner
	}
	return NeedsOperator, ReasonNotMember
}
