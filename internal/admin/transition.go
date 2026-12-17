package admin

import (
	"context"
	"encoding/json"
)

// transitionOperation is the opt-in transition observation (RC09 Status,
// W1). Without a Config.Transition hook, the default, it is an unrecognized
// operation exactly as before: denied and audited like every other unknown
// name.
const transitionOperation = "transition"

// Transitions is the node's crash-transition controller observation
// (Administration.md, "Transition status fields (RC02)"): one row per
// attempt the node runs. It is local observation, not authority: no field
// opens a gate.
type Transitions struct {
	Enabled  bool               `json:"enabled"`
	Attempts []TransitionStatus `json:"attempts"`
}

// TransitionStatus is one attempt's row, the RC09 Status projection.
type TransitionStatus struct {
	Closure        string              `json:"closure"`
	State          string              `json:"state"`
	WaitReason     string              `json:"wait_reason"`
	Transition     *TransitionPosition `json:"transition"`
	SourceReplica  *TransitionReplica  `json:"source_replica"`
	BytesRemaining *uint64             `json:"bytes_remaining"`
	OperatorNeeded bool                `json:"operator_needed"`
}

// TransitionPosition names the attempt, phase, step and hold.
type TransitionPosition struct {
	Attempt string `json:"attempt"`
	Phase   string `json:"phase"`
	Step    string `json:"step"`
	Hold    string `json:"hold"`
}

// TransitionReplica is the node whose bytes the current step copies or
// verifies.
type TransitionReplica struct {
	Node        string `json:"node"`
	Incarnation string `json:"incarnation"`
}

// transitionResponse answers an authorized transition read on the terms of
// readinessResponse: no control fields, no partial observation, one frame.
func (s *Server) transitionResponse(ctx context.Context, r Request) Response {
	response := Response{Version: protocolVersion}
	if r.Fault != "" || r.Enabled || r.ExpectedNode != "" || r.ExpectedVolume != "" || r.ExpectedGeneration != "" {
		response.Error = "transition has no control fields"
		return response
	}
	t, err := s.config.Transition(ctx)
	if err != nil {
		response.Error = "transition unavailable"
		return response
	}
	response.Transitions = &t
	if raw, err := json.Marshal(response); err != nil || len(raw)+1 > maxFrame {
		return Response{Version: protocolVersion, Error: "transition exceeds admin bound"}
	}
	return response
}
