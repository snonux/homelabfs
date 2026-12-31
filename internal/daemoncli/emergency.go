package daemoncli

// EW1 on the replication-serve admin socket (docs/spec/Administration.md,
// "EW1 daemon dispatch"; Replication-protocol-W1-config.md, "EW1 keys").
// Two keys, both off by default and both needing all_origin_admin:
//
//   - all_origin_admin_policy names an EM24 policy file. The daemon loads it
//     at startup and refuses to start unless it is a regular file owned by
//     the daemon's effective UID, not writable by group or others, exact
//     canonical policy bytes, valid (recovery never lists the daemon UID),
//     and its daemon_uid is this process's effective UID. It then narrows
//     admin1.0 (Config.Authorize) and replaces the accept-loss command's
//     daemon-UID rule (loss.Command.Policy). Without the key the Recovery
//     level stays denied to every peer (fail closed, as W2 left it).
//   - all_origin_emergency (needs the policy) serves the hfsctl emergency
//     operations. Defaults recorded under Paul's standing rule (fail
//     closed, smallest scope, feature deferred): the daemon installs no
//     host emergency registry and has no LaunchEvidence verifier, so
//     emergency-status answers registry_installed false, the previews are
//     refused, and approve, apply and resume are denied and audited once,
//     for a policy-listed recovery principal too, with no effect.
//
// This is EW1a (l15). The rest of EW1 (registry, boot gate, local-only
// path, LaunchEvidence verifier, controllers, approval replay, audit
// lines) is task e65 (EW1b). Only the daemon UID can use the clients that
// read the configuration. A recovery principal comes through the entrance
// (o15, recoveryentrance.go).
//
// Nothing calls either but a peer's request on the socket.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/admin/emergencyadmin"
	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/recovery/loss"
	"golang.org/x/sys/unix"
)

// maxPolicyFile bounds the policy file (admin's own document bound).
const maxPolicyFile = 16 << 10

// errNoEmergencyRegistry refuses every emergency effect in this process.
var errNoEmergencyRegistry = errors.New("emergency: no registry installed in this process")

// loadAdminPolicy reads and checks the policy file. Every refusal stops
// startup.
func loadAdminPolicy(name string) (admin.Policy, error) {
	f, err := os.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return admin.Policy{}, fmt.Errorf("all_origin_admin_policy: %w", err)
	}
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return admin.Policy{}, fmt.Errorf("all_origin_admin_policy: %w", err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uint32(os.Geteuid()) || st.Mode&0o022 != 0 {
		return admin.Policy{}, fmt.Errorf("all_origin_admin_policy must be a regular file owned by the daemon uid with no group or other write: %s", name)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxPolicyFile+1))
	if err != nil {
		return admin.Policy{}, fmt.Errorf("all_origin_admin_policy: %w", err)
	}
	if len(raw) > maxPolicyFile {
		return admin.Policy{}, fmt.Errorf("all_origin_admin_policy exceeds %d bytes", maxPolicyFile)
	}
	p, err := admin.DecodePolicy(raw)
	if err != nil {
		return admin.Policy{}, fmt.Errorf("all_origin_admin_policy: %w", err)
	}
	if p.DaemonUID != uint32(os.Geteuid()) {
		return admin.Policy{}, fmt.Errorf("all_origin_admin_policy: daemon_uid %d is not this daemon's uid %d", p.DaemonUID, os.Geteuid())
	}
	return p, nil
}

// applyAdminPolicy wires the policy, the accept-loss command and the
// emergency command into config. With neither EW1 key it sets exactly
// what W2 set. installed is the registry of all_origin_emergency_control
// (nil without the key).
func applyAdminPolicy(c Config, config *admin.Config, audit *admin.AuditLog, installed *hostreg.Installed) error {
	var policy *admin.Policy
	if c.AllOriginAdminPolicy != "" {
		p, err := loadAdminPolicy(c.AllOriginAdminPolicy)
		if err != nil {
			return err
		}
		policy = &p
		config.Authorize = p.Authorize()
		config.Recovery = openRecovery(c, p)
		if config.BackupRelease != nil {
			config.BackupRelease.Policy = p
		}
	}
	if c.AllOriginAcceptLoss {
		config.Loss = lossCommand(c, audit, policy, installed).Serve
	}
	if c.AllOriginEmergency {
		if policy == nil {
			return errors.New("all_origin_emergency requires all_origin_admin_policy")
		}
		cmd := &emergencyCommand{policy: *policy, audit: audit.Record, nodeID: c.NodeID, volumeID: c.VolumeID, generation: config.Generation}
		if installed != nil {
			cmd.registry, cmd.minor = installed.Registry, installed.Binding.Minor
		}
		if c.AllOriginEmergencyApply && installed != nil {
			// A replay state that cannot be read refuses effects, not the
			// start (plan, section 4).
			a := &applyState{auditLine: audit.RecordLine, now: time.Now}
			a.guard, a.guardErr = emergencyadmin.OpenEmergencyApprovalGuard(*policy, hostreg.MaxReplayRecords,
				hostreg.NewReplayStore(installed.Binding.Witness, uint32(os.Geteuid())))
			cmd.apply = a
		}
		config.Emergency = cmd
	}
	return nil
}

