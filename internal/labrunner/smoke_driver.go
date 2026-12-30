package labrunner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
)

// SmokeRequest is the versioned, bounded deployment-adapter input. The adapter
// must validate live state and run the probe inside the declared real guest.
type SmokeRequest struct {
	Protocol           string `json:"protocol"`
	PlanHash           string `json:"plan_hash"`
	Plan               Plan   `json:"plan"`
	Step               Step   `json:"step"`
	Operation          string `json:"operation"`
	Volume             string `json:"volume"`
	Checkpoint         uint64 `json:"checkpoint"`
	OracleDigest       string `json:"oracle_digest"`
	PreserveFailedData bool   `json:"preserve_failed_data"`
	// RootFileID is zero in the driver's request. The adapter reads it from the
	// daemon and sets it in the copy it hands to the guest probe, which writes
	// nothing unless the mounted root has this inode number.
	RootFileID uint64 `json:"root_file_id"`
}

// RetainedSmokeVolume records the bounded failed-data inventory after normal
// client shutdown and unpublication. Absence is explicit, never inferred from
// a missing mount; the deployment management API must establish Exists.
type RetainedSmokeVolume struct {
	ID          string    `json:"id"`
	Guest       string    `json:"guest"`
	Owner       string    `json:"owner"`
	Exists      bool      `json:"exists"`
	Published   bool      `json:"published"`
	MaxBytes    int64     `json:"max_bytes"`
	UsedBytes   int64     `json:"used_bytes"`
	RetainUntil time.Time `json:"retain_until"`
}

// ReplicaPoint proves a supported inspection at a common committed checkpoint.
// Digest has the form of docs/Live-smoke-tests.md (The digest of the replicas), as the receipt's OracleDigest does.
type ReplicaPoint struct {
	Node     string `json:"node"`
	Received uint64 `json:"received"`
	Durable  uint64 `json:"durable"`
	Applied  uint64 `json:"applied"`
	Digest   string `json:"digest"`
}

// SmokeReceipt is terminal evidence from a pinned deployment adapter. A lost
// transport or missing terminal receipt is uncertain, never a clean failure.
type SmokeReceipt struct {
	Protocol            string                     `json:"protocol"`
	PlanHash            string                     `json:"plan_hash"`
	Step                string                     `json:"step"`
	Volume              string                     `json:"volume"`
	Terminal            bool                       `json:"terminal"`
	Success             bool                       `json:"success"`
	Checks              []string                   `json:"checks"`
	Evidence            map[string]json.RawMessage `json:"evidence"`
	Guest               string                     `json:"guest"`
	Owner               string                     `json:"owner"`
	Epoch               uint64                     `json:"epoch"`
	Filesystem          string                     `json:"filesystem"`
	HostFilesystem      string                     `json:"host_filesystem"`
	Mount               string                     `json:"mount"`
	HostDir             string                     `json:"host_dir"`
	Export              string                     `json:"export"`
	NFS                 *SmokeNFSMount             `json:"nfs,omitempty"`
	IOBytes             int64                      `json:"io_bytes"`
	Operations          int                        `json:"operations"`
	Checkpoint          uint64                     `json:"checkpoint"`
	OracleDigest        string                     `json:"oracle_digest"`
	Replicas            []ReplicaPoint             `json:"replicas"`
	Message             string                     `json:"message"`
	PreservedFailedData bool                       `json:"preserved_failed_data"`
	ClientsStopped      bool                       `json:"clients_stopped"`
	VolumeDeleted       bool                       `json:"volume_deleted"`
	NoResidue           bool                       `json:"no_residue"`
	RetainedVolumes     []RetainedSmokeVolume      `json:"retained_volumes"`
	AdapterDiagnostics  string                     `json:"adapter_diagnostics,omitempty"`
}

// SmokeAdapter owns and reaps every local/remote action before returning a
// terminal receipt. Implementations cannot treat a lost SSH client as terminal.
type SmokeAdapter interface {
	Invoke(context.Context, SmokeRequest) (SmokeReceipt, error)
}

// ProcessSmokeAdapter invokes only the pinned adapter, using JSON on stdin.
type ProcessSmokeAdapter struct{}

type adapterOutput struct {
	mu        sync.Mutex
	stdout    bytes.Buffer
	stderr    bytes.Buffer
	remaining int64
	exceeded  bool
}

type adapterStream struct {
	output *adapterOutput
	stderr bool
}

var _ SmokeAdapter = ProcessSmokeAdapter{}

