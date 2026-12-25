package labrunner

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

type countingExecutor struct{ calls int }

func (e *countingExecutor) Execute(context.Context, Plan, Step, string) error {
	e.calls++
	return errors.New("L10 refuses, and preservation is due")
}

// The clean L10 of the schedule as SmokeSteps makes it has failed. The runner is said to ask
// for preservation then: the step must be allowed once more.
func TestPreservationHasAnAttemptLeft(t *testing.T) {
	p, _, _ := liveFixture(t)
	at := -1
	for i, s := range p.Steps {
		if s.Phase == "cleanup" {
			at = i
			break
		}
	}
	j := &journal{dir: t.TempDir(), state: State{PlanHash: mustHash(p)}}
	for _, s := range p.Steps {
		j.state.Results = append(j.state.Results, Result{ID: s.ID, Phase: s.Phase, Status: "passed"})
	}
	p.EvidenceDir = filepath.Join(t.TempDir(), "evidence")
	e := &countingExecutor{}
	r := Runner{Executor: e, Now: time.Now}
	for range 2 {
		if err := r.step(t.Context(), p, j, at); err == nil {
			t.Fatal("it passed")
		}
	}
	if e.calls != 2 {
		t.Errorf("L10 went out %d times with max_attempts %d, so nobody asks for preservation", e.calls, p.Steps[at].MaxAttempts)
	}
}
