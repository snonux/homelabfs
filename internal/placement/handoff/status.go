package handoff

// Status is the attempt's projection. States: RESERVING (phase 1, the
// predecessor still serves), CLOSED (phases 2-5, admission gated), OPEN
// (FINISHED: the successor serves), CANCELED, SUPERSEDED, FALLTHROUGH (a
// lost transfer or lost continuity: never reopens, waits for crash
// recovery). It is an observation, never authority.
type Status struct {
	Attempt        string `json:"attempt"`
	State          string `json:"state"`
	Phase          string `json:"phase"`
	Hold           string `json:"hold"`
	WaitReason     string `json:"wait_reason"`
	OperatorNeeded bool   `json:"operator_needed"`
}

func (c *Controller) status() Status {
	s := Status{Attempt: c.cfg.Log.Attempt().String(), Hold: c.hold.String(), WaitReason: c.reason}
	if c.cursor < len(Phases) {
		s.Phase = Phases[c.cursor].String()
	}
	switch {
	case c.result == Finished:
		s.State = "OPEN"
	case c.result == Canceled:
		s.State = "CANCELED"
	case c.result == Superseded:
		s.State = "SUPERSEDED"
	case c.fallen != "":
		s.State, s.WaitReason = "FALLTHROUGH", fallThroughPrefix+c.fallen
	case c.intents[Close]:
		s.State = "CLOSED"
	default:
		s.State = "RESERVING"
	}
	if c.result == Active && c.fallen == "" && (c.hold == NeedsOperator || c.hold == Quarantined) {
		s.OperatorNeeded = true
		if c.hold == Quarantined {
			s.WaitReason = "quarantined:" + c.reason
		}
	}
	return s
}