// RunSmokeStep enforces the supported schedule and validates adapter evidence.
// Known run failures preserve payloads while still stopping run clients and
// unpublishing normally; cleanup never repairs live storage.
func RunSmokeStep(ctx context.Context, p Plan, id string, adapter SmokeAdapter) (SmokeReceipt, error) {
	if err := p.Validate(); err != nil {
		return SmokeReceipt{}, err
	}
	if p.Stage != "stage2" || adapter == nil {
		return SmokeReceipt{}, errors.New("stage2 adapter required")
	}
	if err := verifyStage1(p); err != nil {
		return SmokeReceipt{}, err
	}
	req, err := smokeRequest(p, id)
	if err != nil {
		return SmokeReceipt{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(req.Step.TimeoutSeconds)*time.Second)
	defer cancel()
	receipt, err := adapter.Invoke(ctx, req)
	if err != nil {
		return receipt, err
	}
	if receipt.Protocol != req.Protocol || receipt.PlanHash != req.PlanHash || receipt.Step != id || receipt.Volume != req.Volume || !receipt.Terminal {
		return receipt, &Error{Category: "infrastructure", Uncertain: true, Err: errors.New("missing matching terminal deployment receipt")}
	}
	if !receipt.Success {
		return receipt, &Error{Category: "assertion", Err: fmt.Errorf("deployment smoke failed: %s", receipt.Message)}
	}
	if err := validateSmokeReceipt(req, receipt); err != nil {
		return receipt, &Error{Category: "assertion", Err: err}
	}
	if req.Operation == "L07" {
		if err := WriteJSON(SmokeOraclePath(p, req.Volume), receipt); err != nil {
			return receipt, fmt.Errorf("persist external checkpoint oracle: %w", err)
		}
	}
	return receipt, nil
}

// smokeRequest builds the request of one approved step, with the checkpoint that
// L07 persisted for L08 and the preservation mode of cleanup.
func smokeRequest(p Plan, id string) (SmokeRequest, error) {
	var step Step
	for _, s := range p.Steps {
		if s.ID == id {
			step = s
		}
	}
	if step.ID == "" {
		return SmokeRequest{}, errors.New("step is absent from approved plan")
	}
	h, err := p.Hash()
	if err != nil {
		return SmokeRequest{}, err
	}
	parts := strings.Split(step.Contract, ":")
	req := SmokeRequest{Protocol: smokeProtocol, PlanHash: h, Plan: p, Step: step, Operation: parts[1], Volume: parts[2]}
	if req.Operation == "L08" {
		var oracle SmokeReceipt
		if err := readSavedOracle(SmokeOraclePath(p, req.Volume), &oracle); err != nil {
			return SmokeRequest{}, fmt.Errorf("read external checkpoint oracle: %w", err)
		}
		if err := validateSavedOracle(req, oracle); err != nil {
			return SmokeRequest{}, fmt.Errorf("checkpoint oracle: %w", err)
		}
		req.Checkpoint = oracle.Checkpoint
		req.OracleDigest = oracle.OracleDigest
	}
	if step.Phase == "cleanup" {
		var state State
		if err := ReadJSON(filepath.Join(p.StateDir, "journal.json"), &state); err != nil {
			return SmokeRequest{}, fmt.Errorf("read preservation state: %w", err)
		}
		if state.PlanHash != h {
			return SmokeRequest{}, errors.New("preservation state hash mismatch")
		}
		req.PreserveFailedData = state.Aborted || forwardFailure(state) != nil
		for _, previous := range state.History {
			if previous.Status == "failed" {
				req.PreserveFailedData = true
			}
		}
	}
	return req, nil
}

// Invoke does no shell evaluation and caps stdout/stderr together. Unknown
// adapter exits and deadline kills are uncertain under the runner contract.
func (ProcessSmokeAdapter) Invoke(ctx context.Context, req SmokeRequest) (SmokeReceipt, error) {
	if err := req.Plan.Validate(); err != nil {
		return SmokeReceipt{}, err
	}
	if req.Plan.Stage != "stage2" {
		return SmokeReceipt{}, errors.New("deployment adapter requires stage2")
	}
	if err := req.Plan.VerifyArtifacts(); err != nil {
		return SmokeReceipt{}, err
	}
	var path string
	for _, a := range req.Plan.Artifacts {
		if a.ID == req.Plan.Live.Adapter {
			path = a.Path
		}
	}
	input, err := json.Marshal(req)
	if err != nil {
		return SmokeReceipt{}, err
	}
	cmd := exec.CommandContext(ctx, path)
	cmd.Stdin = bytes.NewReader(input)
	out := &adapterOutput{remaining: req.Plan.Budget.ArtifactBytes / int64(len(req.Plan.Steps)+2)}
	cmd.Stdout = adapterStream{output: out}
	cmd.Stderr = adapterStream{output: out, stderr: true}
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin:/usr/local/bin:/usr/local/sbin", "HOME=" + os.Getenv("HOME")}
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		cmd.Env = append(cmd.Env, "SSH_AUTH_SOCK="+sock)
	}
	err = cmd.Run()
	stdout, diagnostics, exceeded := out.snapshot()
	receipt := SmokeReceipt{AdapterDiagnostics: diagnostics}
	if exceeded {
		err = errors.Join(err, errors.New("deployment adapter output exceeds evidence budget"))
	}
	if err != nil {
		return receipt, &Error{Category: "infrastructure", Uncertain: cmd.Process != nil, Err: fmt.Errorf("deployment adapter: %w", err)}
	}
	d := json.NewDecoder(strings.NewReader(stdout))
	d.DisallowUnknownFields()
	decodeErr := d.Decode(&receipt)
	// Captured stderr is driver-owned evidence; an adapter cannot replace it
	// by supplying this optional field in its stdout JSON.
	receipt.AdapterDiagnostics = diagnostics
	if decodeErr != nil {
		return receipt, &Error{Category: "infrastructure", Uncertain: true, Err: decodeErr}
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return receipt, &Error{Category: "infrastructure", Uncertain: true, Err: errors.New("adapter must return exactly one terminal receipt")}
	}
	return receipt, nil
}

