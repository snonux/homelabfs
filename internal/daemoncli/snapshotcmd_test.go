package daemoncli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// snapshotCommand runs "homelabfs snapshot ARGS --config FILE" against
// daemon m, again for as long as the daemon says to retry.
func (s *snapshotCluster) snapshotCommand(m int, args ...string) (admin.SnapshotBarrierStatus, error) {
	s.t.Helper()
	return retried(s.t, func() (admin.SnapshotBarrierStatus, error) { return s.snapshotCommandOnce(m, args...) })
}

func (s *snapshotCluster) snapshotCommandOnce(m int, args ...string) (admin.SnapshotBarrierStatus, error) {
	s.t.Helper()
	var out, stderr bytes.Buffer
	err := Run(s.t.Context(), append(append([]string{"snapshot"}, args...), "--config", configName(s.configs[m])), &out, &stderr)
	var st admin.SnapshotBarrierStatus
	if out.Len() > 0 {
		if err := json.Unmarshal(out.Bytes(), &st); err != nil {
			s.t.Fatalf("output %q: %v", out.String(), err)
		}
	}
	return st, err
}

func (s *snapshotCluster) file(name string, raw []byte) string {
	s.t.Helper()
	path := filepath.Join(s.t.TempDir(), name)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		s.t.Fatal(err)
	}
	return path
}

// A whole barrier through the commands, and an abort: each prints the state
// that the daemon reports.
func TestSnapshotCommands(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	allow, err := admin.EncodeSnapshotAllowlist(s.allow)
	if err != nil {
		t.Fatal(err)
	}
	h, err := record.NormalAuthorityHash(s.auth)
	if err != nil {
		t.Fatal(err)
	}
	allowFile := s.file("allow.json", allow)
	start := func(m int, set record.UUID, authority string) (admin.SnapshotBarrierStatus, error) {
		return s.snapshotCommand(m, "barrier", "--closure", s.allow.Closure, "--set", set.String(), "--allowlist", allowFile, "--plan-sha256", s.allow.PlanSHA256,
			"--expected-authority-sha256", authority, "--gate-ms", "30000", "--cut-ms", "30000", "--hold-ms", "120000")
	}
	set, authority := uuidN(0x51), hex.EncodeToString(h[:])
	if st, err := start(0, set, strings.Repeat("03", 32)); err == nil || !strings.Contains(err.Error(), barrier.RefuseAuthorityChanged) || st.Set != "" {
		t.Fatalf("another authority: %+v %v", st, err)
	}
	if _, err := start(1, set, authority); err == nil || !strings.Contains(err.Error(), barrier.RefuseNotSequencer) {
		t.Fatalf("at B: %v", err)
	}
	if st, err := start(0, set, authority); err != nil || st.Set != set.String() {
		t.Fatalf("barrier: %+v %v", st, err)
	}
	s.awaitPhase(set, "HELD")
	if st, err := s.snapshotCommand(0, "status", "--set", set.String()); err != nil || st.Phase != "HELD" || len(st.Waiting) != len(s.allow.Entries) {
		t.Fatalf("status: %+v %v", st, err)
	}
	for i, e := range s.allow.Entries {
		ack := s.file("ack.json", s.ackBytes(set, e))
		if i == 0 {
			if _, err := s.snapshotCommand(0, "hold-ack", "--set", uuidN(0x52).String(), "--ack", ack); err == nil || !strings.Contains(err.Error(), "names set") {
				t.Fatalf("the hold-ack of another set was sent: %v", err)
			}
		}
		if _, err := s.snapshotCommand(0, "hold-ack", "--set", set.String(), "--ack", ack); err != nil {
			t.Fatal(err)
		}
	}
	if st := s.awaitPhase(set, "RELEASED"); !st.Pinned {
		t.Fatalf("%+v", st)
	}
	if st, err := s.snapshotCommand(0, "release", "--set", set.String()); err != nil || st.Phase != "RELEASED" || !st.Pinned {
		t.Fatalf("release reports: %+v %v", st, err)
	}
	// N6 of review 1: an abort that came too late is no success.
	if st, err := s.snapshotCommand(0, "release", "--set", set.String(), "--abort"); err == nil || !strings.Contains(err.Error(), "had ended RELEASED") || st.Phase != "RELEASED" {
		t.Fatalf("abort of a RELEASED set: %+v %v", st, err)
	}
	if st, err := s.snapshotCommand(0, "rollback-preview"); err == nil || !strings.Contains(err.Error(), "restore validation") || st.Set != "" {
		t.Fatalf("rollback-preview: %+v %v", st, err)
	}
	other := uuidN(0x53)
	if _, err := start(0, other, authority); err != nil {
		t.Fatal(err)
	}
	if st, err := s.snapshotCommand(0, "release", "--set", other.String(), "--abort"); err != nil || st.Phase != "ABORTED" {
		t.Fatalf("abort: %+v %v", st, err)
	}
	s.wantPins(0, 1+pinnedAs(s, other))
}

