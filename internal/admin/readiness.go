package admin

import (
	"context"
	"encoding/json"
)

// readinessOperation is the opt-in readiness observation (R22). Without a
// Config.Readiness hook, the default, it is an unrecognized operation
// exactly as before: denied and audited like every other unknown name.
const readinessOperation = "readiness"

// Readiness is the node's readiness observation (R22; Takeover.md, R17
// addendum, "Restart phases and readiness mapping"). Alive is per process;
// every other field is per closure. State and WaitReason are the node-wide
// summary: BLOCKED if any closure is blocked, else RECOVERING if any
// recovers or none is known, else SERVING. It is local observation, not
// distributed authority: no field opens a gate. One reply holds roughly 40
// closures before the 16 KiB admin frame refuses it.
type Readiness struct {
	Enabled    bool               `json:"enabled"`
	Alive      bool               `json:"alive"`
	State      string             `json:"state"`
	WaitReason string             `json:"wait_reason"`
	Closures   []ClosureReadiness `json:"closures"`
}

// ClosureReadiness is one closure's row. Phase is the restart phase name
// (UNKNOWN for no or an undefined status) and Hold one of "", WAITING,
// NEEDS_OPERATOR, QUARANTINED or UNKNOWN. RecoveryReady and ServingReady
// are the R17 conditions; State and WaitReason their admin projection
// (RECOVERING, SERVING or BLOCKED). Installed marks the closure of the
// node's installed authority; ServingAdmitted that this node admits serving
// for it now (ServingReady plus the R11 session gate), and
// OwnerOriginReady that A could also complete owner-origin work (B READY).
type ClosureReadiness struct {
	Closure          string `json:"closure"`
	Installed        bool   `json:"installed"`
	Phase            string `json:"phase"`
	Hold             string `json:"hold"`
	RecoveryReady    bool   `json:"recovery_ready"`
	ServingReady     bool   `json:"serving_ready"`
	ServingAdmitted  bool   `json:"serving_admitted"`
	OwnerOriginReady bool   `json:"owner_origin_ready"`
	State            string `json:"state"`
	WaitReason       string `json:"wait_reason"`
}

// readinessResponse answers an authorized readiness read. A request with
// control fields, a failing hook and an observation that would not fit one
// admin frame report an error, never a partial observation. As for lag,
// the control-field check lives here so that without a hook the name stays
// an unrecognized operation.
func (s *Server) readinessResponse(ctx context.Context, r Request) Response {
	response := Response{Version: protocolVersion}
	if r.Fault != "" || r.Enabled || r.ExpectedNode != "" || r.ExpectedVolume != "" || r.ExpectedGeneration != "" {
		response.Error = "readiness has no control fields"
		return response
	}
	readiness, err := s.config.Readiness(ctx)
	if err != nil {
		response.Error = "readiness unavailable"
		return response
	}
	response.Readiness = &readiness
	if raw, err := json.Marshal(response); err != nil || len(raw)+1 > maxFrame {
		return Response{Version: protocolVersion, Error: "readiness exceeds admin bound"}
	}
	return response
}
