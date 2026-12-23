package admin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Serving backup-release (task ab5; docs/spec/Administration.md, "Snapshot
// barrier operations"). Off by default: only a server whose
// Config.BackupRelease is set dispatches it. The server owns the Recovery
// level, the confirmation, the approval token and the audit; the service,
// internal/snapshot/barrier.Service, owns every check of the set.

// maxBackupReleaseFrame bounds one request: a 4 MiB manifest and an inventory
// chain in base64. Every other operation keeps its own bound.
const maxBackupReleaseFrame = 8 << 20

// backupReleaseTimeout replaces ioTimeout for a request above the server's
// other bounds, once it has arrived: decoding megabytes takes a slow host
// longer, and an answer cut off leaves the caller without the result.
const backupReleaseTimeout = 10 * time.Second

// BackupReleaser runs one admitted release. An error with a SnapshotRefusal
// method names its reason.
type BackupReleaser interface {
	BackupRelease(ctx context.Context, in BackupReleaseInput) (BackupReleaseResult, error)
}

// BackupReleaseHook serves backup-release for the peers that Policy lists for
// Recovery, which never include the daemon UID. Config.Authorize narrows them.
type BackupReleaseHook struct {
	Policy  Policy
	Service BackupReleaser
}

// BackupReleaseCall is the wire request. The documents carry exact canonical
// bytes (base64 in JSON). Confirm is BackupReleaseConfirmText for DISCARD and
// RETIRE. The expected target has all three fields or none.
type BackupReleaseCall struct {
	Version            int      `json:"version"`
	Operation          string   `json:"operation"`
	Request            []byte   `json:"request"`
	Manifest           []byte   `json:"manifest,omitempty"`
	Seal               []byte   `json:"seal,omitempty"`
	Inventory          [][]byte `json:"inventory,omitempty"`
	Confirm            string   `json:"confirm,omitempty"`
	ExpectedNode       string   `json:"expected_node,omitempty"`
	ExpectedVolume     string   `json:"expected_volume,omitempty"`
	ExpectedGeneration string   `json:"expected_generation,omitempty"`
}

// BackupReleaseReply is the result or the reason of a refusal. Approval is the
// token this call minted, present when the release recorded it: a repeat of an
// earlier release keeps that one's approval.
type BackupReleaseReply struct {
	Result   *BackupReleaseResult `json:"result,omitempty"`
	Approval []byte               `json:"approval,omitempty"`
	Refusal  string               `json:"refusal,omitempty"`
}

// backupRefusal is a refusal of the server itself.
type backupRefusal struct {
	reason string
	err    error
}

func (r backupRefusal) Error() string {
	return "admin: backup-release: " + r.reason + ": " + r.err.Error()
}
func (r backupRefusal) SnapshotRefusal() string { return r.reason }

func decodeBackupReleaseCall(raw []byte) (BackupReleaseCall, error) {
	var r BackupReleaseCall
	keys, err := StrictJSONKeys(raw, maxBackupReleaseFrame, &r)
	if err != nil {
		return r, err
	}
	if r.Version != protocolVersion || r.Operation != OpBackupRelease || len(r.Request) == 0 {
		return r, errors.New("admin: backup-release version, operation or request")
	}
	expected := 0
	for _, k := range []string{"expected_node", "expected_volume", "expected_generation"} {
		if slices.Contains(keys, k) {
			expected++
		}
	}
	for _, v := range []string{r.ExpectedNode, r.ExpectedVolume, r.ExpectedGeneration} {
		if expected != 0 && (expected != 3 || !validTarget(v)) {
			return r, errors.New("admin: expected target requires all three valid identity fields")
		}
	}
	return r, nil
}

// mayReleaseBackups reports whether the hook is set and admits peer.
func (s *Server) mayReleaseBackups(peer Peer) bool {
	hook := s.config.BackupRelease
	return hook != nil && hook.Policy.Allows(peer, Recovery) && (s.config.Authorize == nil || s.config.Authorize(peer, Recovery))
}

// serveBackupRelease answers raw when it names backup-release and the hook is
// set; ok is false otherwise. A peer without the Recovery level is denied and
// audited whatever it sent within the server's other bounds.
func (s *Server) serveBackupRelease(ctx context.Context, peer Peer, raw []byte) (Response, bool) {
	var head struct {
		Operation string `json:"operation"`
	}
	if s.config.BackupRelease == nil || json.Unmarshal(raw, &head) != nil || head.Operation != OpBackupRelease {
		return Response{}, false
	}
	admitted := s.mayReleaseBackups(peer)
	r, err := decodeBackupReleaseCall(raw)
	if err != nil && admitted {
		return Response{Version: protocolVersion, Error: "invalid request"}, true
	}
	if err != nil {
		r = BackupReleaseCall{}
	}
	s.control.Lock()
	defer s.control.Unlock()
	return s.backupRelease(ctx, peer, r, admitted), true
}

// backupRelease brackets one release between its audit events, as
// snapshotControl does: a failed intent record denies it. The intent event
// holds what the approval token is made of.
func (s *Server) backupRelease(ctx context.Context, peer Peer, r BackupReleaseCall, admitted bool) Response {
	response := Response{Version: protocolVersion}
	about, outcome := SnapshotAudit{}, "denied"
	if d, err := DecodeBackupReleaseRequest(r.Request); err == nil {
		h := sha256.Sum256(r.Request)
		about = SnapshotAudit{Set: d.Set, Mode: d.Mode, RequestSHA256: hex.EncodeToString(h[:])}
	}
	target := r.ExpectedNode == "" || r.ExpectedNode == s.config.NodeID && r.ExpectedVolume == s.config.VolumeID && r.ExpectedGeneration == s.config.Generation
	var approval []byte
	var refused error
	if admitted && target {
		outcome = "requested"
		var nonce [32]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			response.Error = "no approval nonce; control denied"
			return response
		}
		approval, refused = approveBackupRelease(r.Request, r.Confirm, peer, nonce)
		if approval != nil {
			about.ApprovalSHA256, about.ApprovalNonce = documentHash(approval), hex.EncodeToString(nonce[:])
		}
	}
	audit := func(ctx context.Context, outcome string) error {
		event := about
		return s.config.Audit(ctx, Event{Time: time.Now().UTC(), Peer: peer, NodeID: s.config.NodeID, VolumeID: s.config.VolumeID, Generation: s.config.Generation,
			Operation: OpBackupRelease, Outcome: outcome, ExpectedNode: r.ExpectedNode, ExpectedVolume: r.ExpectedVolume, ExpectedGeneration: r.ExpectedGeneration, Snapshot: &event})
	}
	if err := audit(ctx, outcome); err != nil {
		response.Error = "audit unavailable; control denied"
		return response
	}
	if outcome == "denied" {
		response.Error = "control denied or unsupported"
		return response
	}
	var result BackupReleaseResult
	err := refused
	if err == nil {
		result, err = s.config.BackupRelease.Service.BackupRelease(ctx, BackupReleaseInput{Request: r.Request, Manifest: r.Manifest, Seal: r.Seal, Inventory: r.Inventory, Approval: approval})
	}
	reply := &BackupReleaseReply{}
	response.BackupRelease = reply
	if err != nil {
		outcome, reply.Refusal, response.Error = "rejected", snapshotRefusal(err), err.Error()
		if about.Reason = reply.Refusal; about.Reason == "" {
			about.Reason = "error"
		}
	} else {
		outcome, reply.Result, about.Phase = "applied", &result, result.Status.Phase
		// The applied event names the approval that the record holds.
		switch recorded := result.ApprovalSHA256; {
		case recorded == nil:
			about.ApprovalSHA256, about.ApprovalNonce = "", ""
		case *recorded != about.ApprovalSHA256:
			about.ApprovalSHA256, about.ApprovalNonce = *recorded, ""
		default:
			reply.Approval = approval
		}
	}
	// The effect is done: its record does not depend on the request's time.
	if err := audit(context.WithoutCancel(ctx), outcome); err != nil {
		response.Error = "audit completion failed; inspect audit and status before retry"
	}
	return response
}