func (s adapterStream) Write(p []byte) (int, error) {
	o := s.output
	o.mu.Lock()
	defer o.mu.Unlock()
	n := len(p)
	if int64(n) > o.remaining {
		n = int(o.remaining)
		o.exceeded = true
	}
	destination := &o.stdout
	if s.stderr {
		destination = &o.stderr
	}
	written, err := destination.Write(p[:n])
	o.remaining -= int64(written)
	if err != nil {
		return written, err
	}
	if n < len(p) {
		return written, errors.New("deployment adapter output exceeds evidence budget")
	}
	return written, nil
}

func (o *adapterOutput) snapshot() (string, string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.stdout.String(), o.stderr.String(), o.exceeded
}

// SmokeChecks are the exact ordered checks of the request's operation.
func SmokeChecks(req SmokeRequest) []string {
	checks := map[string][]string{
		"preflight": {"stage1-candidate-pass", "deployment-authorized", "versions", "pinned-ssh", "headroom", "health-before"},
		"create":    {"dedicated-volume", "quota", "local-primary", "run-ownership"},
		"L01":       {"live-mount-chain", "nfs-mount-options", "owner-ready", "replicas-ready", "versions"},
		"L02":       {"write-fsync-reopen-checksum", "numeric-identities"}, "L03": {"mkdir-rmdir", "rename-replace", "truncate", "hardlink", "unlink-open"},
		"L04": {"uid-gid-mode", "allowed-access", "denied-access"}, "L05": {"flock-contention", "fcntl-contention", "mmap-flush-sync"},
		"L06": {"sqlite-delete-full", "sqlite-wal-full", "sqlite-reopen-integrity"},
		"L07": {"sync-contract", "async-catchup"}, "L08": {"checkpoint-inspection", "content-metadata-match"},
		"L09":     {"bounded-mix", "health-after", "bounded-lag", "bounded-resources"},
		"collect": {"versions", "checksums", "operation-history", "replication-positions", "health"},
		"L10":     {"clients-stopped", "normal-unpublish", "volume-deleted", "no-residue", "health-unchanged"},
	}
	if req.Operation == "L10" && req.PreserveFailedData {
		checks["L10"] = []string{"clients-stopped", "normal-unpublish", "failed-data-preserved", "retained-inventory", "health-unchanged"}
	}
	return checks[req.Operation]
}

// Only WriteJSON creates these receipts. Require its encoding of the typed
// fields so that duplicate keys, missing counters and nulls cannot turn into
// apparently valid evidence through the JSON decoder's last value or zero.
func readSavedOracle(path string, r *SmokeReceipt) error {
	var raw json.RawMessage
	if err := ReadJSON(path, &raw); err != nil {
		return err
	}
	if err := decodeJSON(path, raw, r); err != nil {
		return err
	}
	want, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, want) {
		return errors.New("saved checkpoint receipt differs from the controller encoding")
	}
	return nil
}

