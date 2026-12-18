package loss

import (
	"context"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

const ew1Realm = "0b1e2d3c-4f5a-4b6c-8d7e-9f0a1b2c3d4e"

// EW1 (EM24): with a Policy the command admits exactly the UIDs the policy
// lists per level. The recovery principal (not the daemon UID) is admitted
// to Recovery; the daemon UID, listed for read and control only, is
// denied. Without the Policy rule the daemon-UID equality check would deny
// the recovery principal, and this test fails.
func TestCommandPolicyAdmitsOnlyListedRecoveryPrincipal(t *testing.T) {
	const daemonUID, operator = 1000, 2000
	p := &admin.Policy{Schema: admin.PolicySchema, DaemonUID: daemonUID, Realm: ew1Realm,
		Read: []uint32{daemonUID, operator}, Control: []uint32{daemonUID}, Recovery: []uint32{operator}}
	var lines []string
	cmd := &Command{NodeID: "n", DaemonUID: daemonUID, VolumeID: "v", Policy: p, Now: time.Now,
		Audit: func(_ context.Context, l []byte) error { lines = append(lines, string(l)); return nil }}
	r := admin.LossRequest{Version: 1, Operation: admin.OpAcceptLoss}
	if _, err := cmd.Serve(t.Context(), admin.Peer{UID: daemonUID}, r); err == nil || err.Error() != "control denied or unsupported" {
		t.Fatalf("daemon uid at recovery: %v", err)
	}
	if _, err := cmd.Serve(t.Context(), admin.Peer{UID: operator}, r); err == nil || err.Error() == "control denied or unsupported" {
		t.Fatalf("recovery principal not admitted: %v", err)
	}
	all := strings.Join(lines, "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"outcome":"denied"`) || !strings.Contains(lines[1], `"outcome":"requested"`) || !strings.Contains(lines[2], `"outcome":"rejected"`) {
		t.Fatalf("audit %s", all)
	}
	// Read is the policy's read list too: a UID listed nowhere is refused.
	if _, err := cmd.Serve(t.Context(), admin.Peer{UID: 3000}, admin.LossRequest{Version: 1, Operation: admin.OpLossStatus}); err == nil || err.Error() != "permission denied" {
		t.Fatalf("unlisted read: %v", err)
	}
}

// Negative: an invalid policy (recovery lists the daemon UID) admits
// nobody, the daemon UID included, at any level.
func TestCommandInvalidPolicyAdmitsNobody(t *testing.T) {
	const daemonUID = 1000
	p := &admin.Policy{Schema: admin.PolicySchema, DaemonUID: daemonUID, Realm: ew1Realm,
		Read: []uint32{daemonUID}, Recovery: []uint32{daemonUID}}
	cmd := &Command{NodeID: "n", DaemonUID: daemonUID, VolumeID: "v", Policy: p, Now: time.Now,
		Audit: func(context.Context, []byte) error { return nil }}
	for _, op := range []string{admin.OpLossStatus, admin.OpAcceptLoss} {
		if _, err := cmd.Serve(t.Context(), admin.Peer{UID: daemonUID}, admin.LossRequest{Version: 1, Operation: op}); err == nil ||
			(err.Error() != "permission denied" && err.Error() != "control denied or unsupported") {
			t.Fatalf("%s: %v", op, err)
		}
	}
}
