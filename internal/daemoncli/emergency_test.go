package daemoncli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/admin/emergencyadmin"
)

const ew1Realm = "0b1e2d3c-4f5a-4b6c-8d7e-9f0a1b2c3d4e"

// ew1Policy is a valid policy for this process: the daemon UID reads and
// holds the test control; recovery lists only another UID.
func ew1Policy() admin.Policy {
	d := uint32(os.Geteuid())
	other := d + 1
	return admin.Policy{Schema: admin.PolicySchema, DaemonUID: d, Realm: ew1Realm, Read: []uint32{d, other}, Control: []uint32{d}, Recovery: []uint32{other}}
}

// writePolicy writes p canonically (or raw when p fails to encode) with
// mode and returns the path.
func writePolicy(t *testing.T, p admin.Policy, mode os.FileMode) string {
	t.Helper()
	b, err := admin.EncodePolicy(p)
	if err != nil {
		b, _ = json.Marshal(p)
	}
	name := filepath.Join(t.TempDir(), "admin-policy.json")
	if err := os.WriteFile(name, b, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, mode); err != nil {
		t.Fatal(err)
	}
	return name
}

// EW1 keys are refused without their prerequisites and with a bad path.
func TestEW1KeysRequireAdminAndPolicy(t *testing.T) {
	good := writePolicy(t, ew1Policy(), 0o600)
	for _, tc := range []struct {
		name string
		set  func(*Config)
		want string
	}{
		{"policy without admin", func(c *Config) { c.AllOriginAdminPolicy = good }, "all_origin_admin_policy requires all_origin_admin"},
		{"emergency without admin", func(c *Config) { c.AllOriginEmergency = true }, "all_origin_emergency requires all_origin_admin and all_origin_admin_policy"},
		{"emergency without policy", func(c *Config) { c.AllOriginAdmin, c.AllOriginEmergency = true, true }, "all_origin_emergency requires all_origin_admin and all_origin_admin_policy"},
		{"relative policy", func(c *Config) { c.AllOriginAdmin, c.AllOriginAdminPolicy = true, "policy.json" }, "all_origin_admin_policy must be clean, absolute"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServeCluster(t)
			c := s.configs[0]
			tc.set(&c)
			writeAllOrigin(t, configName(c), c)
			if _, err := loadConfig(t.Context(), configName(c)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// Every safety guard of the policy loader refuses startup: a policy that
// lists the daemon UID for recovery (no implicit daemon UID, EM24), one
// for another daemon UID, a group-writable file, a noncanonical file and
// a missing file. Without the guard the daemon would start.
func TestEW1PolicyLoaderFailsClosed(t *testing.T) {
	d := uint32(os.Geteuid())
	daemonRecovery := ew1Policy()
	daemonRecovery.Recovery = []uint32{d}
	otherDaemon := ew1Policy()
	otherDaemon.DaemonUID, otherDaemon.Control = d+7, nil
	canonical, err := admin.EncodePolicy(ew1Policy())
	if err != nil {
		t.Fatal(err)
	}
	spaced := filepath.Join(t.TempDir(), "spaced.json")
	if err := os.WriteFile(spaced, append(canonical, ' '), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, path, want string }{
		{"recovery lists the daemon uid", writePolicy(t, daemonRecovery, 0o600), "recovery to the daemon uid"},
		{"another daemon uid", writePolicy(t, otherDaemon, 0o600), "daemon_uid"},
		{"group writable", writePolicy(t, ew1Policy(), 0o620), "no group or other write"},
		{"noncanonical", spaced, "policy"},
		{"missing", filepath.Join(t.TempDir(), "absent.json"), "no such file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := loadAdminPolicy(tc.path); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	link := filepath.Join(t.TempDir(), "link.json")
	if err := os.Symlink(writePolicy(t, ew1Policy(), 0o600), link); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAdminPolicy(link); err == nil {
		t.Fatal("symlinked policy admitted")
	}
	if os.Geteuid() == 0 {
		foreign := writePolicy(t, ew1Policy(), 0o600)
		if err := os.Chown(foreign, 4242, 4242); err != nil {
			t.Fatal(err)
		}
		if _, err := loadAdminPolicy(foreign); err == nil || !strings.Contains(err.Error(), "owned by the daemon uid") {
			t.Fatalf("foreign owner: %v", err)
		}
	}
	if p, err := loadAdminPolicy(writePolicy(t, ew1Policy(), 0o600)); err != nil || p.DaemonUID != d {
		t.Fatalf("valid policy: %+v %v", p, err)
	}
}

// With all_origin_admin_policy and all_origin_accept_loss the served loss
// command carries the policy: the daemon UID, never listed for recovery,
// is still denied at the Recovery level (one denied event each), and the
// policy's read list decides reads.
func TestServeAdminPolicyAppliesToLoss(t *testing.T) {
	s := newServeCluster(t)
	name := writePolicy(t, ew1Policy(), 0o600)
	serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) {
		c.AllOriginAdmin, c.AllOriginAcceptLoss, c.AllOriginAdminPolicy = true, true, name
	})
	socket := filepath.Join(s.configs[0].ControlDir, serveAdminSocket)
	if _, err := admin.CallLoss(t.Context(), socket, admin.LossRequest{Version: 1, Operation: admin.OpRecoveryEvidence}); err == nil || err.Error() != "loss: no evidence report" {
		t.Fatalf("recovery-evidence: %v", err)
	}
	if _, err := admin.CallLoss(t.Context(), socket, admin.LossRequest{Version: 1, Operation: admin.OpAcceptLoss, Plan: []byte("{}"), Approval: []byte("{}"),
		ConfirmVolume: s.configs[0].VolumeID, ConfirmEvidence: strings.Repeat("0", 64)}); err == nil || err.Error() != "control denied or unsupported" {
		t.Fatalf("accept-loss from the daemon uid: %v", err)
	}
	if r, err := admin.Call(t.Context(), socket, admin.Request{Version: 1, Operation: "status"}); err != nil || r.Status == nil {
		t.Fatalf("status for a listed reader: %+v %v", r, err)
	}
	closeSolo(t, serve)
	if got := auditOutcomes(t, s.configs[0]); !slices.Equal(got, []string{"accept-loss:denied"}) {
		t.Fatalf("audit %v", got)
	}
}

// The policy narrows admin1.0 too: a policy whose read list omits the
// daemon UID refuses status to it. Without the Authorize hook the daemon
// UID would get status, and this test fails.
func TestServeAdminPolicyNarrowsStatus(t *testing.T) {
	s := newServeCluster(t)
	p := ew1Policy()
	p.Read = []uint32{p.Recovery[0]}
	name := writePolicy(t, p, 0o600)
	startSolo(t, s, 0, defaultServeOptions, func(c *Config) { c.AllOriginAdmin, c.AllOriginAdminPolicy = true, name })
	socket := filepath.Join(s.configs[0].ControlDir, serveAdminSocket)
	if _, err := admin.Call(t.Context(), socket, admin.Request{Version: 1, Operation: "status"}); err == nil || err.Error() != "permission denied" {
		t.Fatalf("status: %v", err)
	}
}

// all_origin_emergency serves the hfsctl emergency operations. The
// daemon installs no emergency registry (EW1 default): status reports
// that, previews are refused, and every Recovery-level operation is
// denied and audited once, whatever the peer, and has no effect.
func TestServeEmergencyKey(t *testing.T) {
	s := newServeCluster(t)
	name := writePolicy(t, ew1Policy(), 0o600)
	serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) {
		c.AllOriginAdmin, c.AllOriginAdminPolicy, c.AllOriginEmergency = true, name, true
	})
	socket := filepath.Join(s.configs[0].ControlDir, serveAdminSocket)
	call := func(r emergencyadmin.EmergencyRequest) (json.RawMessage, error) {
		t.Helper()
		frame, err := emergencyadmin.EncodeEmergencyRequest(r)
		if err != nil {
			t.Fatal(err)
		}
		return admin.CallEmergency(t.Context(), socket, frame)
	}
	reply, err := call(emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyStatus})
	if err != nil || string(reply) != `{"registry_installed":false}` {
		t.Fatalf("status: %s %v", reply, err)
	}
	node := s.configs[1].NodeID
	if _, err := call(emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyPreviewExit, Node: node}); err == nil || err.Error() != errNoEmergencyRegistry.Error() {
		t.Fatalf("preview: %v", err)
	}
	if _, err := call(emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyResume, Transition: uuidN(9).String()}); err == nil || err.Error() != "control denied or unsupported" {
		t.Fatalf("resume from the daemon uid: %v", err)
	}
	if _, err := admin.CallEmergency(t.Context(), socket, []byte(`{"operation":"emergency-status","version":1,"version":1}`)); err == nil || err.Error() != "invalid request" {
		t.Fatalf("duplicate key: %v", err)
	}
	closeSolo(t, serve)
	if got := auditOutcomes(t, s.configs[0]); !slices.Equal(got, []string{"emergency-resume:denied"}) {
		t.Fatalf("audit %v", got)
	}
}

