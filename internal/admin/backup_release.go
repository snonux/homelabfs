package admin

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// Documents of the backup-release operation (task ab5;
// docs/spec/Backup-policy/02-restore-plan-and-barrier.md, "Backup-ownership
// and release record (kind 26)"): the request, whose SHA-256 the confirmation
// and the approval name, the approval token and the result.

// Schemas of the backup-release documents.
const (
	BackupReleaseRequestSchema  = "homelabfs.backup-release-request/1"
	BackupReleaseApprovalSchema = "homelabfs.backup-release-approval/1"
)

// Release modes as the documents spell them.
const (
	BackupReplace = "REPLACE"
	BackupDiscard = "DISCARD"
	BackupRetire  = "RETIRE"
)

var backupModes = []string{BackupReplace, BackupDiscard, BackupRetire}

// BackupReleaseRequest is homelabfs.backup-release-request/1. SetSHA256, the
// set digest (the SHA-256 of the manifest), is present for REPLACE and RETIRE;
// Inventory names the last record of the inventory chain and is present for
// REPLACE; Outcome is present for DISCARD: what the requester believes to
// discard, CAPTURED or INCOMPLETE. Absent fields are null.
type BackupReleaseRequest struct {
	Schema                  string           `json:"schema"`
	Closure                 string           `json:"closure"`
	Set                     string           `json:"set"`
	Mode                    string           `json:"mode"`
	ExpectedAuthoritySHA256 string           `json:"expected_authority_sha256"`
	SetSHA256               *string          `json:"set_sha256"`
	Inventory               *BackupInventory `json:"inventory"`
	Outcome                 *string          `json:"outcome"`
}

// BackupInventory names one record of the transfer inventory.
type BackupInventory struct {
	Sequence string `json:"sequence"`
	SHA256   string `json:"sha256"`
}

// BackupReleaseApproval is homelabfs.backup-release-approval/1. The server
// writes it from the kernel-observed peer; it grants nothing alone.
type BackupReleaseApproval struct {
	Schema        string       `json:"schema"`
	Action        string       `json:"action"`
	Mode          string       `json:"mode"`
	Closure       string       `json:"closure"`
	Set           string       `json:"set"`
	RequestSHA256 string       `json:"request_sha256"`
	Approver      LossApprover `json:"approver"`
	Nonce         string       `json:"nonce"`
}

// BackupReleaseInput is one admitted backup-release. Request is the exact
// canonical request. Manifest, Seal and Inventory (the whole chain from its
// first record) come with REPLACE, Approval with DISCARD and RETIRE.
type BackupReleaseInput struct {
	Request   []byte
	Manifest  []byte
	Seal      []byte
	Inventory [][]byte
	Approval  []byte
}

// BackupReleaseResult is the outcome of a release, read from its record: a
// repeated request gets the same Mode, RecordSHA256 and ApprovalSHA256.
// RecordSHA256 is the SHA-256 of the kind 26 payload. Status is the set's
// state now.
type BackupReleaseResult struct {
	Set            string                `json:"set"`
	Mode           string                `json:"mode"`
	RecordSHA256   string                `json:"record_sha256"`
	ApprovalSHA256 *string               `json:"approval_sha256"`
	Status         SnapshotBarrierStatus `json:"status"`
}

// BackupReleaseNeedsApproval reports whether mode needs a confirmation and an
// approval token.
func BackupReleaseNeedsApproval(mode string) bool {
	return mode == BackupDiscard || mode == BackupRetire
}