// Rebuild the required L07 request from the approved schedule. L08
// must not inherit a checkpoint from another step, or a receipt whose
// mount or replica evidence no longer meets the original checks.
func validateSavedOracle(req SmokeRequest, r SmokeReceipt) error {
	if !r.Terminal || !r.Success || r.Protocol != req.Protocol || r.PlanHash != req.PlanHash || r.Volume != req.Volume {
		return errors.New("missing successful terminal L07 receipt for this run and volume")
	}
	for _, step := range req.Plan.Steps {
		if step.ID == r.Step && step.Test == "L07" && step.Contract == "live-smoke-v1:L07:"+req.Volume {
			req.Step, req.Operation = step, "L07"
			return validateSmokeReceipt(req, r)
		}
	}
	return errors.New("receipt does not name the planned L07 step for this volume")
}

func validateSmokeReceipt(req SmokeRequest, r SmokeReceipt) error {
	if !reflect.DeepEqual(r.Checks, SmokeChecks(req)) {
		return fmt.Errorf("%s lacks exact required evidence checks", req.Operation)
	}
	for _, check := range r.Checks {
		raw := bytes.TrimSpace(r.Evidence[check])
		if len(raw) < 3 || raw[0] != '{' && raw[0] != '[' || !json.Valid(raw) || len(bytes.TrimSpace(raw[1:len(raw)-1])) == 0 {
			return fmt.Errorf("%s requires structured supporting evidence", check)
		}
	}
	if r.IOBytes < 0 || r.IOBytes > req.Plan.Budget.IOBytes/int64(len(req.Plan.Live.Volumes)*7) || r.Operations < 0 || r.Operations > req.Plan.Live.MaxOperations/(len(req.Plan.Live.Volumes)*7) {
		return errors.New("smoke receipt exceeds per-operation I/O budget")
	}
	mutating := contains([]string{"L02", "L03", "L04", "L05", "L06", "L09"}, req.Operation)
	if mutating && (r.IOBytes == 0 || r.Operations == 0) || !mutating && (r.IOBytes != 0 || r.Operations != 0) {
		return errors.New("workload counters must be positive only for workload operations")
	}
	if req.Operation == "preflight" || req.Operation == "collect" {
		return nil
	}
	var v SmokeVolume
	for _, volume := range req.Plan.Live.Volumes {
		if volume.ID == req.Volume {
			v = volume
		}
	}
	if err := validateSmokeIdentity(req, r, v); err != nil {
		return err
	}
	if req.Operation == "L10" {
		if err := validateSmokeCleanup(req, r, v); err != nil {
			return err
		}
	}
	if req.Operation == "L07" || req.Operation == "L08" {
		return validateSmokeReplicas(req, r, v)
	}
	return nil
}

// validateSmokeIdentity checks which volume the receipt speaks of and how the
// guest reached it. After a failed run an existing volume's receipt must still say
// which mount was removed, but the mount is not judged: a wrong one may be what
// failed, and the adapter must be able to unpublish the one that it made.
func validateSmokeIdentity(req SmokeRequest, r SmokeReceipt, v SmokeVolume) error {
	preserving := req.Operation == "L10" && req.PreserveFailedData
	if r.Guest != v.Guest || r.Owner != v.Owner || r.Mount != v.GuestMount || r.HostDir != v.HostDir || r.Export != v.Export {
		return errors.New("live evidence does not match approved guest → NFS → HomelabFS daemon → volume identity")
	}
	if preserving && len(r.RetainedVolumes) == 1 && !r.RetainedVolumes[0].Exists {
		if r.Epoch != 0 || r.Filesystem != "" || r.HostFilesystem != "" || r.NFS != nil {
			return errors.New("absent-volume cleanup cannot claim an active epoch or mounted filesystem")
		}
		return nil
	}
	if r.Epoch != v.Epoch || r.HostFilesystem != SmokeHostFilesystem {
		return errors.New("live evidence lacks the approved owner epoch and NFS/HomelabFS daemon chain")
	}
	if r.NFS == nil || r.NFS.Type == "" || r.Filesystem != r.NFS.Type {
		return errors.New("receipt has no observed mount, or its filesystem is not the mount's type")
	}
	if preserving {
		return nil
	}
	return CheckSmokeMount(v, r.NFS)
}