// pinnedAs is 1 when set was aborted after its CUT.
func pinnedAs(s *snapshotCluster, set record.UUID) int {
	if st, err := s.status(0, set); err == nil && st.Status.Pinned {
		return 1
	}
	return 0
}

// N6 of review 1: a reply about another set, or none, is an error and not
// printed.
func TestSnapshotReplyNamesTheSet(t *testing.T) {
	set, other := uuidN(0x51).String(), uuidN(0x52).String()
	for name, c := range map[string]struct {
		reply *admin.SnapshotBarrierStatus
		abort bool
		ok    bool
	}{
		"the set":       {&admin.SnapshotBarrierStatus{Set: set, Phase: "HELD"}, false, true},
		"another set":   {&admin.SnapshotBarrierStatus{Set: other, Phase: "HELD"}, false, false},
		"no status":     {nil, false, false},
		"aborted":       {&admin.SnapshotBarrierStatus{Set: set, Phase: "ABORTED"}, true, true},
		"not aborted":   {&admin.SnapshotBarrierStatus{Set: set, Phase: "RELEASED"}, true, false},
		"abort, no end": {&admin.SnapshotBarrierStatus{Set: set, Phase: "HELD"}, true, false},
	} {
		if err := (snapshotFlags{set: set, abort: c.abort}).check(c.reply); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Wrong flags fail before a configuration is read.
func TestSnapshotCommandFlags(t *testing.T) {
	set := uuidN(0x51).String()
	hash := hex.EncodeToString(make([]byte, sha256.Size))
	for name, args := range map[string][]string{
		"no command":        {},
		"unknown":           {"cut", "--config", "/x"},
		"no config":         {"status", "--set", set},
		"no set":            {"status", "--config", "/x"},
		"positional":        {"status", "--config", "/x", "--set", set, "more"},
		"foreign flag":      {"status", "--config", "/x", "--set", set, "--abort"},
		"yes":               {"release", "--config", "/x", "--set", set, "--yes"},
		"preview of a set":  {"rollback-preview", "--config", "/x", "--set", set},
		"no ack":            {"hold-ack", "--config", "/x", "--set", set},
		"no allowlist":      {"barrier", "--config", "/x", "--set", set, "--closure", set, "--plan-sha256", hash, "--expected-authority-sha256", hash},
		"no authority":      {"barrier", "--config", "/x", "--set", set, "--closure", set, "--plan-sha256", hash, "--allowlist", "/x"},
		"a negative number": {"barrier", "--config", "/x", "--set", set, "--closure", set, "--plan-sha256", hash, "--expected-authority-sha256", hash, "--allowlist", "/x", "--gate-ms", "-1"},
	} {
		var out, stderr bytes.Buffer
		err := Run(t.Context(), append([]string{"snapshot"}, args...), &out, &stderr)
		if err == nil || strings.Contains(err.Error(), "no such file") || strings.Contains(err.Error(), "unknown command") || out.Len() != 0 {
			t.Errorf("%s: %v, output %q", name, err, out.String())
		}
	}
}
