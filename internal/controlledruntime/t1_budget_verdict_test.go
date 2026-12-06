//go:build linux || freebsd

package controlledruntime

import (
	"strings"
	"testing"
	"time"
)

// TestT1BudgetVerdictByBuild pins t1BudgetVerdict's rule (task eu4): the
// modelled checks (admission alarm, modelled total) fail in every mode; the
// measured total (modelled plus host work) fails in plain go test and under
// -race with HFS_RACE_FULL set, and is only noted, never asserted, in a
// race-sized build.
func TestT1BudgetVerdictByBuild(t *testing.T) {
	stats := func(admission, total, host time.Duration) t1Stats {
		return t1Stats{stage: map[string]time.Duration{"admission": admission}, total: total, host: host, measured: total + host}
	}
	inBudget := stats(2*time.Second, 22*time.Second, 2*time.Minute)
	measuredOver := stats(2*time.Second, 22*time.Second, 5*time.Minute)
	modelledOver := stats(2*time.Second, t1RequestBudget+time.Second, 0)
	admissionOver := stats(t1AdmissionAlarm+time.Second, 3*time.Minute, 0)
	// Pin raceSizedFor itself (task vu4): the modes below take its verdicts
	// as given, so a raceSizedFor that ignored HFS_RACE_FULL (full) or the
	// build (race) would otherwise still pass.
	for _, c := range []struct {
		race bool
		full string
		want bool
	}{{false, "", false}, {true, "", true}, {true, "1", false}} {
		if got := raceSizedFor(c.race, c.full); got != c.want {
			t.Errorf("raceSizedFor(%v, %q) = %v, want %v", c.race, c.full, got, c.want)
		}
	}
	modes := []struct {
		name string
		race bool // raceSizedFor's verdict for the mode
	}{
		{"plain", raceSizedFor(false, "")},
		{"race", raceSizedFor(true, "")},
		{"race with HFS_RACE_FULL", raceSizedFor(true, "1")},
	}
	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			if problem, note := t1BudgetVerdict(inBudget, mode.race); problem != "" || note != "" {
				t.Errorf("in budget: problem %q, note %q; want neither", problem, note)
			}
			for name, s := range map[string]t1Stats{"modelled total": modelledOver, "admission": admissionOver} {
				if problem, _ := t1BudgetVerdict(s, mode.race); problem == "" {
					t.Errorf("%s over budget passed", name)
				}
			}
			problem, note := t1BudgetVerdict(measuredOver, mode.race)
			if !mode.race {
				if problem == "" || note != "" {
					t.Errorf("measured over budget: problem %q, note %q; want a problem and no note", problem, note)
				}
				return
			}
			if problem != "" || !strings.Contains(note, "race build: measured") || !strings.Contains(note, "not asserted") {
				t.Errorf("race build, measured over budget: problem %q, note %q; want no problem and a race-build note", problem, note)
			}
		})
	}
}
