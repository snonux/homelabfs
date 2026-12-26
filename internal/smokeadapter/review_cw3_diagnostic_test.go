package smokeadapter

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// A sibling volume may share the whole ID prefix and be mounted or already
// removed. Neither result describes the failed volume.
func TestReviewCw3VolumeBoundary(t *testing.T) {
	m := fakeMachinesWithAgent(t)
	v := m.req.Volume
	m.recordOf(t, v+"0", "create-1.mount", itDid)
	m.recordOf(t, v+"0", "L10-1.remove", itDid)
	m.recordOf(t, v, "create-0.volume-init", endIs(`"exit": 0`, `"exit": 10`))
	m.recordOf(t, v, "L10-0.unmount", itDid)
	m.preserves(t)
	before := len(m.calls(t))
	r, err := m.step(t, "L10")
	if err != nil || !r.Terminal || r.Success || len(m.calls(t)) != before ||
		r.NoResidue || r.VolumeDeleted || r.ClientsStopped || r.PreservedFailedData ||
		len(r.RetainedVolumes) != 0 || slices.Contains(r.Checks, "normal-unpublish") {
		t.Fatalf("L10: %+v, %v", r, err)
	}
	var actual map[string]any
	must(t, json.Unmarshal(r.Evidence["normal-unpublish"], &actual))
	want := map[string]any{m.req.Plan.Live.Volumes[0].Guest: map[string]any{
		"mount": "unknown", "daemon": "unknown",
		"recorded": map[string]any{
			"volume-init": map[string]any{"failed": float64(1)},
			"serve":       map[string]any{},
			"mount":       map[string]any{},
		},
	}}
	if !reflect.DeepEqual(actual, want) {
		t.Fatalf("reported evidence %v, want %v", actual, want)
	}
}

// A sent removal has priority even when a mount succeeded but the
// controller record is absent. A later unsent attempt cannot cancel it.
func TestReviewCw3RemovalBeforeDiagnosis(t *testing.T) {
	m := fakeMachinesWithAgent(t)
	m.recordOf(t, m.req.Volume, "create-0.mount", itDid)
	m.recordOf(t, m.req.Volume, "L10-0.remove", endIs(`"exit": 0`, `"exit": 10`))
	m.recordOf(t, m.req.Volume, "L10-0.remove.2", itDidNot)
	m.preserves(t)
	before := len(m.calls(t))
	r, err := m.step(t, "L10")
	if err != nil || !r.Terminal || r.Success || len(m.calls(t)) != before ||
		!strings.Contains(r.Message, "a removal") || len(r.Evidence["normal-unpublish"]) != 0 ||
		r.PreservedFailedData || r.VolumeDeleted || r.NoResidue || len(r.RetainedVolumes) != 0 {
		t.Fatalf("L10: %+v, %v", r, err)
	}
}