// lossCommand is the accept-loss command with the EW1 policy and, with a
// registry installed, the emergency observer (Takeover rule 9: the loss
// machine reads the emergency state through it, so a pending or unreadable
// registry makes its step wait). The command still has no step store and
// no other side effect, so accept-loss and loss-resume stay rejected.
func lossCommand(c Config, audit *admin.AuditLog, policy *admin.Policy, installed *hostreg.Installed) *loss.Command {
	cmd := acceptLossCommand(c, audit)
	if policy != nil {
		cmd.Policy, cmd.Authorize = policy, nil
	}
	if installed != nil {
		cmd.Effects.Emergency = registry.LossObserver{Registry: installed.Registry}
	}
	return cmd
}

// installEmergencyControl loads the binding of all_origin_emergency_control
// and opens the enrolled registry read-only. Every defect refuses the
// start; nothing is created, enrolled or reconciled. Without the key it
// opens nothing and returns nil.
//
// Default recorded under Paul's standing rule: the daemon passes no
// coordination policy reader, because internal/coord stores only the loss_hold of
// a rollback, and registry.CoordPolicy fails closed without a hold source (Takeover
// rule 9). Every preview therefore refuses in the daemon until a hold
// source exists.
func installEmergencyControl(ctx context.Context, c Config) (*hostreg.Installed, error) {
	if c.AllOriginEmergencyControl == "" {
		return nil, nil
	}
	uid := uint32(os.Geteuid())
	b, err := hostreg.LoadBinding(c.AllOriginEmergencyControl, uid)
	if err == nil {
		err = b.CheckDirs(uid, []hostreg.Dir{{Field: "volume_dir", Path: c.VolumeDir}, {Field: "mountpoint", Path: c.Mountpoint},
			{Field: "control_dir", Path: c.ControlDir}})
	}
	if err != nil {
		return nil, fmt.Errorf("all_origin_emergency_control: %w", err)
	}
	in, err := hostreg.Open(ctx, b, nil)
	if err != nil {
		return nil, fmt.Errorf("all_origin_emergency_control: %w", err)
	}
	return in, nil
}

// Errors of the emergency command with a registry installed (EW1b C2).
var (
	// errEmergencyReadOnly: the registry is open without signer or approval
	// verifier, so approve, apply and resume have no effect yet.
	errEmergencyReadOnly = errors.New("emergency: registry is read-only in this process")
	// errEmergencyPending: a publish is pending; only an authorized resume
	// may reconcile it, never a read.
	errEmergencyPending = errors.New("emergency: registry publish pending; resume required")
	// errNoEmergencyPlanner: the process has no source for the plan a
	// preview must show (launches, pins, budget, observed policy).
	errNoEmergencyPlanner = errors.New("emergency: no plan source in this process")
	// errEmergencyLossDeferred: loss previews are not served (plan Q9).
	errEmergencyLossDeferred = errors.New("emergency: loss previews are not served")
)

// emergencyPlanner builds the candidate kind-2 plan object of a preview
// request against the current record. The daemon has none yet; tests
// supply one.
type emergencyPlanner func(ctx context.Context, cur em.Control, ref em.ObjectRef, r emergencyadmin.EmergencyRequest) ([]byte, error)

// emergencyCommand is the daemon's admin.EmergencyService.
type emergencyCommand struct {
	policy                       admin.Policy
	audit                        func(context.Context, admin.Event) error
	nodeID, volumeID, generation string
	// registry is the enrolled registry, read-only (nil: none installed).
	registry *registry.Registry
	minor    uint16
	plan     emergencyPlanner
	// boot is the boot gate's decision of this lifetime (nil: no gate).
	boot *hostreg.Boot
	// apply is set by all_origin_emergency_apply (emergencyapply.go).
	apply *applyState
}

