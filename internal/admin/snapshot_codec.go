package admin

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Snapshot barrier command surface (SN08 reserved names, SN09 codecs;
// docs/spec/Backup-policy.md "Admin barrier operations"): operation names
// and levels, the barrier request, the dataset allowlist, the external
// hold-ack and the status documents. Representation only: snapshot_serve.go
// serves the four barrier operations when Config.Snapshot is set (W10);
// otherwise, and for the other two always, the server denies them
// (Administration.md, "Snapshot barrier operations (SN08, reserved)").

// Reserved snapshot operations.
const (
	OpSnapshotBarrierStatus  = "snapshot-barrier-status"
	OpSnapshotBarrierRequest = "snapshot-barrier-request"
	OpSnapshotHoldAck        = "snapshot-hold-ack"
	OpSnapshotBarrierRelease = "snapshot-barrier-release"
	OpRollbackPreview        = "rollback-preview"
	OpBackupRelease          = "backup-release"
)

// Schemas and bounds of the snapshot documents.
const (
	SnapshotBarrierRequestSchema = "homelabfs.snapshot-barrier-request/1"
	SnapshotAllowlistSchema      = "homelabfs.snapshot-allowlist/1"
	SnapshotHoldAckSchema        = "homelabfs.snapshot-hold-ack/1"
	MaxSnapshotAllowlist         = 256 << 10
	MaxSnapshotAllowlistEntries  = 256
	maxSnapshotDocument          = 64 << 10
)

// SnapshotSteps are the step names a barrier status may carry.
var SnapshotSteps = []string{"B0", "B1", "B2", "B3", "B4", "B5"}

var snapshotLevels = map[string]Level{OpSnapshotBarrierStatus: Read, OpSnapshotBarrierRequest: Control,
	OpSnapshotHoldAck: Control, OpSnapshotBarrierRelease: Control, OpRollbackPreview: Read, OpBackupRelease: Recovery}

// SnapshotOperationLevel returns the level of a reserved snapshot operation.
func SnapshotOperationLevel(op string) (Level, bool) {
	l, ok := snapshotLevels[op]
	return l, ok
}

// SnapshotDeadlines are the per-phase bounds in milliseconds (JSON numbers).
// The codec checks only that each is positive; caps are the machine's
// deadline-cap refusal.
type SnapshotDeadlines struct {
	GateMS uint32 `json:"gate_ms"`
	CutMS  uint32 `json:"cut_ms"`
	HoldMS uint32 `json:"hold_ms"`
}

// SnapshotBarrierRequest is homelabfs.snapshot-barrier-request/1. Its
// digest is the SHA-256 of its canonical bytes.
type SnapshotBarrierRequest struct {
	Schema                  string            `json:"schema"`
	Closure                 string            `json:"closure"`
	Set                     string            `json:"set"`
	AllowlistSHA256         string            `json:"allowlist_sha256"`
	PlanSHA256              string            `json:"plan_sha256"`
	ExpectedAuthoritySHA256 string            `json:"expected_authority_sha256"`
	Kind                    string            `json:"kind"`
	Deadlines               SnapshotDeadlines `json:"deadlines"`
}

// SnapshotAllowlist is homelabfs.snapshot-allowlist/1.
type SnapshotAllowlist struct {
	Schema     string                   `json:"schema"`
	Run        string                   `json:"run"`
	RunK       string                   `json:"run_k"`
	PlanSHA256 string                   `json:"plan_sha256"`
	Cluster    string                   `json:"cluster"`
	Closure    string                   `json:"closure"`
	HoldPrefix string                   `json:"hold_prefix"`
	Entries    []SnapshotAllowlistEntry `json:"entries"`
}

// SnapshotAllowlistEntry is one allowlisted dataset.
type SnapshotAllowlistEntry struct {
	Node           string   `json:"node"`
	Host           string   `json:"host"`
	Dataset        string   `json:"dataset"`
	DatasetGUID    string   `json:"dataset_guid"`
	Role           string   `json:"role"`
	Volume         *string  `json:"volume"`
	Recursive      bool     `json:"recursive"`
	Children       []string `json:"children"`
	EncryptionRoot string   `json:"encryption_root"`
	KeyID          string   `json:"key_id"`
}

// SnapshotHoldAckDoc is homelabfs.snapshot-hold-ack/1, the external tool's
// attestation for one allowlist entry.
type SnapshotHoldAckDoc struct {
	Schema       string             `json:"schema"`
	Set          string             `json:"set"`
	Node         string             `json:"node"`
	Dataset      string             `json:"dataset"`
	DatasetGUID  string             `json:"dataset_guid"`
	Snapshot     string             `json:"snapshot"`
	SnapshotGUID string             `json:"snapshot_guid"`
	CreateTXG    string             `json:"createtxg"`
	HoldTag      string             `json:"hold_tag"`
	Holder       string             `json:"holder"`
	Children     []SnapshotAckChild `json:"children"`
	EntrySHA256  string             `json:"entry_sha256"`
}

// SnapshotAckChild is one volume-parent descendant in a hold-ack.
type SnapshotAckChild struct {
	Dataset      string `json:"dataset"`
	DatasetGUID  string `json:"dataset_guid"`
	SnapshotGUID string `json:"snapshot_guid"`
}

// SnapshotWaiting names one allowlist entry without a hold-ack.
type SnapshotWaiting struct {
	Node    string `json:"node"`
	Dataset string `json:"dataset"`
}

// SnapshotBarrierStatus is the snapshot-barrier-status reply.
type SnapshotBarrierStatus struct {
	Set string `json:"set"`
	// AllowlistSHA256 is the digest of the allowlist that the barrier was
	// requested with: the hold tool of another host compares its copy.
	AllowlistSHA256     string            `json:"allowlist_sha256"`
	Phase               string            `json:"phase"`
	Step                string            `json:"step"`
	Outcome             *string           `json:"outcome"`
	AbortReason         *string           `json:"abort_reason"`
	CheckpointSHA256    *string           `json:"checkpoint_sha256"`
	Waiting             []SnapshotWaiting `json:"waiting"`
	DeadlineRemainingMS *uint64           `json:"deadline_remaining_ms"`
	Pinned              bool              `json:"pinned"`
	// ReleasePending: a release of the set was asked for and may still take
	// effect. Without it one may be known to an absent node only.
	ReleasePending bool `json:"release_pending"`
}

// EncodeSnapshotBarrierRequest validates and returns canonical bytes.
func EncodeSnapshotBarrierRequest(r SnapshotBarrierRequest) ([]byte, error) {
	err := errors.Join(checkEnum("snapshot request schema", r.Schema, []string{SnapshotBarrierRequestSchema}),
		checkUUID(r.Closure), checkUUID(r.Set), checkHash(r.AllowlistSHA256), checkHash(r.PlanSHA256),
		checkHash(r.ExpectedAuthoritySHA256), checkEnum("snapshot kind", r.Kind, []string{"clean"}))
	if r.Deadlines.GateMS == 0 || r.Deadlines.CutMS == 0 || r.Deadlines.HoldMS == 0 {
		err = errors.Join(err, errors.New("admin: snapshot deadline 0"))
	}
	if err != nil {
		return nil, err
	}
	return canonicalDocument(r)
}

// DecodeSnapshotBarrierRequest accepts only exact canonical request bytes.
func DecodeSnapshotBarrierRequest(data []byte) (SnapshotBarrierRequest, error) {
	var r SnapshotBarrierRequest
	err := decodeCanonical(data, maxSnapshotDocument, &r, func() ([]byte, error) { return EncodeSnapshotBarrierRequest(r) })
	return r, err
}

// EncodeSnapshotAllowlist normalizes nothing: entries must already be sorted
// by (node, dataset). It validates and returns canonical bytes.
func EncodeSnapshotAllowlist(a SnapshotAllowlist) ([]byte, error) {
	if err := validateAllowlist(a); err != nil {
		return nil, err
	}
	b, err := canonicalDocument(a)
	if err == nil && len(b) > MaxSnapshotAllowlist {
		err = errors.New("admin: snapshot allowlist exceeds 256 KiB")
	}
	return b, err
}

// DecodeSnapshotAllowlist accepts only exact canonical allowlist bytes.
func DecodeSnapshotAllowlist(data []byte) (SnapshotAllowlist, error) {
	var a SnapshotAllowlist
	err := decodeCanonical(data, MaxSnapshotAllowlist, &a, func() ([]byte, error) { return EncodeSnapshotAllowlist(a) })
	return a, err
}

func validateAllowlist(a SnapshotAllowlist) error {
	err := errors.Join(checkEnum("allowlist schema", a.Schema, []string{SnapshotAllowlistSchema}), checkUUID(a.Run),
		checkU64(a.RunK), checkHash(a.PlanSHA256), checkUUID(a.Cluster), checkUUID(a.Closure))
	if err != nil {
		return err
	}
	if a.HoldPrefix != "hfs_canary_"+a.RunK+"_" {
		return errors.New("admin: allowlist hold_prefix is not hfs_canary_<K>_")
	}
	if len(a.Entries) == 0 || len(a.Entries) > MaxSnapshotAllowlistEntries {
		return errors.New("admin: allowlist entry count")
	}
	guids := map[string]bool{}
	for i, e := range a.Entries {
		if err := validateAllowlistEntry(e, a.RunK); err != nil {
			return fmt.Errorf("admin: allowlist entry %d: %w", i, err)
		}
		if guids[e.DatasetGUID] {
			return errors.New("admin: allowlist dataset_guid repeats")
		}
		guids[e.DatasetGUID] = true
		if i > 0 && allowlistKey(a.Entries[i-1]) >= allowlistKey(e) {
			return errors.New("admin: allowlist entries unsorted or (node, dataset) repeats")
		}
	}
	return nil
}

func allowlistKey(e SnapshotAllowlistEntry) string { return e.Node + "\x00" + e.Dataset }

func validateAllowlistEntry(e SnapshotAllowlistEntry, k string) error {
	err := errors.Join(checkUUID(e.Node), checkU64(e.DatasetGUID), checkSnapshotText(e.Host), checkSnapshotText(e.EncryptionRoot),
		checkSnapshotText(e.KeyID), checkEnum("allowlist role", e.Role, []string{"data", "journal", "control", "volume-parent"}))
	if err != nil {
		return err
	}
	if (e.Volume == nil) != (e.Role == "control") {
		return errors.New("volume is null exactly for control")
	}
	if e.Volume != nil {
		if err := checkUUID(*e.Volume); err != nil {
			return err
		}
	}
	parent := e.Role == "volume-parent"
	if e.Recursive != parent || (len(e.Children) > 0) != parent || e.Children == nil {
		return errors.New("recursive and children disagree with role")
	}
	tree := e.Role
	if parent {
		tree = "data"
	}
	if err := checkTypedTree(e.Dataset, tree, k); err != nil {
		return err
	}
	for i, c := range e.Children {
		if err := checkTypedTree(c, tree, k); err != nil || !strings.HasPrefix(c, e.Dataset+"/") {
			return errors.New("child outside its volume-parent")
		}
		if i > 0 && e.Children[i-1] >= c {
			return errors.New("children unsorted or repeated")
		}
	}
	return nil
}

// checkTypedTree enforces POOL/ROLE/hfs-run-K/<rest>: at most 255 bytes, no
// '@' or '#', no pool root or run root, no zrepl_ name, and never the f2
// received sink.
func checkTypedTree(name, role, k string) error {
	if len(name) == 0 || len(name) > 255 || strings.ContainsAny(name, "@#\x00") || strings.Contains(name, "zrepl_") {
		return fmt.Errorf("dataset name %q", name)
	}
	parts := strings.Split(name, "/")
	if len(parts) < 4 || parts[1] != role || parts[2] != "hfs-run-"+k || slices.Contains(parts, "") || slices.Contains(parts, "sink") {
		return fmt.Errorf("dataset %q is outside %s/hfs-run-%s", name, role, k)
	}
	return nil
}

func checkSnapshotText(s string) error {
	if len(s) == 0 || len(s) > 255 || strings.ContainsRune(s, 0) {
		return errors.New("admin: snapshot text field length/NUL")
	}
	return nil
}

// EncodeSnapshotHoldAck validates the hold-ack's shape and returns canonical
// bytes. Matching it against the allowlist and the barrier is the machine's.
func EncodeSnapshotHoldAck(a SnapshotHoldAckDoc) ([]byte, error) {
	err := errors.Join(checkEnum("hold-ack schema", a.Schema, []string{SnapshotHoldAckSchema}), checkUUID(a.Set), checkUUID(a.Node),
		checkU64(a.DatasetGUID), checkU64(a.SnapshotGUID), checkU64(a.CreateTXG), checkSnapshotText(a.HoldTag),
		checkSnapshotText(a.Holder), checkHash(a.EntrySHA256), checkSnapshotText(a.Dataset))
	if err != nil {
		return nil, err
	}
	if a.Snapshot != a.Dataset+"@"+a.HoldTag || a.Children == nil {
		return nil, errors.New("admin: hold-ack snapshot is not dataset@hold_tag, or children is null")
	}
	for i, c := range a.Children {
		if err := errors.Join(checkSnapshotText(c.Dataset), checkU64(c.DatasetGUID), checkU64(c.SnapshotGUID)); err != nil {
			return nil, err
		}
		if i > 0 && a.Children[i-1].Dataset >= c.Dataset {
			return nil, errors.New("admin: hold-ack children unsorted")
		}
	}
	return canonicalDocument(a)
}

// DecodeSnapshotHoldAck accepts only exact canonical hold-ack bytes.
func DecodeSnapshotHoldAck(data []byte) (SnapshotHoldAckDoc, error) {
	var a SnapshotHoldAckDoc
	err := decodeCanonical(data, maxSnapshotDocument, &a, func() ([]byte, error) { return EncodeSnapshotHoldAck(a) })
	return a, err
}

// EncodeSnapshotBarrierStatus validates and returns canonical status bytes.
// A nil Waiting list encodes as [].
func EncodeSnapshotBarrierStatus(s SnapshotBarrierStatus) ([]byte, error) {
	if s.Waiting == nil {
		s.Waiting = []SnapshotWaiting{}
	}
	err := errors.Join(checkUUID(s.Set), checkHash(s.AllowlistSHA256), checkEnum("snapshot phase", s.Phase, []string{"REQUESTED", "GATED", "CUT", "PINNED", "HELD", "RELEASED", "ABORTED"}),
		checkEnum("snapshot step", s.Step, SnapshotSteps))
	if s.Outcome != nil {
		err = errors.Join(err, checkEnum("snapshot outcome", *s.Outcome, []string{"CAPTURED", "INCOMPLETE"}))
	}
	if s.CheckpointSHA256 != nil {
		err = errors.Join(err, checkHash(*s.CheckpointSHA256))
	}
	if err != nil {
		return nil, err
	}
	return canonicalDocument(s)
}

// DecodeSnapshotBarrierStatus reads what "homelabfs snapshot status" printed.
// Those bytes are not canonical, but every field is checked as there.
func DecodeSnapshotBarrierStatus(data []byte) (SnapshotBarrierStatus, error) {
	var s SnapshotBarrierStatus
	if len(data) > maxSnapshotDocument {
		return s, errors.New("admin: snapshot status too large")
	}
	if err := strictDecode(data, &s); err != nil {
		return s, err
	}
	_, err := EncodeSnapshotBarrierStatus(s)
	return s, err
}

func decodeCanonical(data []byte, limit int, v any, encode func() ([]byte, error)) error {
	if len(data) > limit {
		return errors.New("admin: snapshot document too large")
	}
	if err := strictDecode(data, v); err != nil {
		return err
	}
	b, err := encode()
	if err != nil {
		return err
	}
	if !bytes.Equal(b, data) {
		return errors.New("admin: noncanonical snapshot document")
	}
	return nil
}