func documentHash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// CallBackupRelease sends one release to the private socket after the same
// server checks as Call. The reply is returned with a response error.
func CallBackupRelease(ctx context.Context, path string, r BackupReleaseCall) (BackupReleaseReply, error) {
	r.Version, r.Operation = protocolVersion, OpBackupRelease
	frame, err := json.Marshal(r)
	if err != nil {
		return BackupReleaseReply{}, err
	}
	if len(frame)+1 > maxBackupReleaseFrame {
		return BackupReleaseReply{}, fmt.Errorf("admin: backup-release request exceeds %d bytes", maxBackupReleaseFrame)
	}
	if _, err := decodeBackupReleaseCall(frame); err != nil {
		return BackupReleaseReply{}, err
	}
	c, err := dialPrivate(ctx, path, 0)
	if err != nil {
		return BackupReleaseReply{}, err
	}
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(ctx, ioTimeout+backupReleaseTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if _, err := c.Write(append(frame, '\n')); err != nil {
		return BackupReleaseReply{}, err
	}
	raw, err := readFrameLimit(c, maxSnapshotFrame)
	if err != nil {
		return BackupReleaseReply{}, err
	}
	var response Response
	if err := json.Unmarshal(raw, &response); err != nil {
		return BackupReleaseReply{}, err
	}
	if response.Version != protocolVersion {
		return BackupReleaseReply{}, errors.New("unsupported admin response")
	}
	var reply BackupReleaseReply
	if response.BackupRelease != nil {
		reply = *response.BackupRelease
	}
	if response.Error != "" {
		return reply, errors.New(response.Error)
	}
	return reply, nil
}
