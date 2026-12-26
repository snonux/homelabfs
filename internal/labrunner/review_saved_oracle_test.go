package labrunner

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The controller writes both counters explicitly, including zero. A missing
// counter and contradictory terminal evidence cannot attest a successful L07.
func TestSavedOracleReviewIncompleteJSON(t *testing.T) {
	for name, change := range map[string][2]string{
		"missing byte count":   {`"io_bytes":0,`, ""},
		"null operation count": {`"operations":0`, `"operations":null`},
		"conflicting success":  {`"success":true`, `"success":false,"success":true`},
		"conflicting step":     {`"step":"L07-0"`, `"step":"L08-0","step":"L07-0"`},
	} {
		t.Run(name, func(t *testing.T) {
			p, _, _ := liveFixture(t)
			r := liveReceipt(t, p, "L07-0")
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			edited := strings.Replace(string(data), change[0], change[1], 1)
			if edited == string(data) || !json.Valid([]byte(edited)) {
				t.Fatal("fixture edit failed")
			}
			if err := WriteJSON(smokeOraclePath(p, r.Volume), json.RawMessage(edited)); err != nil {
				t.Fatal(err)
			}
			requireSavedOracleRefusal(t, p, "L08-0")
		})
	}
}

func requireSavedOracleRefusal(t *testing.T, p Plan, step string) {
	t.Helper()
	adapter := &fakeSmokeAdapter{receipt: liveReceipt(t, p, step)}
	if _, err := RunSmokeStep(t.Context(), p, step, adapter); err == nil || len(adapter.calls) != 0 {
		t.Fatalf("inspection calls %d, err %v", len(adapter.calls), err)
	}
}

// Use two actual L07 steps of one plan, on the same host and server.
func TestSavedOracleReviewSecondVolume(t *testing.T) {
	p := twoVolumes(t)
	p.Live.Volumes[1].NFSPort++
	prior := secondVolumeReviewReceipt(t, p, "L07-1")
	prior.Replicas[0], prior.Replicas[1] = prior.Replicas[1], prior.Replicas[0]
	for i := range prior.Replicas {
		prior.Replicas[i].Digest = ""
	}
	if _, err := RunSmokeStep(t.Context(), p, prior.Step, &fakeSmokeAdapter{receipt: prior}); err != nil {
		t.Fatal(err)
	}
	adapter := &fakeSmokeAdapter{receipt: secondVolumeReviewReceipt(t, p, "L08-1")}
	if _, err := RunSmokeStep(t.Context(), p, "L08-1", adapter); err != nil || len(adapter.calls) != 1 {
		t.Fatalf("second volume inspection calls %d, err %v", len(adapter.calls), err)
	}
	req := adapter.calls[0]
	if req.Volume != prior.Volume || req.Operation != "L08" || req.Step.ID != "L08-1" {
		t.Fatal("inspection request changed")
	}
	prior.Step = "L07-0"
	wrong, err := json.MarshalIndent(prior, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(smokeOraclePath(p, prior.Volume), append(wrong, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	requireSavedOracleRefusal(t, p, "L08-1")
}

func secondVolumeReviewReceipt(t *testing.T, p Plan, step string) SmokeReceipt {
	t.Helper()
	r := liveReceipt(t, p, step)
	volume := p.Live.Volumes[1]
	r.Guest, r.Mount, r.HostDir = volume.Guest, volume.GuestMount, volume.HostDir
	r.NFS.DaemonListen = "172.31.254.1:32050"
	for i, option := range r.NFS.SuperOptions {
		switch option {
		case "port=32049":
			r.NFS.SuperOptions[i] = "port=32050"
		case "mountport=32049":
			r.NFS.SuperOptions[i] = "mountport=32050"
		}
	}
	return r
}