// The command itself: a listed recovery principal is admitted by the
// policy and still denied (no registry, no effect), with the distinct
// error; an unlisted UID gets no read. Without the policy check an
// unlisted UID would read status, and this test fails.
func TestEmergencyCommandPolicy(t *testing.T) {
	p := ew1Policy()
	var events []admin.Event
	cmd := &emergencyCommand{policy: p, nodeID: "n", volumeID: "v", generation: "g",
		audit: func(_ context.Context, e admin.Event) error { events = append(events, e); return nil }}
	status, _ := emergencyadmin.EncodeEmergencyRequest(emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyStatus})
	if _, err := cmd.Serve(t.Context(), admin.Peer{UID: p.Recovery[0] + 1}, status); err == nil || err.Error() != "permission denied" {
		t.Fatalf("unlisted read: %v", err)
	}
	resume, _ := emergencyadmin.EncodeEmergencyRequest(emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyResume, Transition: uuidN(9).String()})
	if _, err := cmd.Serve(t.Context(), admin.Peer{UID: p.Recovery[0]}, resume); err == nil || err.Error() != errNoEmergencyRegistry.Error() {
		t.Fatalf("recovery principal: %v", err)
	}
	if len(events) != 1 || events[0].Outcome != "denied" || events[0].Operation != emergencyadmin.OpEmergencyResume || events[0].Peer.UID != p.Recovery[0] {
		t.Fatalf("events %+v", events)
	}
	cmd.audit = func(context.Context, admin.Event) error { return os.ErrClosed }
	if _, err := cmd.Serve(t.Context(), admin.Peer{UID: p.Recovery[0]}, resume); err == nil || err.Error() != "audit unavailable; control denied" {
		t.Fatalf("audit failure: %v", err)
	}
}

