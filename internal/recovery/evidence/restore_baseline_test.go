package evidence

import (
	"encoding/hex"
	"testing"
)

func baseline() Baseline {
	return Baseline{Artifact: "set-digest", Checkpoint: [32]byte{0x0c}, ExcludedSlots: 2, Validated: true}
}

func restoreChoice(t *testing.T, in Input) (string, string, string, bool) {
	t.Helper()
	v, _ := decode(t, in)
	for _, c := range v.Choices {
		if c.Action == "RESTORE_BASELINE" {
			return *c.Artifact, *c.Checkpoint, *c.ExcludedSlots, true
		}
	}
	return "", "", "", false
}

// SN10: RESTORE_BASELINE carries the set digest, the set's checkpoint and
// the exact excluded slot count, is offered on a report that is not
// BLOCKED, and only when the validator accepted the set and every launch
// has a positive exclusion route (no serving launch remains).
func TestRestoreBaselineOfferedOnlyUnderBothConditions(t *testing.T) {
	in := blockedW()
	in.Blocked = false
	in.Baselines = []Baseline{baseline()}
	artifact, checkpoint, slots, ok := restoreChoice(t, in)
	want := baseline().Checkpoint
	if !ok || artifact != "set-digest" || checkpoint != hex.EncodeToString(want[:]) || slots != "2" {
		t.Fatalf("offer %q %q %q %v", artifact, checkpoint, slots, ok)
	}
	negatives := map[string]func(*Input){
		"not validated":    func(in *Input) { in.Baselines[0].Validated = false },
		"exclusion none":   func(in *Input) { in.Exclusions[2].Route = RouteNone },
		"exclusion absent": func(in *Input) { in.Exclusions = in.Exclusions[:3] },
		"no exclusions":    func(in *Input) { in.Exclusions, in.Origins = nil, nil },
	}
	for name, mutate := range negatives {
		t.Run(name, func(t *testing.T) {
			in := blockedW()
			in.Baselines = []Baseline{baseline()}
			mutate(&in)
			if _, _, _, ok := restoreChoice(t, in); ok {
				t.Fatal("RESTORE_BASELINE offered without its preconditions")
			}
		})
	}
}