// validateSmokeReplicas requires every configured replica at the run's
// checkpoint and, for L08, with the digest of the external oracle.
func validateSmokeReplicas(req SmokeRequest, r SmokeReceipt, v SmokeVolume) error {
	if len(r.OracleDigest) != 64 || strings.Trim(r.OracleDigest, "0123456789abcdef") != "" {
		return errors.New("checkpoint requires an external expected content/metadata digest")
	}
	if req.Operation == "L08" && (r.Checkpoint != req.Checkpoint || r.OracleDigest != req.OracleDigest) {
		return errors.New("replica inspection changed the external run checkpoint/oracle")
	}
	if r.Checkpoint == 0 || len(r.Replicas) != len(v.Replicas) {
		return errors.New("replica evidence requires a nonzero common checkpoint and all configured replicas")
	}
	seen := map[string]bool{}
	digest := ""
	for _, point := range r.Replicas {
		if !contains(v.Replicas, point.Node) || seen[point.Node] || point.Received < r.Checkpoint || point.Durable < r.Checkpoint || point.Applied < r.Checkpoint {
			return errors.New("replica has not reached common received/durable/applied checkpoint")
		}
		seen[point.Node] = true
		if req.Operation == "L08" {
			if len(point.Digest) != 64 || strings.Trim(point.Digest, "0123456789abcdef") != "" || digest != "" && digest != point.Digest || point.Digest != r.OracleDigest {
				return errors.New("replica content/metadata checkpoint digests differ or are missing")
			}
			digest = point.Digest
		}
	}
	return nil
}

func validateSmokeCleanup(req SmokeRequest, r SmokeReceipt, v SmokeVolume) error {
	if !r.ClientsStopped || r.PreservedFailedData != req.PreserveFailedData {
		return errors.New("cleanup must stop run clients and match the requested data-preservation mode")
	}
	if !req.PreserveFailedData {
		if !r.VolumeDeleted || !r.NoResidue || len(r.RetainedVolumes) != 0 {
			return errors.New("successful-run cleanup requires volume deletion and no residue")
		}
		return nil
	}
	if r.VolumeDeleted || r.NoResidue || len(r.RetainedVolumes) != 1 {
		return errors.New("failed-run cleanup must preserve data and report the exact retained-volume inventory")
	}
	retained := r.RetainedVolumes[0]
	deadline := req.Plan.Created.Add(time.Duration(req.Plan.Budget.RetentionHours) * time.Hour)
	if retained.ID != v.ID || retained.Guest != v.Guest || retained.Owner != v.Owner || retained.Published || retained.MaxBytes != v.MaxBytes || retained.UsedBytes < 0 || retained.UsedBytes > v.MaxBytes || !retained.Exists && retained.UsedBytes != 0 || !retained.RetainUntil.Equal(deadline) {
		return errors.New("retained-volume manifest is foreign, published, unbounded or outside the approved retention policy")
	}
	return nil
}

// SmokeOraclePath is where the controller keeps the receipt of L07 of a volume.
func SmokeOraclePath(p Plan, volume string) string {
	return filepath.Join(p.StateDir, "smoke-oracle-"+volume+".json")
}

// verifyStage1 judges the bytes that it hashes: the files can have changed since the
// artifacts were checked.
func verifyStage1(p Plan) error {
	var earlier Plan
	if err := p.readPinned(p.Live.Stage1Plan, &earlier); err != nil {
		return fmt.Errorf("read Stage 1 plan: %w", err)
	}
	if earlier.Stage != "stage1" {
		return errors.New("stage 2 requires a separate Stage 1 candidate plan")
	}
	h, err := earlier.Hash()
	if err != nil {
		return err
	}
	var report Report
	if err := p.readPinned(p.Live.Stage1Evidence, &report); err != nil {
		return err
	}
	if !report.Success || !report.Complete || report.PlanHash != h || report.RunID != earlier.RunID || len(report.Results) != len(earlier.Steps) {
		return errors.New("stage 1 candidate evidence is unsuccessful or does not match its plan")
	}
	for i, s := range earlier.Steps {
		r := report.Results[i]
		if r.ID != s.ID || r.Phase != s.Phase || r.Status != "passed" && r.Status != "skipped" || s.Phase == "test" && r.Status != "passed" {
			return errors.New("stage 1 report does not demonstrate all selected candidate steps")
		}
	}
	for _, r := range append(append([]Result(nil), report.Results...), report.History...) {
		if r.Status == "failed" || r.Status == "ambiguous" {
			return errors.New("stage 1 candidate evidence retains a failed or uncertain outcome")
		}
	}
	var candidate Artifact
	for _, a := range p.Artifacts {
		if a.ID == p.Live.Candidate {
			candidate = a
		}
	}
	for _, a := range earlier.Artifacts {
		if a.SHA256 == candidate.SHA256 && a.Version == candidate.Version {
			return nil
		}
	}
	return errors.New("candidate bytes/version were not included in the passed Stage 1 plan")
}
