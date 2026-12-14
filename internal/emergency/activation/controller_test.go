package activation

import (
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

func TestStepStoreNeverReplacesAnOutput(t *testing.T) {
	s := NewMemStepStore()
	tr := id(0x03)
	_, err := s.Load(t.Context(), tr)
	wantErr(t, err, ErrNoRecord)
	r := Record{Transition: tr, Launch: [][]byte{{1, 2}}}
	if err := s.Save(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	r.Closures = []Imports{{Transition: tr, Closure: id(0x99), Selection: []byte{3}}}
	if err := s.Save(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	other := r
	other.Launch = [][]byte{{9}}
	wantErr(t, s.Save(t.Context(), other), ErrStepConflict)
	other = r
	other.Closures = []Imports{{Transition: tr, Closure: id(0x98)}}
	wantErr(t, s.Save(t.Context(), other), ErrStepConflict)
	got, err := s.Load(t.Context(), tr)
	if err != nil || len(got.Launch) != 1 || got.Launch[0][1] != 2 || got.Closures[0].Closure != id(0x99) {
		t.Fatalf("stored record changed: %+v %v", got, err)
	}
}

// TestStepStoreKeepsOutputsAStaleSaveOmits (b25): a runner that loaded the
// record before another stored Closures saves a record without them. The
// stored Closures stay; a different Launch is still refused.
func TestStepStoreKeepsOutputsAStaleSaveOmits(t *testing.T) {
	s := NewMemStepStore()
	tr := id(0x03)
	full := Record{Transition: tr, Launch: [][]byte{{1, 2}},
		Closures: []Imports{{Transition: tr, Closure: id(0x99), Selection: []byte{3}}}}
	if err := s.Save(t.Context(), full); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(t.Context(), Record{Transition: tr, Launch: [][]byte{{1, 2}}}); err != nil {
		t.Fatalf("stale Launch-only save: %v", err)
	}
	if err := s.Save(t.Context(), Record{Transition: tr}); err != nil {
		t.Fatalf("stale empty save: %v", err)
	}
	wantErr(t, s.Save(t.Context(), Record{Transition: tr, Launch: [][]byte{{9}}}), ErrStepConflict)
	got, err := s.Load(t.Context(), tr)
	if err != nil || len(got.Launch) != 1 || len(got.Closures) != 1 || got.Closures[0].Closure != id(0x99) {
		t.Fatalf("stored record lost an output: %+v %v", got, err)
	}
}

func TestNewRefusesIncompleteConfig(t *testing.T) {
	w := newWorld(t)
	for name, mut := range map[string]func(*Config){
		"registry":  func(c *Config) { c.Registry = nil },
		"steps":     func(c *Config) { c.Steps = nil },
		"exclusion": func(c *Config) { c.Exclusion = nil },
		"local":     func(c *Config) { c.Local = nil },
		"identity":  func(c *Config) { c.RegistryID = em.UUID{} },
	} {
		cfg := w.config()
		mut(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: incomplete config accepted", name)
		}
	}
}

func TestPhaseOf(t *testing.T) {
	want := map[em.Phase]Phase{em.PhaseEnrolled: PhaseNone, em.PhaseIntent: PhasePlanned,
		em.PhaseExcluding: PhaseExcluding, em.PhaseSelecting: PhaseSelecting, em.PhaseLocalDurable: PhaseLocalDurable,
		em.PhaseActivating: PhaseActivating, em.PhaseEmergencyActive: PhaseEmergencyActive,
		em.PhaseExitIntent: PhaseNone, em.PhaseGated: PhaseNone}
	for p, w := range want {
		if got := PhaseOf(p); got != w {
			t.Errorf("PhaseOf(%d) = %s, want %s", p, got, w)
		}
	}
	if PhaseEmergencyActive.String() != "EMERGENCY_ACTIVE" {
		t.Fatal(PhaseEmergencyActive.String())
	}
}

// TestStatusFollowsTheAttempt checks Status through the phases of one run.
func TestStatusFollowsTheAttempt(t *testing.T) {
	w := newWorld(t)
	req, plan := w.request()
	c := w.controller()
	if _, err := c.Status(t.Context(), plan.Transition); err == nil {
		t.Fatal("status of an attempt that has not started")
	}
	if _, err := c.Start(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	for want := PhasePlanned; ; want++ {
		got, err := c.Status(t.Context(), plan.Transition)
		if err != nil || got != want {
			t.Fatalf("status %s %v, want %s", got, err, want)
		}
		if got == PhaseEmergencyActive {
			break
		}
		if err := c.Step(t.Context(), plan.Transition); err != nil {
			t.Fatal(err)
		}
	}
}
