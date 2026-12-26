package labrunner

import (
	"encoding/json"
	"testing"
)

// A checkpoint and digest can still be present when the rest of the
// controller's receipt no longer proves L07. Do not even invoke L08.
func TestSmokeOracleRechecksSavedReceipt(t *testing.T) {
	for name, edit := range map[string]func(*SmokeReceipt){
		"intact":            nil,
		"wrong step":        func(r *SmokeReceipt) { r.Step = "L08-0" },
		"other volume step": func(r *SmokeReceipt) { r.Step = "L07-1" },
		"protocol":          func(r *SmokeReceipt) { r.Protocol = "old" },
		"unfinished":        func(r *SmokeReceipt) { r.Terminal = false },
		"stale epoch":       func(r *SmokeReceipt) { r.Epoch++ },
		"mount":             func(r *SmokeReceipt) { r.NFS = nil },
		"check":             func(r *SmokeReceipt) { r.Checks = r.Checks[:1] },
		"empty object":      func(r *SmokeReceipt) { r.Evidence["sync-contract"] = json.RawMessage("{   }") },
		"no evidence":       func(r *SmokeReceipt) { delete(r.Evidence, "async-catchup") },
		"replica":           func(r *SmokeReceipt) { r.Replicas = r.Replicas[1:] },
		"behind":            func(r *SmokeReceipt) { r.Replicas[0].Applied-- },
		"digest":            func(r *SmokeReceipt) { r.OracleDigest = "short" },
		"budget":            func(r *SmokeReceipt) { r.IOBytes++ },
	} {
		t.Run(name, func(t *testing.T) {
			p, _, _ := liveFixture(t)
			prior := liveReceipt(t, p, "L07-0")
			if edit != nil {
				edit(&prior)
			}
			if err := WriteJSON(smokeOraclePath(p, prior.Volume), prior); err != nil {
				t.Fatal(err)
			}
			adapter := &fakeSmokeAdapter{receipt: liveReceipt(t, p, "L08-0")}
			_, err := RunSmokeStep(t.Context(), p, "L08-0", adapter)
			if edit == nil {
				if err != nil || len(adapter.calls) != 1 || adapter.calls[0].Checkpoint != prior.Checkpoint || adapter.calls[0].OracleDigest != prior.OracleDigest {
					t.Fatalf("intact oracle, calls %d, err %v", len(adapter.calls), err)
				}
			} else if err == nil || len(adapter.calls) != 0 {
				t.Fatalf("invalid oracle, calls %d, err %v", len(adapter.calls), err)
			}
		})
	}
}

func TestSmokeOracleRejectsWhitespaceOnlyEvidence(t *testing.T) {
	for _, raw := range []string{"{  }", "[ \n ]"} {
		if err := runWithReceipt(t, "L07-0", func(r *SmokeReceipt) { r.Evidence["sync-contract"] = json.RawMessage(raw) }); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}