// Level is the EM24 level of an emergency operation.
func (e *emergencyCommand) Level(op string) (admin.Level, bool) {
	return emergencyadmin.EmergencyOperationLevel(op)
}

// Serve answers one strictly decoded request. Reads are never audited; a
// Recovery-level request writes one denied event and has no effect.
func (e *emergencyCommand) Serve(ctx context.Context, peer admin.Peer, raw []byte) (json.RawMessage, error) {
	r, err := emergencyadmin.DecodeEmergencyRequest(raw)
	if err != nil {
		return nil, errors.New("invalid request")
	}
	level, _ := emergencyadmin.EmergencyOperationLevel(r.Operation)
	allowed := e.policy.Allows(peer, level)
	if level == admin.Read {
		if !allowed {
			return nil, errors.New("permission denied")
		}
		if r.Operation == emergencyadmin.OpEmergencyStatus {
			return e.status(r)
		}
		return e.preview(ctx, r)
	}
	if e.apply != nil {
		return e.serveApply(ctx, peer, r, allowed)
	}
	event := admin.Event{Time: time.Now().UTC(), Peer: peer, NodeID: e.nodeID, VolumeID: e.volumeID, Generation: e.generation, Operation: r.Operation, Outcome: "denied"}
	if err := e.audit(ctx, event); err != nil {
		return nil, errors.New("audit unavailable; control denied")
	}
	if !allowed {
		return nil, errors.New("control denied or unsupported")
	}
	if e.registry != nil {
		return nil, errEmergencyReadOnly
	}
	return nil, errNoEmergencyRegistry
}

// emergencyStatus is the emergency-status reply. Without a registry it is
// exactly {"registry_installed":false}. A pending registry is unreadable
// until an authorized resume, so it reports only its state. control_sha256
// names the current Control record, the last durable progress. With
// all_origin_emergency_boot_gate, boot_gate is this lifetime's outcome
// (NORMAL, BARRED, RECOVERING_EMERGENCY) and witness the control revision
// it made durable; without the key both say not-installed.
type emergencyStatus struct {
	RegistryInstalled bool   `json:"registry_installed"`
	State             string `json:"state,omitempty"`
	Mode              string `json:"mode,omitempty"`
	Revision          string `json:"revision,omitempty"`
	Phase             string `json:"phase,omitempty"`
	Transition        string `json:"transition,omitempty"`
	Generation        string `json:"generation,omitempty"`
	Designated        string `json:"designated,omitempty"`
	ControlSHA256     string `json:"control_sha256,omitempty"`
	BootGate          string `json:"boot_gate,omitempty"`
	Witness           string `json:"witness,omitempty"`
}

var emergencyPhases = map[em.Phase]string{em.PhaseEnrolled: "ENROLLED", em.PhaseIntent: "INTENT", em.PhaseExcluding: "EXCLUDING",
	em.PhaseSelecting: "SELECTING", em.PhaseLocalDurable: "LOCAL_DURABLE", em.PhaseActivating: "ACTIVATING",
	em.PhaseEmergencyActive: "EMERGENCY_ACTIVE", em.PhaseExitIntent: "EXIT_INTENT", em.PhasePairDurable: "PAIR_DURABLE",
	em.PhaseNormalRequired: "NORMAL_REQUIRED", em.PhaseExitCommitted: "EXIT_COMMITTED", em.PhaseGated: "GATED"}

