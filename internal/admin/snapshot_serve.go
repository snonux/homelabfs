package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Serving the snapshot barrier operations (W10, task t15;
// docs/spec/Backup-policy.md, "Admin barrier operations"). Off by default:
// only a server whose Config.Snapshot is set dispatches
// snapshot-barrier-request, snapshot-barrier-status, snapshot-hold-ack and
// snapshot-barrier-release, and only that server reads frames above the
// admin1.0 bound for them (a 256 KiB allowlist travels with the request).
// The server owns authorization, the expected-target binding and the audit;
// the service, internal/snapshot/barrier.Service, owns every barrier check.
// It answers rollback-preview itself, with a refusal that names what a preview
// still lacks. backup-release without its own hook (backup_release_serve.go)
// stays reserved: denied and audited.

// maxSnapshotFrame bounds one snapshot request or reply frame: the
// allowlist and request documents in base64, or a status that lists 256
// waiting entries.
const maxSnapshotFrame = 512 << 10

// SnapshotRequest is one snapshot barrier admin request. Request, Allowlist
// and Ack carry exact canonical document bytes (base64 in JSON). Each
// operation takes only its own fields; the expected target, all three or
// none, is for the Control operations.
type SnapshotRequest struct {
	Version            int    `json:"version"`
	Operation          string `json:"operation"`
	Set                string `json:"set,omitempty"`
	Request            []byte `json:"request,omitempty"`
	Allowlist          []byte `json:"allowlist,omitempty"`
	Ack                []byte `json:"ack,omitempty"`
	Abort              bool   `json:"abort,omitempty"`
	ExpectedNode       string `json:"expected_node,omitempty"`
	ExpectedVolume     string `json:"expected_volume,omitempty"`
	ExpectedGeneration string `json:"expected_generation,omitempty"`
}

// SnapshotReply is the answer of a served snapshot operation: the barrier's
// state, or the reason of a refusal.
type SnapshotReply struct {
	Status  *SnapshotBarrierStatus `json:"status,omitempty"`
	Refusal string                 `json:"refusal,omitempty"`
}

// SnapshotAudit is what an audit event says about a snapshot operation.
type SnapshotAudit struct {
	Set     string `json:"set,omitempty"`
	Phase   string `json:"phase,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Node    string `json:"node,omitempty"`
	Dataset string `json:"dataset,omitempty"`
	// The fields of backup-release (ab5). With the event's peer they are
	// everything the approval token holds.
	Mode           string `json:"mode,omitempty"`
	RequestSHA256  string `json:"request_sha256,omitempty"`
	ApprovalSHA256 string `json:"approval_sha256,omitempty"`
	ApprovalNonce  string `json:"approval_nonce,omitempty"`
}

// SnapshotService runs the barrier. No call waits for a gate, a capture or
// a hold: a request returns once the barrier is accepted, and status never
// waits at all. An error with a SnapshotRefusal method names its reason.
type SnapshotService interface {
	BarrierRequest(ctx context.Context, request, allowlist []byte) (SnapshotBarrierStatus, error)
	BarrierStatus(ctx context.Context, set string) (SnapshotBarrierStatus, error)
	BarrierHoldAck(ctx context.Context, ack []byte) (SnapshotBarrierStatus, error)
	BarrierRelease(ctx context.Context, set string, abort bool) (SnapshotBarrierStatus, error)
}

// snapshotFields are the fields each served operation takes; all but abort
// are required.
var snapshotFields = map[string][]string{
	OpSnapshotBarrierStatus:  {"set"},
	OpSnapshotBarrierRequest: {"request", "allowlist"},
	OpSnapshotHoldAck:        {"ack"},
	OpSnapshotBarrierRelease: {"set", "abort"},
	OpRollbackPreview:        {},
}

// previewUnavailable is the answer to every rollback-preview (task ab5). A
// preview shows an operator what a rollback would lose. Without all of these
// parts it would only look complete, so there is none until they exist.
type previewUnavailable struct{}

func (previewUnavailable) Error() string {
	return "admin: rollback-preview: not available: it needs the evidence report of a recovery inspection, the result of a restore validation of the set, " +
		"and a survey for a rollback (the present cuts, the suffixes that it excludes, and A and B); this daemon has none of them, and nothing was inspected or changed"
}

func (previewUnavailable) SnapshotRefusal() string { return "preview-unavailable" }

// decodeSnapshotRequest refuses unknown, duplicate, null, missing and
// foreign fields, trailing data and a partial or invalid expected target.
func decodeSnapshotRequest(raw []byte) (SnapshotRequest, error) {
	var r SnapshotRequest
	keys, err := StrictJSONKeys(raw, maxSnapshotFrame, &r)
	if err != nil {
		return r, err
	}
	fields, ok := snapshotFields[r.Operation]
	if !ok || r.Version != protocolVersion {
		return r, errors.New("admin: snapshot request version/operation")
	}
	target := []string{"expected_node", "expected_volume", "expected_generation"}
	expected := 0
	for _, k := range keys {
		switch {
		case k == "version", k == "operation", slices.Contains(fields, k):
		case slices.Contains(target, k) && snapshotLevels[r.Operation] == Control:
			expected++
		default:
			return r, fmt.Errorf("admin: %s takes no field %q", r.Operation, k)
		}
	}
	for _, f := range fields {
		if f != "abort" && !slices.Contains(keys, f) {
			return r, fmt.Errorf("admin: %s requires %s", r.Operation, f)
		}
	}
	if slices.Contains(fields, "set") {
		if err := checkUUID(r.Set); err != nil {
			return r, err
		}
	}
	if expected == 0 {
		return r, nil
	}
	for _, v := range []string{r.ExpectedNode, r.ExpectedVolume, r.ExpectedGeneration} {
		if expected != len(target) || !validTarget(v) {
			return r, errors.New("admin: expected target requires all three valid identity fields")
		}
	}
	return r, nil
}

func validTarget(v string) bool {
	return v != "" && len(v) <= 64 && !slices.ContainsFunc([]rune(v), func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// serveSnapshot answers raw when it names a served snapshot operation and
// the hook is set; ok is false otherwise.
func (s *Server) serveSnapshot(ctx context.Context, peer Peer, raw []byte) (Response, bool) {
	var head struct {
		Operation string `json:"operation"`
	}
	if s.config.Snapshot == nil || json.Unmarshal(raw, &head) != nil || snapshotFields[head.Operation] == nil {
		return Response{}, false
	}
	response := Response{Version: protocolVersion}
	r, err := decodeSnapshotRequest(raw)
	if err != nil {
		response.Error = "invalid request"
		return response, true
	}
	authorized := s.authorized(peer, snapshotLevels[r.Operation])
	if snapshotLevels[r.Operation] != Read {
		return s.snapshotControl(ctx, peer, r, authorized), true
	}
	if !authorized {
		response.Error = "permission denied"
		return response, true
	}
	if r.Operation == OpRollbackPreview {
		return snapshotResponse(SnapshotBarrierStatus{}, previewUnavailable{}), true
	}
	status, err := s.config.Snapshot.BarrierStatus(ctx, r.Set)
	return snapshotResponse(status, err), true
}

// snapshotControl brackets one control between its audit events, like
// dispatch: a failed intent record denies it.
func (s *Server) snapshotControl(ctx context.Context, peer Peer, r SnapshotRequest, authorized bool) Response {
	s.control.Lock()
	defer s.control.Unlock()
	response := Response{Version: protocolVersion}
	target := r.ExpectedNode == "" || r.ExpectedNode == s.config.NodeID && r.ExpectedVolume == s.config.VolumeID && r.ExpectedGeneration == s.config.Generation
	about := snapshotSubject(r)
	outcome := "denied"
	if authorized && target {
		outcome = "requested"
	}
	if err := s.auditSnapshot(ctx, peer, r, outcome, about); err != nil {
		response.Error = "audit unavailable; control denied"
		return response
	}
	if outcome == "denied" {
		response.Error = "control denied or unsupported"
		return response
	}
	status, err := s.snapshotEffect(ctx, r)
	outcome, about.Phase = "applied", status.Phase
	if err != nil {
		outcome, about.Reason = "rejected", snapshotRefusal(err)
		if about.Reason == "" {
			about.Reason = "error"
		}
		// A refused hold-ack ends the barrier: record the phase reached.
		if now, err := s.config.Snapshot.BarrierStatus(ctx, about.Set); about.Set != "" && err == nil {
			about.Phase = now.Phase
		}
	}
	response = snapshotResponse(status, err)
	// The effect is done: its record does not depend on the request's time.
	if err := s.auditSnapshot(context.WithoutCancel(ctx), peer, r, outcome, about); err != nil {
		response.Error = "audit completion failed; inspect audit and status before retry"
	}
	return response
}

func (s *Server) snapshotEffect(ctx context.Context, r SnapshotRequest) (SnapshotBarrierStatus, error) {
	switch r.Operation {
	case OpSnapshotBarrierRequest:
		return s.config.Snapshot.BarrierRequest(ctx, r.Request, r.Allowlist)
	case OpSnapshotHoldAck:
		return s.config.Snapshot.BarrierHoldAck(ctx, r.Ack)
	}
	return s.config.Snapshot.BarrierRelease(ctx, r.Set, r.Abort)
}

// snapshotSubject names what the audit events of r are about. A document
// that does not decode stays unnamed; the service refuses it.
func snapshotSubject(r SnapshotRequest) SnapshotAudit {
	switch r.Operation {
	case OpSnapshotBarrierRequest:
		if d, err := DecodeSnapshotBarrierRequest(r.Request); err == nil {
			return SnapshotAudit{Set: d.Set}
		}
	case OpSnapshotHoldAck:
		if d, err := DecodeSnapshotHoldAck(r.Ack); err == nil {
			return SnapshotAudit{Set: d.Set, Node: d.Node, Dataset: d.Dataset}
		}
	}
	return SnapshotAudit{Set: r.Set}
}

func (s *Server) auditSnapshot(ctx context.Context, p Peer, r SnapshotRequest, outcome string, about SnapshotAudit) error {
	return s.config.Audit(ctx, Event{Time: time.Now().UTC(), Peer: p, NodeID: s.config.NodeID, VolumeID: s.config.VolumeID, Generation: s.config.Generation,
		Operation: r.Operation, Outcome: outcome, ExpectedNode: r.ExpectedNode, ExpectedVolume: r.ExpectedVolume, ExpectedGeneration: r.ExpectedGeneration,
		Snapshot: &about})
}

func snapshotResponse(status SnapshotBarrierStatus, err error) Response {
	if err != nil {
		return Response{Version: protocolVersion, Error: err.Error(), Snapshot: &SnapshotReply{Refusal: snapshotRefusal(err)}}
	}
	return Response{Version: protocolVersion, Snapshot: &SnapshotReply{Status: &status}}
}

func snapshotRefusal(err error) string {
	var r interface{ SnapshotRefusal() string }
	if errors.As(err, &r) {
		return r.SnapshotRefusal()
	}
	return ""
}

// CallSnapshot sends one snapshot request to the private socket after the
// same server checks as Call. The reply is returned with a response error.
func CallSnapshot(ctx context.Context, path string, r SnapshotRequest) (SnapshotReply, error) {
	r.Version = protocolVersion
	frame, err := json.Marshal(r)
	if err != nil {
		return SnapshotReply{}, err
	}
	if _, err := decodeSnapshotRequest(frame); err != nil {
		return SnapshotReply{}, err
	}
	c, err := dialPrivate(ctx, path, 0)
	if err != nil {
		return SnapshotReply{}, err
	}
	defer func() { _ = c.Close() }()
	if err := exchangeDeadline(ctx, c, ioTimeout); err != nil {
		return SnapshotReply{}, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if _, err := c.Write(append(frame, '\n')); err != nil {
		return SnapshotReply{}, err
	}
	raw, err := readFrameLimit(c, maxSnapshotFrame)
	if err != nil {
		return SnapshotReply{}, err
	}
	var response Response
	if err := json.Unmarshal(raw, &response); err != nil {
		return SnapshotReply{}, err
	}
	if response.Version != protocolVersion {
		return SnapshotReply{}, errors.New("unsupported admin response")
	}
	var reply SnapshotReply
	if response.Snapshot != nil {
		reply = *response.Snapshot
	}
	if response.Error != "" {
		return reply, errors.New(response.Error)
	}
	return reply, nil
}
