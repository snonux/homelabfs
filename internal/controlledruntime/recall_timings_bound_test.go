package controlledruntime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/viewcontrol"
)

// fillingTimings is a timings source that returns as many full entries as
// the budget it is given allows, as viewcontrol's fitTimings does.
type fillingTimings struct{ budgets []int }

func (f *fillingTimings) Timings(_ context.Context, budget int) (viewcontrol.RecallTimings, error) {
	f.budgets = append(f.budgets, budget)
	entry := viewcontrol.RecallTiming{ID: strings.Repeat("r", 36), Seq: 1, Acks: []viewcontrol.RecallAckTiming{{Index: 0, SaveMicros: 765432, ArrivedMicros: 123456789, Probe: "PROBE", PublishedMicros: 123456794}}}
	out := viewcontrol.RecallTimings{Records: []viewcontrol.RecallTiming{}}
	for {
		next := out
		next.Records = append(append([]viewcontrol.RecallTiming{}, out.Records...), entry)
		next.OldestSeq = 1
		raw, err := json.Marshal(next)
		if err != nil || len(raw) > budget {
			return out, nil
		}
		out = next
	}
}

// TestAttachTimingsKeepsOutcomeBound pads an OBSERVE reply's other sections
// to sizes up to and past the outcome bound and requires the reply with its
// timings section to stay within lifecycleOutcomeBytes (task c45 review
// round 1, B1), the section to take the room left, and to be absent (not
// even read) when none is left; an outcome already over the bound without
// it is the existing oversized case and gains nothing.
func TestAttachTimingsKeepsOutcomeBound(t *testing.T) {
	for _, pad := range []int{1 << 10, 64 << 10, 120 << 10, lifecycleOutcomeBytes - 300, lifecycleOutcomeBytes} {
		source := &fillingTimings{}
		reply := struct {
			Status   string            `json:"status"`
			Evidence lifecycleEvidence `json:"evidence"`
		}{Status: "OBSERVED", Evidence: lifecycleEvidence{Publication: strings.Repeat("p", pad), Controller: controllerEvidence{timings: source}}}
		before, _ := json.Marshal(reply)
		attachTimings(t.Context(), &reply.Evidence, func() ([]byte, error) { return json.Marshal(reply) })
		raw, err := json.Marshal(reply)
		if err != nil {
			t.Fatal(err)
		}
		attached := reply.Evidence.Controller.Timings
		if len(raw) > max(lifecycleOutcomeBytes, len(before)) || (attached != nil && len(raw) > lifecycleOutcomeBytes) {
			t.Fatalf("pad %d: outcome %d bytes over %d", pad, len(raw), lifecycleOutcomeBytes)
		}
		if roomy := pad < 120<<10; roomy && (attached == nil || len(attached.Records) == 0 || lifecycleOutcomeBytes-len(raw) > 1<<10) {
			t.Fatalf("pad %d: timings %+v leave %d bytes", pad, attached, lifecycleOutcomeBytes-len(raw))
		}
		if pad >= lifecycleOutcomeBytes && (attached != nil || len(source.budgets) != 0) {
			t.Fatalf("pad %d: timings read with no room: %v", pad, source.budgets)
		}
	}
}
