package activation

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// TestE01GuardChangeInsideExcludingStep (review round 1, BLOCKING 1): the
// broker guard changes between the evidence check and the CAS of one
// EXCLUDING step. The SELECTING record must never be published under a
// guard other than the one its LaunchEvidence is bound to.
func TestE01GuardChangeInsideExcludingStep(t *testing.T) {
	w := newWorld(t)
	c, _, plan := toExcluding(t, w)
	w.guards.seq = []registry.Guard{{Revision: 3, SHA256: hash(0x9a)}, {Revision: 4, SHA256: hash(0x9b)}}
	before := w.state()
	wantErr(t, c.Step(t.Context(), plan.Transition), ErrExclusion)
	wantUnchanged(t, before, w.state())
}

// TestE01GuardChangeAfterSelectingWaits (review round 1, NON-BLOCKING 2;
// decided in Emergency.md "EM12 activation controller"): guard coverage
// must continue. A guard change in SELECTING, LOCAL_DURABLE or ACTIVATING
// leaves the attempt waiting; it never activates on evidence bound to an
// older guard.
func TestE01GuardChangeAfterSelectingWaits(t *testing.T) {
	for _, phase := range []em.Phase{em.PhaseSelecting, em.PhaseLocalDurable, em.PhaseActivating} {
		t.Run(fmt.Sprint(PhaseOf(phase)), func(t *testing.T) {
			w := newWorld(t)
			c, _, plan := toExcluding(t, w)
			for {
				ctl, _ := w.current()
				if ctl.Phase == phase {
					break
				}
				if err := c.Step(t.Context(), plan.Transition); err != nil {
					t.Fatal(err)
				}
			}
			w.guards.g = registry.Guard{Revision: 4, SHA256: hash(0x9b)}
			before := w.state()
			wantErr(t, w.controller().Run(t.Context(), plan.Transition), ErrExclusion)
			wantUnchanged(t, before, w.state())
		})
	}
}

// TestE01EquivalentNeedsVerifiedExclusion (review round 1, NON-BLOCKING 1,
// select.go old launches joining Excluded): 66 has no sealed report, only an
// equivalent with a proven frontier. Selection accepts it only with 66
// positively excluded, which the verified LaunchEvidence supplies.
func TestE01EquivalentNeedsVerifiedExclusion(t *testing.T) {
	w := newWorld(t)
	in := survey()
	in.Reports = in.Reports[:1]
	in.Equivalents = []selection.Equivalent{{Missing: origin6, IssuedThrough: 2, Proof: selection.FrontierSealedLedger,
		Sources: []record.SourceCoverage{in.Sources[1]}}}
	w.survey.in[id(0x99)] = in
	req, _ := w.request()
	if _, err := w.controller().Apply(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if c, _ := w.current(); c.Phase != em.PhaseEmergencyActive {
		t.Fatalf("phase %d", c.Phase)
	}
}

// TestE01StoredEvidenceIsVerifiedAgain (review round 1, NON-BLOCKING 1,
// exclusion.go re-verification): a resumed attempt never trusts its own
// stored LaunchEvidence without the verifier.
func TestE01StoredEvidenceIsVerifiedAgain(t *testing.T) {
	w := newWorld(t)
	c, req, plan := toExcluding(t, w)
	bad := w.evidence(req.Plan, false, nil, func(e *em.LaunchEvidence) { e.Attestation.SHA256 = hash(0x54) })
	if err := w.steps.Save(t.Context(), Record{Transition: plan.Transition, Launch: [][]byte{bad}}); err != nil {
		t.Fatal(err)
	}
	before := w.state()
	wantErr(t, c.Step(t.Context(), plan.Transition), ErrExclusion)
	wantUnchanged(t, before, w.state())
}

// seqExclusion returns a new, attested LaunchEvidence on every call, as a
// broker that re-attests would.
type seqExclusion struct {
	mu    sync.Mutex
	w     *world
	plan  []byte
	calls int
	made  [][]byte
}

func (s *seqExclusion) Evidence(_ context.Context, _ em.Plan, _ em.ObjectRef, _ em.NodeLaunch) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.calls
	s.calls++
	b := s.w.evidence(s.plan, true, oldLaunches(), func(e *em.LaunchEvidence) {
		e.Attestation.SHA256 = sha256.Sum256(fmt.Appendf(nil, "attestation %d", n))
	})
	s.made = append(s.made, b)
	return b, nil
}

