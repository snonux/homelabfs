package viewcontrol

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Timings section bounds, the test-only notes of c45 review round 2
// (task g45).

// keptSizes returns, for every n, what fitTimings charges for keeping the
// newest n entries of all: the wrapper at its largest Omitted and
// OldestSeq, every entry, and one comma between neighbouring entries.
func keptSizes(t *testing.T, all []RecallTiming) []int {
	t.Helper()
	wrapper, err := json.Marshal(RecallTimings{Omitted: len(all), OldestSeq: ^uint64(0), Records: []RecallTiming{}})
	must(t, err)
	sizes := []int{len(wrapper)}
	for i := len(all) - 1; i >= 0; i-- {
		raw, err := json.Marshal(all[i])
		must(t, err)
		next := sizes[len(sizes)-1] + len(raw)
		if len(sizes) > 1 {
			next++ // the comma
		}
		sizes = append(sizes, next)
	}
	return sizes
}

// TestFitTimingsBudgetSweep sweeps every budget from 0 to 20 KiB over a
// full three-domain ring: the encoded section always fits the budget, and
// the next older entry would not have fitted. Each exact threshold keeps
// one more entry than one byte below it, which pins both the wrapper size
// and the per-entry comma. A budget below the empty section's encoding is
// refused by Timings (NoSpace), never answered with an oversized section.
func TestFitTimingsBudgetSweep(t *testing.T) {
	c := &Controller{history: *fullRing(3)}
	all := c.history.copyTimings()
	kept := keptSizes(t, all)
	empty, err := json.Marshal(fitTimings(all, 0))
	must(t, err)
	for budget := 0; budget <= 20<<10; budget++ {
		got := fitTimings(all, budget)
		raw, err := json.Marshal(got)
		must(t, err)
		n := len(got.Records)
		if budget < len(empty)+2 || (n > 0 && budget == kept[n]) {
			section, err := c.Timings(t.Context(), budget)
			if budget < len(empty) {
				if !errors.Is(err, fsapi.NoSpace) || n != 0 {
					t.Fatalf("budget %d below the empty section (%d bytes): %v, %d entries", budget, len(empty), err, n)
				}
				continue
			}
			must(t, err)
			if len(section.Records) != n || section.Omitted != got.Omitted {
				t.Fatalf("budget %d: Timings %d entries, fitTimings %d", budget, len(section.Records), n)
			}
		}
		if len(raw) > budget {
			t.Fatalf("budget %d: encoded %d bytes", budget, len(raw))
		}
		if got.Omitted != len(all)-n {
			t.Fatalf("budget %d: omitted %d with %d entries", budget, got.Omitted, n)
		}
		if n < len(all) && kept[n+1] <= budget {
			t.Fatalf("budget %d: %d entries, but %d would fit (%d bytes)", budget, n, n+1, kept[n+1])
		}
		if n > 0 && kept[n] > budget {
			t.Fatalf("budget %d: %d entries charge %d bytes", budget, n, kept[n])
		}
	}
	for n := 1; kept[n] <= 20<<10; n++ {
		if got := len(fitTimings(all, kept[n]).Records); got != n {
			t.Fatalf("threshold %d: %d entries, want %d", kept[n], got, n)
		}
		if got := len(fitTimings(all, kept[n]-1).Records); got != n-1 {
			t.Fatalf("threshold %d - 1: %d entries, want %d", kept[n], got, n-1)
		}
	}
}

// TestTimingsCapsLargeBudget asks a controller with a full three-domain ring
// for 1 MiB: the section is capped at RecallTimingBytes, which the whole
// ring (about 500 KB) exceeds.
func TestTimingsCapsLargeBudget(t *testing.T) {
	c := &Controller{history: *fullRing(3)}
	all := c.history.copyTimings()
	whole, err := json.Marshal(all)
	must(t, err)
	if len(whole) <= RecallTimingBytes || len(whole) > 1<<20 {
		t.Fatalf("the full ring encodes to %d bytes; the test needs more than %d and at most 1 MiB", len(whole), RecallTimingBytes)
	}
	got, err := c.Timings(t.Context(), 1<<20)
	must(t, err)
	raw, err := json.Marshal(got)
	must(t, err)
	want := fitTimings(all, RecallTimingBytes)
	if len(raw) > RecallTimingBytes || len(got.Records) != len(want.Records) || got.Omitted != want.Omitted || len(got.Records) == len(all) {
		t.Fatalf("1 MiB budget: %d bytes, %d entries, omitted %d; want at most %d bytes, %d entries", len(raw), len(got.Records), got.Omitted, RecallTimingBytes, len(want.Records))
	}
}

// TestPhaseClearsPendingSave: the advance save pending when a phase is
// entered is recorded on that phase only; the next phase entered without a
// save of its own records none.
func TestPhaseClearsPendingSave(t *testing.T) {
	var h recallHistory
	start := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
	h.begin(&recallState{ID: "r", Phase: "RECALL", Events: map[string]json.RawMessage{}}, recallTrigger{Kind: TriggerRelease}, start, 0)
	h.save = phaseSave{took: 5 * time.Millisecond, timing: saveTiming{bytes: 42}}
	h.issue = 3 * time.Millisecond
	h.phase("r", "STOPPED", false, start.Add(time.Second))
	if h.save != (phaseSave{}) || h.issue != 0 {
		t.Fatalf("after phase: pending save %+v, issue %v", h.save, h.issue)
	}
	h.phase("r", "INSTALLED_DRAIN", false, start.Add(2*time.Second))
	got := h.copyTimings()[0].Phases
	if len(got) != 2 || got[0].SaveMicros != 5000 || got[0].SaveBytes != 42 || got[1] != (RecallPhaseTiming{Index: 2}) {
		t.Fatalf("phase timings %+v", got)
	}
}
