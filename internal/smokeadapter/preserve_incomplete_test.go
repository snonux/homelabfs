package smokeadapter

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// Even with a recorded successful mount, losing the controller record
// leaves L10 without authority to unpublish or claim that nothing exists.
func TestPreserveIncompleteCreateOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, fault, serve, mount string
	}{
		{"before mount", "dies", "failed", ""},
		{"failed mount", "mount-fails", "done", "failed"},
		{"lost record", "", "done", "done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fakeMachinesWithAgent(t)
			if tc.fault == "" {
				m.mustCreate(t)
				must(t, os.Rename(madePath(m.req), madePath(m.req)+".lost"))
			} else {
				m.file(t, tc.fault, "")
				if r, err := m.step(t, "create"); err != nil || r.Success {
					t.Fatalf("create: %q, %v", r.Message, err)
				}
			}
			m.preserves(t)
			before := len(m.calls(t))
			r, err := m.step(t, "L10")
			if err != nil || r.Success || !r.Terminal || !strings.Contains(r.Message, "create did not end") ||
				len(m.calls(t)) != before || r.NFS != nil || r.ClientsStopped || r.PreservedFailedData ||
				r.VolumeDeleted || r.NoResidue || len(r.RetainedVolumes) != 0 || slices.Contains(r.Checks, "normal-unpublish") {
				t.Fatalf("L10: %+v, %v", r, err)
			}
			checkIncompleteCreate(t, r.Evidence["normal-unpublish"], m.req.Plan.Live.Volumes[0].Guest, tc.serve, tc.mount)
		})
	}
}

func checkIncompleteCreate(t *testing.T, raw []byte, guest, serve, mount string) {
	t.Helper()
	var seen map[string]struct {
		Mount    string
		Daemon   string
		Recorded map[string]map[string]int
	}
	must(t, json.Unmarshal(raw, &seen))
	got := seen[guest]
	if got.Mount != "unknown" || got.Daemon != "unknown" || len(got.Recorded) != 3 {
		t.Fatalf("incomplete create evidence: %s", raw)
	}
	for command, outcome := range map[string]string{"volume-init": "done", "serve": serve, "mount": mount} {
		want := map[string]int{}
		if outcome != "" {
			want[outcome] = 1
		}
		counts, ok := got.Recorded[command]
		if !ok || counts == nil || !maps.Equal(counts, want) {
			t.Errorf("%s outcomes %v, want %v", command, counts, want)
		}
	}
}

func TestPreserveIncompleteCreateOpenEnd(t *testing.T) {
	m := fakeMachinesWithAgent(t)
	m.recordOf(t, m.req.Volume, "create-0.volume-init", itDid)
	m.recordOf(t, m.req.Volume, "create-0.mount", "")
	m.preserves(t)
	n := len(m.calls(t))
	if r, err := m.step(t, "L10"); !isUncertain(err) || r.Terminal || len(r.Evidence) != 0 || len(m.calls(t)) != n {
		t.Fatalf("L10: %+v, %v", r, err)
	}
}

// An invalid controller record cannot tell L10 anything about the guest.
// The summary must include every attempt and stay within the three commands.
func TestPreserveIncompleteCreateRetries(t *testing.T) {
	m := fakeMachinesWithAgent(t)
	m.recordOf(t, m.req.Volume, "create-0.mount", itDidNot)
	m.recordOf(t, m.req.Volume, "create-0.mount.2", endIs(`"busy": false`, `"busy": true`))
	m.recordOf(t, m.req.Volume, "create-0.mount.3", itDid)
	m.recordOf(t, m.req.Volume, "create-0.config", itDid)
	m.stateFile(t, "smoke-made."+m.req.Volume+".json", `{"volume":"foreign"}`)
	m.preserves(t)
	n := len(m.calls(t))
	r, err := m.step(t, "L10")
	if err != nil || r.Success || !r.Terminal || len(m.calls(t)) != n || len(r.RetainedVolumes) != 0 {
		t.Fatalf("L10: %+v, %v", r, err)
	}
	var seen map[string]struct {
		Recorded map[string]map[string]int
	}
	must(t, json.Unmarshal(r.Evidence["normal-unpublish"], &seen))
	counts := seen[m.req.Plan.Live.Volumes[0].Guest].Recorded
	if len(counts) != 3 || !maps.Equal(counts["mount"], map[string]int{"not_sent": 1, "busy": 1, "done": 1}) {
		t.Fatalf("recorded outcomes: %v", counts)
	}
}
