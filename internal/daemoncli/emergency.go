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
// lines) is task e65 (EW1b). Only the daemon UID can use admin's client
// today (socket owner and server UID checks), so no recovery principal
// reaches the Recovery path through it yet (EW4).
//
// Nothing calls either but a peer's request on the socket.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/admin/emergencyadmin"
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
// what W2 set.
func applyAdminPolicy(c Config, config *admin.Config, audit *admin.AuditLog) error {
	var policy *admin.Policy
	if c.AllOriginAdminPolicy != "" {
		p, err := loadAdminPolicy(c.AllOriginAdminPolicy)
		if err != nil {
			return err
		}
		policy = &p
		config.Authorize = p.Authorize()
	}
	if c.AllOriginAcceptLoss {
		cmd := acceptLossCommand(c, audit)
		if policy != nil {
			cmd.Policy, cmd.Authorize = policy, nil
		}
		config.Loss = cmd.Serve
	}
	if c.AllOriginEmergency {
		if policy == nil {
			return errors.New("all_origin_emergency requires all_origin_admin_policy")
		}
		config.Emergency = &emergencyCommand{policy: *policy, audit: audit.Record, nodeID: c.NodeID, volumeID: c.VolumeID, generation: config.Generation}
	}
	return nil
}

// emergencyCommand is the daemon's admin.EmergencyService.
type emergencyCommand struct {
	policy                       admin.Policy
	audit                        func(context.Context, admin.Event) error
	nodeID, volumeID, generation string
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
			return json.RawMessage(`{"registry_installed":false}`), nil
		}
		return nil, errNoEmergencyRegistry
	}
	event := admin.Event{Time: time.Now().UTC(), Peer: peer, NodeID: e.nodeID, VolumeID: e.volumeID, Generation: e.generation, Operation: r.Operation, Outcome: "denied"}
	if err := e.audit(ctx, event); err != nil {
		return nil, errors.New("audit unavailable; control denied")
	}
	if !allowed {
		return nil, errors.New("control denied or unsupported")
	}
	return nil, errNoEmergencyRegistry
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
	c, err := loadStatusConfig(ctx, *config)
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
