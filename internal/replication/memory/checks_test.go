package memory_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// TestTransferredPendingSlotStaysReserved is review round 1's case: after a
// PREPARED slot is handed off, a rival grant for that same slot must not get
// a second PREPARED_ACCEPT from this M.
func TestTransferredPendingSlotStaysReserved(t *testing.T) {
	for _, phase := range []memory.Phase{memory.PreparedAccepted, memory.ChoiceAccepted} {
		w := newWorld(t)
		r := recipient(t, w, options{transfer: &verifier{}})
		s := w.grant(grantOptions{})
		prepared, err := r.Prepare(s.prepare())
		if err != nil {
			t.Fatal(err)
		}
		if phase == memory.ChoiceAccepted {
			if _, err := r.Choose(s.commit(prepared.Ref)); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.Transfer(s.grantRef, launchC, []byte("handoff")); err != nil {
			t.Fatal(err)
		}
		seq := w.sequences[nodeA]
		rival := w.grant(grantOptions{})
		if _, err := r.Prepare(rival.prepare()); !errors.Is(err, memory.ErrTransferred) {
			t.Fatalf("phase %d: rival grant for a transferred slot: %v", phase, err)
		}
		if w.sequences[nodeA] != seq+1 { // +1: the rival grant frame itself
			t.Fatalf("phase %d: refused rival allocated an acceptance position", phase)
		}
		if u := r.Usage(); u.Used != (admission.Resources{}) {
			t.Fatalf("phase %d: refused rival charged credits %+v", phase, u)
		}
	}
}

func TestCoverageHolderMustBeAdmitted(t *testing.T) {
	w := newWorld(t)
	cov := &verifier{}
	r := recipient(t, w, options{coverage: cov})
	s := w.grant(grantOptions{})
	run(t, r, s, 1)
	outsider := record.Launch{Node: uuid(0xee), Incarnation: uuid(0xef)}
	if err := r.Release(s.grantRef, s.coverage(outsider)); !errors.Is(err, memory.ErrCoverage) || cov.calls != 0 {
		t.Fatalf("coverage on a non-admitted holder: %v (verifier calls %d)", err, cov.calls)
	}
}

func TestChoiceBindingChecks(t *testing.T) {
	for name, forge := range map[string]func(*slot, record.NormalRef) memory.Choice{
		"choice not after the fragment": func(s *slot, prepared record.NormalRef) memory.Choice {
			s.w.sequences[nodeO] = s.fragmentRef.Sequence - 1 // choice reuses the fragment's position
			return s.commit(prepared)
		},
		"durable same sequence, other frame": func(s *slot, prepared record.NormalRef) memory.Choice {
			c := s.commit(prepared)
			c.Durable.Last.SHA256[0] ^= 1
			return c
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			r := recipient(t, w, options{})
			s := w.grant(grantOptions{})
			prepared, err := r.Prepare(s.prepare())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Choose(forge(s, prepared.Ref)); !errors.Is(err, memory.ErrInvalid) {
				t.Fatalf("choose: %v", err)
			}
			if h, _ := r.Holding(s.grantRef); h.Phase != memory.PreparedAccepted {
				t.Fatalf("phase after refusal %v", h.Phase)
			}
		})
	}
}

func TestResultBindingChecks(t *testing.T) {
	for name, forge := range map[string]func(*slot, record.NormalRef) memory.Result{
		"result not after the choice": func(s *slot, accepted record.NormalRef) memory.Result {
			s.w.sequences[nodeO] = s.choiceRef.Sequence - 1 // result reuses the choice's position
			return s.resolve(1, accepted)
		},
		"selection omits the origin volume": func(s *slot, accepted record.NormalRef) memory.Result {
			return s.resolveWith(1, accepted, func(v *record.SlotSelection) { v.Volumes = []record.UUID{uuid(0x12)} })
		},
		"selection outcome differs from the choice": func(s *slot, accepted record.NormalRef) memory.Result {
			return s.resolveWith(1, accepted, func(v *record.SlotSelection) { v.Outcome = 2 })
		},
		"durable same sequence, other frame": func(s *slot, accepted record.NormalRef) memory.Result {
			in := s.resolve(1, accepted)
			in.Durable.Last.SHA256[0] ^= 1
			return in
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			r := recipient(t, w, options{})
			s := w.grant(grantOptions{})
			prepared, err := r.Prepare(s.prepare())
			if err != nil {
				t.Fatal(err)
			}
			accepted, err := r.Choose(s.commit(prepared.Ref))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Result(forge(s, accepted.Ref)); !errors.Is(err, memory.ErrInvalid) {
				t.Fatalf("result: %v", err)
			}
			if h, _ := r.Holding(s.grantRef); h.Phase != memory.ChoiceAccepted {
				t.Fatalf("phase after refusal %v", h.Phase)
			}
		})
	}
}

func TestResultBeforeChooseIsRefused(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	s := w.grant(grantOptions{})
	if _, err := r.Prepare(s.prepare()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Result(memory.Result{Grant: s.grantRef}); !errors.Is(err, memory.ErrState) {
		t.Fatalf("result before choice: %v", err)
	}
}

func TestCutsMustNameTheTrustedPredecessor(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	first := w.grant(grantOptions{})
	run(t, r, first, 1)
	stale := record.SelectedRef{Slot: first.grant.Slot, Certificate: fake(record.NormalSelectionKind)}
	s := w.grant(grantOptions{serial: 2, predecessor: ptr(first.selected()), cuts: []record.NormalCut{{Volume: first.grant.Origin.Volume, Selected: stale}}})
	if _, err := r.Prepare(s.prepare()); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("cut naming another certificate: %v", err)
	}
}
