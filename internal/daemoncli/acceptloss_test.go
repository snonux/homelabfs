package daemoncli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// W2: all_origin_accept_loss serves the accept-loss operations on the
// replication-serve admin socket. The daemon has no evidence source, step
// store or side effects yet, so every operation is refused: reads return
// an error and are not audited; Recovery-level ones from the daemon UID
// are denied (EM24: no implicit daemon UID; review round 1), one denied
// event each, in the same audit file, which still reopens. Status and the
// denied controls are unchanged.
func TestServeAcceptLossKey(t *testing.T) {
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) { c.AllOriginAdmin, c.AllOriginAcceptLoss = true, true })
	c := s.configs[0]
	socket := filepath.Join(c.ControlDir, serveAdminSocket)
	if _, err := admin.CallLoss(t.Context(), socket, admin.LossRequest{Version: 1, Operation: admin.OpRecoveryEvidence}); err == nil || err.Error() != "loss: no evidence report" {
		t.Fatalf("recovery-evidence: %v", err)
	}
	for _, op := range []string{admin.OpLossStatus, admin.OpLossPreview} {
		if _, err := admin.CallLoss(t.Context(), socket, admin.LossRequest{Version: 1, Operation: op}); err == nil {
			t.Fatalf("%s answered", op)
		}
	}
	recovery := []string{admin.OpLossApprove, admin.OpAcceptLoss, admin.OpLossResume}
	for _, op := range recovery {
		reply, err := admin.CallLoss(t.Context(), socket, admin.LossRequest{Version: 1, Operation: op, Plan: []byte("{}"), Approval: []byte("{}"),
			ConfirmVolume: c.VolumeID, ConfirmEvidence: strings.Repeat("0", 64)})
		if err == nil || err.Error() != "control denied or unsupported" || reply.Approval != nil || reply.Reached != nil {
			t.Fatalf("%s: %+v %v", op, reply, err)
		}
	}
	if r, err := admin.Call(t.Context(), socket, admin.Request{Version: 1, Operation: "status"}); err != nil || r.Status == nil || r.Loss != nil {
		t.Fatalf("status: %+v %v", r, err)
	}
	if _, err := admin.Call(t.Context(), socket, admin.Request{Version: 1, Operation: "test-fault", Fault: "journal-before-sync", Enabled: true}); err == nil {
		t.Fatal("test-fault admitted")
	}
	closeSolo(t, serve)
	name := filepath.Join(c.ControlDir, serveAdminAudit)
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for line := range strings.SplitSeq(strings.TrimSuffix(string(raw), "\n"), "\n") {
		var e struct{ Operation, Outcome string }
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		got = append(got, e.Operation+":"+e.Outcome)
	}
	want := []string{"loss-approve:denied", "accept-loss:denied", "loss-resume:denied", "test-fault:denied"}
	if !slices.Equal(got, want) {
		t.Fatalf("audit %v, want %v", got, want)
	}
	a, err := admin.OpenAudit(t.Context(), name)
	if err != nil {
		t.Fatalf("audit with loss lines does not reopen: %v", err)
	}
	_ = a.Close()
}

// The daemon's command admits the Read level only: its Authorize refuses
// Recovery for every peer, the daemon UID included, unless an EM24 policy
// is configured (EW1); it carries the configured volume ID for the typed-back
// check. Without the Authorize the daemon UID would be admitted (the
// review round 1 mutant), and this test fails.
func TestAcceptLossCommandRefusesRecovery(t *testing.T) {
	c := Config{NodeID: "n", VolumeID: "v"}
	cmd := acceptLossCommand(c, nil)
	if cmd.Authorize == nil || cmd.VolumeID != "v" || cmd.DaemonUID != uint32(os.Geteuid()) {
		t.Fatalf("command %+v", cmd)
	}
	daemon := admin.Peer{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}
	if !cmd.Authorize(daemon, admin.Read) || cmd.Authorize(daemon, admin.Recovery) || cmd.Authorize(daemon, admin.Control) {
		t.Fatal("daemon command authorization is not Read-only")
	}
	var lines []string
	cmd.Audit = func(_ context.Context, l []byte) error { lines = append(lines, string(l)); return nil }
	for _, op := range []string{admin.OpLossApprove, admin.OpAcceptLoss, admin.OpLossResume} {
		if _, err := cmd.Serve(t.Context(), daemon, admin.LossRequest{Version: 1, Operation: op}); err == nil {
			t.Fatalf("%s admitted", op)
		}
	}
	if len(lines) != 3 || strings.Count(strings.Join(lines, ""), `"outcome":"denied"`) != 3 {
		t.Fatalf("audit %v", lines)
	}
}
