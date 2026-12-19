package emergencyadmin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

func tAuditFile(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "audit.jsonl")
}

func tRequestedLine(t *testing.T) []byte {
	t.Helper()
	e := tEmergencyEvent()
	e.Outcome = admin.LossRequested
	line, err := EncodeEmergencyEvent(e)
	if err != nil {
		t.Fatal(err)
	}
	return line
}

// EW1b C1: the audit accepts one canonical EmergencyEvent line.
func TestAuditAcceptsEmergencyEvent(t *testing.T) {
	name := tAuditFile(t)
	a, err := admin.OpenAudit(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	if err := a.RecordLine(t.Context(), tRequestedLine(t)); err != nil {
		t.Fatalf("valid requested emergency event refused: %v", err)
	}
	denied, err := EncodeEmergencyEvent(EmergencyEvent{Time: tInWindow, Peer: admin.Peer{UID: 7}, NodeID: tUUID1, Operation: OpEmergencyApply, Outcome: admin.LossDenied})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RecordLine(t.Context(), denied); err != nil {
		t.Fatalf("denied emergency event refused: %v", err)
	}
	raw, _ := os.ReadFile(name)
	if string(raw) != string(tRequestedLine(t))+"\n"+string(denied)+"\n" {
		t.Fatalf("audit holds %q", raw)
	}
}

// Every malformed emergency line is refused and leaves the file untouched.
func TestAuditRefusesMalformedEmergencyEvent(t *testing.T) {
	name := tAuditFile(t)
	a, err := admin.OpenAudit(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	good := string(tRequestedLine(t))
	raw := func(mutate func(*EmergencyEvent)) string {
		e := tEmergencyEvent()
		approver := *e.Approver
		e.Approver = &approver
		mutate(&e)
		b, err := json.Marshal(e) // bypasses EncodeEmergencyEvent's checks
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for label, bad := range map[string]string{
		"unknown field":        strings.Replace(good, `{"time"`, `{"extra":1,"time"`, 1),
		"null plan, requested": raw(func(e *EmergencyEvent) { e.Outcome = admin.LossRequested; e.PlanSHA256 = nil }),
		"approve, other uid":   raw(func(e *EmergencyEvent) { e.Operation = OpEmergencyApprove; e.Peer.UID = 3000 }),
		"read operation":       raw(func(e *EmergencyEvent) { e.Operation = OpEmergencyStatus }),
		"part of an approval":  raw(func(e *EmergencyEvent) { e.NotAfter = nil }),
		"missing key":          strings.Replace(good, `"not_after":`, `"x_after":`, 1),
		"noncanonical":         strings.Replace(good, `{"time"`, `{ "time"`, 1),
		"trailing data":        good + `{}`,
		"two lines":            good + "\n" + good,
		"case-variant key":     strings.Replace(good, `"outcome"`, `"Outcome"`, 1),
	} {
		if err := a.RecordLine(t.Context(), []byte(bad)); err == nil {
			t.Errorf("%s: recorded %q", label, bad)
		}
	}
	if raw, _ := os.ReadFile(name); len(raw) != 0 {
		t.Fatalf("a refused line touched the audit: %q", raw)
	}
}

// A reopen validates all three line kinds, and refuses a torn or a
// malformed emergency line without repairing the file.
func TestAuditReopenValidatesEmergencyLines(t *testing.T) {
	name := tAuditFile(t)
	a, err := admin.OpenAudit(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	step := "L2"
	loss, err := admin.EncodeLossEvent(admin.LossEvent{Time: tInWindow, NodeID: "n", Operation: admin.OpAcceptLoss, Outcome: admin.LossApplied, Closure: tUUID2, Step: &step})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Record(t.Context(), admin.Event{Operation: "emergency-apply", Outcome: "denied"}); err != nil {
		t.Fatal(err)
	}
	for _, line := range [][]byte{loss, tRequestedLine(t)} {
		if err := a.RecordLine(t.Context(), line); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if a, err = admin.OpenAudit(t.Context(), name); err != nil {
		t.Fatalf("reopen with all three line kinds: %v", err)
	}
	_ = a.Close()
	whole, _ := os.ReadFile(name)
	for label, tail := range map[string]string{
		"torn last line": string(tRequestedLine(t))[:40],
		"malformed line": strings.Replace(string(tRequestedLine(t)), `"requested"`, `"uncertain"`, 1) + "\n",
	} {
		damaged := append(append([]byte(nil), whole...), tail...)
		if err := os.WriteFile(name, damaged, 0o600); err != nil {
			t.Fatal(err)
		}
		if a, err := admin.OpenAudit(t.Context(), name); err == nil {
			_ = a.Close()
			t.Fatalf("%s: reopen accepted", label)
		}
		if after, _ := os.ReadFile(name); string(after) != string(damaged) {
			t.Fatalf("%s: reopen changed the audit", label)
		}
	}
}
