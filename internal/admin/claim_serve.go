package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"
)

// Serving csi-claim-provision (task yb5; docs/spec/CSI-records.md, "Provisioning a
// claim"). Off by default: only a server whose Config.ProvisionClaim is set
// dispatches it. It is a Control-level operation: it makes a claim that nobody
// holds, where there is none, and never moves or frees one. The server owns
// authorization, the confirmation, the target and the audit; the hook decides
// whether the volume may get a claim.

// OpCSIClaimProvision makes the first publication claim of the server's volume.
const OpCSIClaimProvision = "csi-claim-provision"

// The states of a CSIClaim.
const (
	CSIClaimCreated = "created"
	CSIClaimExists  = "exists" // nothing was changed
)

const (
	// claimTimeout is the time for the claim store. The audit and the answer come after it, so
	// the server then gives its connection ioTimeout anew (answerLate).
	claimTimeout = ioTimeout - 500*time.Millisecond
	// claimAnswer is how long the caller waits: longer than the server needs, unless other claims
	// wait before this one or the audit's disk hangs. Then the caller hears "outcome unknown".
	claimAnswer = claimTimeout + 2*ioTimeout
)

// answerLate writes an answer that a slow claim store may have held up until the deadline of
// the connection. Without a new one the caller would get none, and not hear why.
func answerLate(c *net.UnixConn, response Response) {
	if c.SetDeadline(time.Now().Add(ioTimeout)) == nil {
		_ = writeFrame(c, response)
	}
}

// uncertain adds to an error without an answer what the caller must know: the effect may be there.
func uncertain(err error) error {
	if errors.Is(err, ErrNoAnswer) {
		return fmt.Errorf("%w (%w; the claim store may be slow)", ErrUncertain, err)
	}
	return err
}

// ErrUncertain in a hook's error means that the effect may have happened.
var ErrUncertain = errors.New("outcome unknown; ask again")

// CSIClaim reports the oldest holder and counts all shared reader slots.
type CSIClaim struct {
	State    string `json:"state"`
	Worker   string `json:"worker"` // empty: free
	Stage    uint64 `json:"stage"`
	Highest  uint64 `json:"highest"`
	Unproven int    `json:"unproven"`
	Readers  int    `json:"readers,omitempty"`
}

// CSIClaimRequest needs every field. Without the confirmation or with another
// target it is denied.
type CSIClaimRequest struct {
	Version            int    `json:"version"`
	Operation          string `json:"operation"`
	Confirm            string `json:"confirm,omitempty"`
	ExpectedNode       string `json:"expected_node,omitempty"`
	ExpectedVolume     string `json:"expected_volume,omitempty"`
	ExpectedGeneration string `json:"expected_generation,omitempty"`
}

// CSIClaimConfirmation is what the operator states: no host ever staged the volume.
func CSIClaimConfirmation(volume string) string { return "first claim of " + volume }

// serveClaim answers raw if it names the operation and the hook is set.
func (s *Server) serveClaim(peer Peer, raw []byte) (Response, bool) {
	var head struct {
		Operation string `json:"operation"`
	}
	if s.config.ProvisionClaim == nil || json.Unmarshal(raw, &head) != nil || head.Operation != OpCSIClaimProvision {
		return Response{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), claimTimeout)
	defer cancel()
	response := Response{Version: protocolVersion}
	var r CSIClaimRequest
	keys, err := StrictJSONKeys(raw, maxFrame, &r)
	exact := []string{"version", "operation", "confirm", "expected_node", "expected_volume", "expected_generation"}
	other := func(k string) bool { return !slices.Contains(exact, k) } // also another spelling
	if err != nil || slices.ContainsFunc(keys, other) || r.Version != protocolVersion || r.Operation != OpCSIClaimProvision {
		response.Error = "invalid request"
		return response, true
	}
	for _, v := range []string{r.ExpectedNode, r.ExpectedVolume, r.ExpectedGeneration} {
		if v != "" && !validTarget(v) {
			response.Error = "invalid request"
			return response, true
		}
	}
	return s.provisionClaim(ctx, peer, r), true
}

// provisionClaim brackets the effect between its audit events, like dispatch.
func (s *Server) provisionClaim(ctx context.Context, peer Peer, r CSIClaimRequest) Response {
	s.control.Lock()
	defer s.control.Unlock()
	response := Response{Version: protocolVersion}
	event := Request{Operation: OpCSIClaimProvision, ExpectedNode: r.ExpectedNode, ExpectedVolume: r.ExpectedVolume, ExpectedGeneration: r.ExpectedGeneration}
	outcome := "denied"
	if s.authorized(peer, Control) && r.Confirm == CSIClaimConfirmation(s.config.VolumeID) &&
		r.ExpectedNode == s.config.NodeID && r.ExpectedVolume == s.config.VolumeID && r.ExpectedGeneration == s.config.Generation {
		outcome = "requested"
	}
	if err := s.audit(ctx, peer, event, outcome); err != nil {
		response.Error = "audit unavailable; control denied"
		return response
	}
	if outcome == "denied" {
		response.Error = "control denied or unsupported"
		return response
	}
	claim, err := s.config.ProvisionClaim(ctx)
	switch {
	case errors.Is(err, ErrUncertain):
		outcome, response.Error = "uncertain", err.Error()
	case err != nil:
		outcome, response.Error = "rejected", err.Error()
	default:
		outcome, response.CSIClaim = "applied", &claim
		if claim.State != CSIClaimCreated {
			outcome = "unchanged"
		}
	}
	// The effect is done: its record does not depend on the request's time.
	if err := s.audit(context.WithoutCancel(ctx), peer, event, outcome); err != nil {
		response.Error = "audit completion failed; inspect audit and claim before retry"
	}
	return response
}

// CallCSIClaim sends the request to the private socket after the same server
// checks as Call.
func CallCSIClaim(ctx context.Context, path string, r CSIClaimRequest) (CSIClaim, error) {
	r.Version, r.Operation = protocolVersion, OpCSIClaimProvision
	response, err := exchangeWithin(ctx, path, r, 0, claimAnswer)
	if err != nil {
		return CSIClaim{}, uncertain(err)
	}
	if response.CSIClaim == nil {
		return CSIClaim{}, uncertain(fmt.Errorf("%w: it names no claim", ErrNoAnswer))
	}
	return *response.CSIClaim, nil
}
