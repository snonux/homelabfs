package normalnode

// The RC09 transition Status on the admin socket (W1). A node with
// readiness gating can attach the crash-transition attempts it runs
// (AttachTransition); AdminTransitions is the admin.Config.Transition hook
// that projects each attempt's transition.Status. Observation only: an
// attempt's status never reports readiness and opens no gate. The attempt's
// participant at this node (TransitionParticipant, task 255) is what routes
// its install through Replication.Install and reports readiness.

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// TransitionSource is one running attempt (*transition.Controller).
type TransitionSource interface {
	Status() transition.Status
}

// attachedTransition is one attempt and the closure it recovers.
type attachedTransition struct {
	closure record.UUID
	source  TransitionSource
}

// AttachTransition adds an attempt over closure to the admin observation.
// It needs readiness gating; attempts stay attached for the lifetime.
func (n *Node) AttachTransition(closure record.UUID, source TransitionSource) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch {
	case n.readiness == nil:
		return errReadinessOff
	case n.closed || source == nil || !closure.Valid():
		return fmt.Errorf("normalnode: closed node, no attempt or no closure")
	}
	n.transitions = append(n.transitions, attachedTransition{closure: closure, source: source})
	return nil
}

// AdminTransitions is the admin.Config.Transition hook: one row per
// attached attempt, in attach order. It fails when gating is off.
func (n *Node) AdminTransitions(ctx context.Context) (admin.Transitions, error) {
	if err := ctx.Err(); err != nil {
		return admin.Transitions{}, err
	}
	n.mu.Lock()
	attached := append([]attachedTransition(nil), n.transitions...)
	gated := n.readiness != nil
	n.mu.Unlock()
	if !gated {
		return admin.Transitions{}, errReadinessOff
	}
	out := admin.Transitions{Enabled: true, Attempts: []admin.TransitionStatus{}}
	for _, a := range attached {
		out.Attempts = append(out.Attempts, transitionRow(a.closure, a.source.Status()))
	}
	return out, nil
}

// transitionRow projects one transition.Status onto the admin row.
func transitionRow(closure record.UUID, s transition.Status) admin.TransitionStatus {
	row := admin.TransitionStatus{Closure: closure.String(), State: s.State, WaitReason: s.WaitReason, BytesRemaining: s.BytesRemaining, OperatorNeeded: s.OperatorNeeded}
	if t := s.Transition; t != nil {
		row.Transition = &admin.TransitionPosition{Attempt: t.Attempt, Phase: t.Phase, Step: t.Step, Hold: t.Hold}
	}
	if r := s.SourceReplica; r != nil {
		row.SourceReplica = &admin.TransitionReplica{Node: r.Node, Incarnation: r.Incarnation}
	}
	return row
}