// EncodeBackupReleaseRequest validates and returns canonical bytes.
func EncodeBackupReleaseRequest(r BackupReleaseRequest) ([]byte, error) {
	err := errors.Join(checkEnum("backup-release schema", r.Schema, []string{BackupReleaseRequestSchema}), checkUUID(r.Closure), checkUUID(r.Set),
		checkEnum("backup-release mode", r.Mode, backupModes), checkHash(r.ExpectedAuthoritySHA256))
	if (r.SetSHA256 != nil) != (r.Mode != BackupDiscard) || (r.Inventory != nil) != (r.Mode == BackupReplace) || (r.Outcome != nil) != (r.Mode == BackupDiscard) {
		err = errors.Join(err, errors.New("admin: backup-release fields of another mode, or missing ones"))
	}
	if r.SetSHA256 != nil {
		err = errors.Join(err, checkHash(*r.SetSHA256))
	}
	if r.Inventory != nil {
		err = errors.Join(err, checkPositive(r.Inventory.Sequence), checkHash(r.Inventory.SHA256))
	}
	if r.Outcome != nil {
		err = errors.Join(err, checkEnum("snapshot outcome", *r.Outcome, []string{"CAPTURED", "INCOMPLETE"}))
	}
	if err != nil {
		return nil, err
	}
	return canonicalDocument(r)
}

// DecodeBackupReleaseRequest accepts only exact canonical request bytes.
func DecodeBackupReleaseRequest(data []byte) (BackupReleaseRequest, error) {
	var r BackupReleaseRequest
	err := decodeCanonical(data, maxSnapshotDocument, &r, func() ([]byte, error) { return EncodeBackupReleaseRequest(r) })
	return r, err
}

// EncodeBackupReleaseApproval validates and returns canonical bytes.
func EncodeBackupReleaseApproval(a BackupReleaseApproval) ([]byte, error) {
	err := errors.Join(checkEnum("backup-release approval schema", a.Schema, []string{BackupReleaseApprovalSchema}),
		checkEnum("approval action", a.Action, []string{OpBackupRelease}), checkEnum("approval mode", a.Mode, []string{BackupDiscard, BackupRetire}),
		checkUUID(a.Closure), checkUUID(a.Set), checkHash(a.RequestSHA256), checkHash(a.Nonce))
	if a.Nonce == strings.Repeat("0", 64) {
		err = errors.Join(err, errors.New("admin: backup-release approval zero nonce"))
	}
	if err != nil {
		return nil, err
	}
	return canonicalDocument(a)
}

// DecodeBackupReleaseApproval accepts only exact canonical approval bytes.
func DecodeBackupReleaseApproval(data []byte) (BackupReleaseApproval, error) {
	var a BackupReleaseApproval
	err := decodeCanonical(data, maxSnapshotDocument, &a, func() ([]byte, error) { return EncodeBackupReleaseApproval(a) })
	return a, err
}

// BackupReleaseConfirmText is the exact confirmation of a DISCARD or RETIRE
// request: "backup-release <mode> <set> <first 16 hex of request_sha256>".
func BackupReleaseConfirmText(mode, set string, request []byte) string {
	d := sha256.Sum256(request)
	return OpBackupRelease + " " + mode + " " + set + " " + hex.EncodeToString(d[:8])
}

// approveBackupRelease writes the token for the exact request bytes once
// confirm is their confirmation text. REPLACE takes neither.
func approveBackupRelease(request []byte, confirm string, approver Peer, nonce [32]byte) ([]byte, error) {
	r, err := DecodeBackupReleaseRequest(request)
	if err != nil {
		return nil, backupRefusal{"malformed-document", err}
	}
	if !BackupReleaseNeedsApproval(r.Mode) {
		if confirm != "" {
			return nil, backupRefusal{"approval-refused", errors.New("REPLACE takes no confirmation")}
		}
		return nil, nil
	}
	if confirm != BackupReleaseConfirmText(r.Mode, r.Set, request) {
		return nil, backupRefusal{"approval-refused", errors.New("the confirmation text does not match the request")}
	}
	d := sha256.Sum256(request)
	return EncodeBackupReleaseApproval(BackupReleaseApproval{Schema: BackupReleaseApprovalSchema, Action: OpBackupRelease, Mode: r.Mode, Closure: r.Closure,
		Set: r.Set, RequestSHA256: hex.EncodeToString(d[:]), Approver: LossApprover(approver), Nonce: hex.EncodeToString(nonce[:])})
}