func emergencyUUID(u em.UUID) string {
	h := hex.EncodeToString(u[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// status reads the installed registry. It never reconciles.
func (e *emergencyCommand) status(r emergencyadmin.EmergencyRequest) (json.RawMessage, error) {
	if e.registry == nil {
		return json.RawMessage(`{"registry_installed":false}`), nil
	}
	s := emergencyStatus{RegistryInstalled: true, State: "ready", BootGate: "not-installed", Witness: "not-installed"}
	if e.boot != nil {
		s.BootGate, s.Witness = e.boot.Outcome.String(), strconv.FormatUint(e.boot.Decision.Witness.Revision, 10)
	}
	c, ref, err := e.registry.Current()
	switch {
	case errors.Is(err, registry.ErrPending):
		s.State = "pending"
	case err != nil:
		return nil, err
	case r.Transition != "" && r.Transition != emergencyUUID(c.Transition):
		return nil, errors.New("emergency: unknown transition")
	default:
		phase, ok := emergencyPhases[c.Phase]
		if !ok {
			return nil, fmt.Errorf("emergency: control phase %d", c.Phase)
		}
		s.Mode = "normal"
		if registry.Active(c.Phase) {
			s.Mode = "emergency"
		}
		s.Revision, s.Phase = strconv.FormatUint(c.Revision, 10), phase
		s.Transition, s.Generation, s.Designated = emergencyUUID(c.Transition), emergencyUUID(c.Generation), emergencyUUID(c.Designated)
		s.ControlSHA256 = hex.EncodeToString(ref.SHA256[:])
	}
	return json.Marshal(s)
}

var previewActions = map[string]string{emergencyadmin.OpEmergencyPreviewActivate: "activate",
	emergencyadmin.OpEmergencyPreviewAdmit: "admit", emergencyadmin.OpEmergencyPreviewExit: "exit"}

// preview builds the candidate plan, checks it with Registry.Preview (the
// current record and a fresh coordination read; nothing is written) and
// returns the canonical plan document. The plan must answer the request:
// its action, its node (the designated survivor of an activation, the peer
// of an admission or exit) and, where the request names them, its closures.
func (e *emergencyCommand) preview(ctx context.Context, r emergencyadmin.EmergencyRequest) (json.RawMessage, error) {
	switch {
	case e.registry == nil:
		return nil, errNoEmergencyRegistry
	case r.Loss:
		return nil, errEmergencyLossDeferred
	}
	cur, ref, err := e.registry.Current()
	if errors.Is(err, registry.ErrPending) {
		return nil, errEmergencyPending
	}
	if err != nil {
		return nil, err
	}
	if e.plan == nil {
		return nil, errNoEmergencyPlanner
	}
	object, err := e.plan(ctx, cur, ref, r)
	if err != nil {
		return nil, err
	}
	if err := e.registry.Preview(ctx, object, nil, false, false); err != nil {
		return nil, err
	}
	doc, err := emergencyadmin.EmergencyPlanDocumentFor(object, e.minor)
	if err != nil {
		return nil, err
	}
	node := doc.Peer
	if r.Operation == emergencyadmin.OpEmergencyPreviewActivate {
		node = doc.Designated
	}
	if doc.Action != previewActions[r.Operation] || node != r.Node || len(r.Closures) > 0 && !slices.Equal(doc.Closures, r.Closures) {
		return nil, errors.New("emergency: plan does not answer the preview request")
	}
	// The reply is the document itself: canonical JSON the operator saves
	// and hands back as the plan of emergency-approve.
	return emergencyadmin.EncodeEmergencyPlan(doc)
}

// runEmergency is `homelabfs emergency --config FILE (--status | --request
// FILE)`: one request to the replication-serve admin socket, the reply
// JSON on output.
func runEmergency(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("emergency", flag.ContinueOnError)
	f.SetOutput(stderr)
	config := f.String("config", "", "private version 1 JSON configuration file")
	status := f.Bool("status", false, "send emergency-status")
	request := f.String("request", "", "file holding one emergency request (emergencyadmin JSON)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || f.NArg() != 0 || *status == (*request != "") {
		return fmt.Errorf("emergency requires --config FILE and exactly one of --status or --request FILE")
	}
	c, err := withSockets(loadStatusConfig(ctx, *config))
	if err != nil {
		return err
	}
	var frame []byte
	if *status {
		frame, err = emergencyadmin.EncodeEmergencyRequest(emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyStatus})
	} else {
		var raw []byte
		if raw, err = os.ReadFile(*request); err == nil {
			var r emergencyadmin.EmergencyRequest
			if r, err = emergencyadmin.DecodeEmergencyRequest(raw); err == nil {
				frame, err = emergencyadmin.EncodeEmergencyRequest(r)
			}
		}
	}
	if err != nil {
		return err
	}
	reply, err := admin.CallEmergency(ctx, filepath.Join(c.ControlDir, serveAdminSocket), frame)
	if len(reply) > 0 {
		if _, werr := fmt.Fprintln(output, string(reply)); werr != nil {
			return errors.Join(err, werr)
		}
	}
	return err
}