// The emergency CLI sends one request and prints the reply.
func TestEmergencyCLI(t *testing.T) {
	s := newServeCluster(t)
	name := writePolicy(t, ew1Policy(), 0o600)
	startSolo(t, s, 0, defaultServeOptions, func(c *Config) {
		c.AllOriginAdmin, c.AllOriginAdminPolicy, c.AllOriginEmergency = true, name, true
	})
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"emergency", "--config", configName(s.configs[0]), "--status"}, &out, &out); err != nil || strings.TrimSpace(out.String()) != `{"registry_installed":false}` {
		t.Fatalf("emergency --status: %q %v", out.String(), err)
	}
	if err := Run(t.Context(), []string{"emergency", "--config", configName(s.configs[0])}, &out, &out); err == nil {
		t.Fatal("emergency without a request admitted")
	}
	req := filepath.Join(t.TempDir(), "req.json")
	if err := os.WriteFile(req, []byte(`{"operation":"emergency-preview-exit","version":1,"node":"`+s.configs[1].NodeID+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), []string{"emergency", "--config", configName(s.configs[0]), "--request", req}, &out, &out); err == nil || err.Error() != errNoEmergencyRegistry.Error() {
		t.Fatalf("emergency --request: %v", err)
	}
}

// auditOutcomes lists operation:outcome of the serve audit file, which
// must still reopen.
func auditOutcomes(t *testing.T, c Config) []string {
	t.Helper()
	name := filepath.Join(c.ControlDir, serveAdminAudit)
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for line := range strings.SplitSeq(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		var e struct{ Operation, Outcome string }
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		got = append(got, e.Operation+":"+e.Outcome)
	}
	a, err := admin.OpenAudit(t.Context(), name)
	if err != nil {
		t.Fatalf("audit does not reopen: %v", err)
	}
	_ = a.Close()
	return got
}

// The accept-loss command applyAdminPolicy wires carries the policy and no
// Read-only Authorize: the policy's recovery UID is admitted (and then
// rejected, the daemon having no loss side effects), the daemon UID is
// denied. Keeping the Read-only Authorize next to the policy (review
// round 1 mutant) denies the recovery UID, and this test fails.
func TestApplyAdminPolicyAdmitsRecoveryPrincipalToLoss(t *testing.T) {
	p := ew1Policy()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	audit, err := admin.OpenAudit(t.Context(), filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = audit.Close() }()
	c := Config{NodeID: "n", VolumeID: "v", AllOriginAdmin: true, AllOriginAcceptLoss: true, AllOriginAdminPolicy: writePolicy(t, p, 0o600)}
	var config admin.Config
	if err := applyAdminPolicy(c, &config, audit, nil); err != nil || config.Loss == nil || config.Authorize == nil || config.Emergency != nil {
		t.Fatalf("wiring: %v", err)
	}
	r := admin.LossRequest{Version: 1, Operation: admin.OpAcceptLoss}
	if _, err := config.Loss(t.Context(), admin.Peer{UID: p.DaemonUID}, r); err == nil || err.Error() != "control denied or unsupported" {
		t.Fatalf("daemon uid: %v", err)
	}
	if _, err := config.Loss(t.Context(), admin.Peer{UID: p.Recovery[0]}, r); err == nil || err.Error() == "control denied or unsupported" {
		t.Fatalf("recovery principal not admitted: %v", err)
	}
}
