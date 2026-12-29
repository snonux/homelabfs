package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
)

// Serving csi-refused-end (task fc5; docs/spec/CSI-records.md, "Ending a refused stage").
// Off by default: only a server whose Config.EndRefused is set dispatches it. It ends the
// record of a stage that is never served again, and makes nothing serve. It gives up a
// claim only with the longer confirmation. It is Control-level like csi-claim-provision,
// for the daemon's UID only. The server owns authorization, the confirmation, the target
// and the audit; the hook decides whether there is such a stage.

// OpCSIRefusedEnd ends the stage that got IO because of its claim.
const OpCSIRefusedEnd = "csi-refused-end"

// CSIRefusedRequest needs every field. Without one of the two confirmations, or with
// another target, it is denied.
type CSIRefusedRequest struct {
	Version            int    `json:"version"`
	Operation          string `json:"operation"`
	Stage              uint64 `json:"stage"`
	Confirm            string `json:"confirm,omitempty"`
	ExpectedNode       string `json:"expected_node,omitempty"`
	ExpectedVolume     string `json:"expected_volume,omitempty"`
	ExpectedGeneration string `json:"expected_generation,omitempty"`
}

// CSIRefusedEnded is the answer once the stage's record is gone.
type CSIRefusedEnded struct {
	Stage uint64 `json:"ended_stage"`
}

// CSIRefusedAudit is what an audit event of the operation adds: the stage, and whether the
// operator also stated that no other host has one now.
type CSIRefusedAudit struct {
	Stage       uint64 `json:"stage"`
	NoOtherHost bool   `json:"no_other_host"`
}

// CSIRefusedConfirmation is what the operator states: the guest has the stage no longer
// mounted; with alone also that no other host has one now. The second is needed if the claim
// names the stage again or is older than it: such a claim does not show who has the volume,
// and this host can stage again after the end. A stage that another host had and ended does no
// harm: the refused one is not served again, so its guest's old pages cannot land on newer data.
func CSIRefusedConfirmation(volume string, stage uint64, alone bool) string {
	text := "stage " + strconv.FormatUint(stage, 10) + " of " + volume + " is unmounted in the guest"
	if alone {
		text += " and no other host has a stage now"
	}
	return text
}

// serveRefused answers raw if it names the operation and the hook is set.
func (s *Server) serveRefused(peer Peer, raw []byte) (Response, bool) {
	var head struct {
		Operation string `json:"operation"`
	}
	if s.config.EndRefused == nil || json.Unmarshal(raw, &head) != nil || head.Operation != OpCSIRefusedEnd {
		return Response{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), claimTimeout)
	defer cancel()
	var r CSIRefusedRequest
	keys, err := StrictJSONKeys(raw, maxFrame, &r)
	exact := []string{"version", "operation", "stage", "confirm", "expected_node", "expected_volume", "expected_generation"}
	other := func(k string) bool { return !slices.Contains(exact, k) } // also another spelling
	bad := func(v string) bool { return v != "" && !validTarget(v) }
	if err != nil || slices.ContainsFunc(keys, other) || r.Version != protocolVersion || r.Operation != OpCSIRefusedEnd || r.Stage == 0 ||
		slices.ContainsFunc([]string{r.ExpectedNode, r.ExpectedVolume, r.ExpectedGeneration}, bad) {
		return Response{Version: protocolVersion, Error: "invalid request"}, true
	}
	return s.endRefused(ctx, peer, r), true
}

// endRefused brackets the effect between its audit events, like provisionClaim.
func (s *Server) endRefused(ctx context.Context, peer Peer, r CSIRefusedRequest) Response {
	s.control.Lock()
	defer s.control.Unlock()
	response := Response{Version: protocolVersion}
	alone := r.Confirm == CSIRefusedConfirmation(s.config.VolumeID, r.Stage, true)
	audit := func(ctx context.Context, outcome string) error {
		return s.config.Audit(ctx, Event{Time: time.Now().UTC(), Peer: peer, NodeID: s.config.NodeID, VolumeID: s.config.VolumeID, Generation: s.config.Generation,
			Operation: OpCSIRefusedEnd, Outcome: outcome, ExpectedNode: r.ExpectedNode, ExpectedVolume: r.ExpectedVolume, ExpectedGeneration: r.ExpectedGeneration,
			CSIRefused: &CSIRefusedAudit{Stage: r.Stage, NoOtherHost: alone}})
	}
	outcome := "denied"
	if s.authorized(peer, Control) && (alone || r.Confirm == CSIRefusedConfirmation(s.config.VolumeID, r.Stage, false)) &&
		r.ExpectedNode == s.config.NodeID && r.ExpectedVolume == s.config.VolumeID && r.ExpectedGeneration == s.config.Generation {
		outcome = "requested"
	}
	if err := audit(ctx, outcome); err != nil {
		response.Error = "audit unavailable; control denied"
		return response
	}
	if outcome == "denied" {
		response.Error = "control denied or unsupported"
		return response
	}
	err := s.config.EndRefused(ctx, r.Stage, alone)
	switch {
	case errors.Is(err, ErrUncertain):
		outcome, response.Error = "uncertain", err.Error()
	case err != nil:
		outcome, response.Error = "rejected", err.Error()
	default:
		outcome, response.CSIRefused = "applied", &CSIRefusedEnded{Stage: r.Stage}
	}
	// The effect is done: its record does not depend on the request's time.
	if err := audit(context.WithoutCancel(ctx), outcome); err != nil {
		response.Error = "audit completion failed; inspect audit and records before retry"
	}
	return response
}

// CallCSIRefusedEnd sends the request to the private socket after the same server checks
// as Call.
func CallCSIRefusedEnd(ctx context.Context, path string, r CSIRefusedRequest) (CSIRefusedEnded, error) {
	r.Version, r.Operation = protocolVersion, OpCSIRefusedEnd
	response, err := exchangeWithin(ctx, path, r, 0, claimAnswer)
	if err != nil {
		return CSIRefusedEnded{}, uncertain(err)
	}
	if response.CSIRefused == nil {
		return CSIRefusedEnded{}, uncertain(fmt.Errorf("%w: it names no stage", ErrNoAnswer))
	}
	return *response.CSIRefused, nil
}
