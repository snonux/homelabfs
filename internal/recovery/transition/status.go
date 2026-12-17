package transition

// Status is the transition's admin projection (Administration.md,
// "Transition status fields (RC02)"). W1 serves it through the opt-in admin
// "transition" operation (normalnode.AdminTransitions), not in
// admin.VolumeStatus. They are observations, not authority: nothing here
// opens a gate.
type Status struct {
	State          string            `json:"state"`
	WaitReason     string            `json:"wait_reason"`
	Transition     *TransitionStatus `json:"transition"`
	SourceReplica  *Replica          `json:"source_replica"`
	BytesRemaining *uint64           `json:"bytes_remaining"`
	OperatorNeeded bool              `json:"operator_needed"`
}

// TransitionStatus names the attempt, phase, step and hold.
type TransitionStatus struct {
	Attempt string `json:"attempt"`
	Phase   string `json:"phase"`
	Step    string `json:"step"`
	Hold    string `json:"hold"`
}

// Replica is the node whose bytes the current step copies or verifies.
type Replica struct {
	Node        string `json:"node"`
	Incarnation string `json:"incarnation"`
}

// Result is the attempt's terminal state.
type Result uint8

const (
	Active     Result = iota // still running or held
	Finished                 // FINISHED after V1
	Superseded               // SUPERSEDED; never resumes
)

// status builds the projection of the controller's current position.
func (c *Controller) status() Status {
	if c.result == Superseded {
		return Status{State: "RECOVERING", WaitReason: "superseded"}
	}
	st := c.steps[min(c.cursor, len(c.steps)-1)]
	s := Status{Transition: &TransitionStatus{Attempt: c.cfg.Log.Attempt().String(), Phase: st.Phase().String(), Step: st.ID, Hold: c.hold.String()}}
	switch {
	case c.result == Finished:
		s.State = "SERVING"
	case c.hold == Running:
		s.State, s.WaitReason = "RECOVERING", st.Phase().String()
	case c.hold == Waiting:
		s.State, s.WaitReason = "RECOVERING", c.reason
	default:
		s.State, s.WaitReason, s.OperatorNeeded = "BLOCKED", c.reason, true
		if c.hold == Quarantined {
			s.WaitReason = "quarantined:" + c.reason
		}
	}
	if c.result == Active && c.source != nil {
		s.SourceReplica = &Replica{Node: c.source.Node.String(), Incarnation: c.source.Incarnation.String()}
	}
	if c.result == Active && c.bytes != nil {
		n := *c.bytes
		s.BytesRemaining = &n
	}
	return s
}