// TestE01StoredEvidenceSurvivesCrash (review round 1, NON-BLOCKING 1,
// exclusion.go step store save): the process dies after the evidence is
// stored and before the registry write. The resumed attempt cites the
// stored evidence, not a fresh attestation.
func TestE01StoredEvidenceSurvivesCrash(t *testing.T) {
	w := newWorld(t)
	_, req, plan := toExcluding(t, w)
	ex := &seqExclusion{w: w, plan: req.Plan}
	clock := &crashClock{n: 2}
	reg, err := registry.Open(t.Context(), w.registryConfig(crashStore{w.host, clock}, crashStore{w.audit, clock}))
	if err != nil {
		t.Fatal(err)
	}
	cfg := w.config()
	cfg.Registry, cfg.Objects, cfg.Exclusion = reg, crashStore{w.host, clock}, ex
	cfg.Steps = crashSteps{w.steps, clock}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, c.Step(t.Context(), plan.Transition), errCrash)
	if w.reg, err = registry.Open(t.Context(), w.registryConfig(w.host, w.audit)); err != nil {
		t.Fatal(err)
	}
	cfg = w.config()
	cfg.Exclusion = ex
	if c, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	if err := c.Step(t.Context(), plan.Transition); err != nil {
		t.Fatal(err)
	}
	ctl, _ := w.current()
	first := mustRef(t, ex.made[0])
	for _, e := range ctl.Evidence {
		if e.Kind == em.KindLaunchEvidence && e != first {
			t.Fatalf("SELECTING cites evidence %x, not the stored first attestation %x", e.SHA256[:4], first.SHA256[:4])
		}
	}
}

// TestE01ConcurrentRuns (review round 1, NON-BLOCKING 4): two processes
// resume one attempt at once. The registry serializes them; each call ends
// done or with a registry conflict, and the attempt ends active exactly
// once at revision 7.
func TestE01ConcurrentRuns(t *testing.T) {
	w := newWorld(t)
	req, plan := w.request()
	if _, err := w.controller().Start(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = w.controller().Run(t.Context(), plan.Transition)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil && !errors.Is(err, registry.ErrConflict) {
			t.Fatalf("concurrent run: %v", err)
		}
	}
	if err := w.controller().Run(t.Context(), plan.Transition); err != nil {
		t.Fatal(err)
	}
	if c, _ := w.current(); c.Phase != em.PhaseEmergencyActive || c.Revision != 7 {
		t.Fatalf("phase %d revision %d", c.Phase, c.Revision)
	}
	if w.policy.installs != 1 || len(w.local.syncs) != 1 || len(w.activator.activated) != 1 {
		t.Fatalf("installs %d syncs %d activations %d", w.policy.installs, len(w.local.syncs), len(w.activator.activated))
	}
}

// staleSteps returns a step record loaded before another runner finished
// the attempt: its first Load reads the store, then lets run complete the
// attempt, then hands back the now stale record.
type staleSteps struct {
	StepStore
	run func()
	// done is not synchronised: only the stale runner's goroutine calls Load.
	done bool
}

func (s *staleSteps) Load(ctx context.Context, tr em.UUID) (Record, error) {
	r, err := s.StepStore.Load(ctx, tr)
	if !s.done {
		s.done = true
		s.run()
	}
	return r, err
}

// TestE01StaleRunnerSavesAfterSelections (b25) is the interleaving that
// made TestE01ConcurrentRuns flaky: a runner in its EXCLUDING step loads
// the empty step record, another runner then stores Launch and Closures
// and finishes the attempt, and the stale runner saves its Launch-only
// record. That save keeps the stored Closures; the stale runner ends with
// a registry conflict, never with ErrStepConflict.
func TestE01StaleRunnerSavesAfterSelections(t *testing.T) {
	w := newWorld(t)
	req, plan := w.request()
	if _, err := w.controller().Start(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	steps := &staleSteps{StepStore: w.steps, run: func() {
		if err := w.controller().Run(t.Context(), plan.Transition); err != nil {
			t.Errorf("other runner: %v", err)
		}
	}}
	cfg := w.config()
	cfg.Steps = steps
	stale, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, stale.Run(t.Context(), plan.Transition), registry.ErrConflict)
	if c, _ := w.current(); c.Phase != em.PhaseEmergencyActive || c.Revision != 7 {
		t.Fatalf("phase %d revision %d", c.Phase, c.Revision)
	}
	if r, err := w.steps.Load(t.Context(), plan.Transition); err != nil || len(r.Launch) != 1 || len(r.Closures) != 1 {
		t.Fatalf("stored record lost an output: %+v %v", r, err)
	}
}
