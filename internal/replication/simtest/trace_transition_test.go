package simtest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/sim"
)

// eachClass runs fn once per seed and seeded boundary class.
func eachClass(t *testing.T, trigger transition.Trigger, fn func(*testing.T, *TransitionWorld)) {
	for _, class := range SeedClasses {
		for _, seed := range seeds {
			t.Run(fmt.Sprintf("%s/seed%d", class, seed), func(t *testing.T) { fn(t, NewTransition(New(t, seed), class, trigger)) })
		}
	}
}

// served requires the attempt to finish at SERVING with every R10 oracle
// part passing: concurrent history, one reservation, one activation, one
// opening of service, no repeated side effect, no lost history and at most
// maxRestarts controller restarts.
func served(t *testing.T, tw *TransitionWorld, s transition.Status, err error, maxRestarts int) {
	t.Helper()
	if err != nil || s.State != "SERVING" || tw.Ctrl.Result() != transition.Finished {
		t.Fatalf("attempt: %v %+v", err, s)
	}
	if v, ok := tw.SuccessorRead("after"); !ok || v.Objects == nil {
		t.Fatal("successor does not serve")
	}
	if tw.Reserves != 1 || tw.Activates != 1 || tw.Activated != 1 || tw.Servings != 1 || tw.Stops != 1 {
		t.Fatalf("reserves %d activations %d/%d servings %d stops %d", tw.Reserves, tw.Activates, tw.Activated, tw.Servings, tw.Stops)
	}
	if len(tw.Problems) != 0 {
		t.Fatalf("problems: %q", tw.Problems)
	}
	if got := tw.HistoryCheck(); len(got) != 0 {
		t.Fatalf("lost history: %q", got)
	}
	if tw.Restarts > maxRestarts || tw.Waits > TransitionBackoff.Retries*(tw.Restarts+1) {
		t.Fatalf("restarts %d waits %d", tw.Restarts, tw.Waits)
	}
	if r := tw.History.Check(); r.Verdict != sim.ConcurrentPass {
		t.Fatalf("oracle %s: %s\ncalls %+v\nreads %+v", r.Verdict, r.Reason, tw.History.Trace.Calls, tw.History.Trace.Reads)
	}
}

// TestTransitionSeededClassesServe runs every seeded class over the eight
// seeds without a crash, for both runnable triggers.
func TestTransitionSeededClassesServe(t *testing.T) {
	for _, trigger := range []transition.Trigger{transition.TriggerSequencer, transition.TriggerCold} {
		t.Run(fmt.Sprint(trigger), func(t *testing.T) {
			eachClass(t, trigger, func(t *testing.T, tw *TransitionWorld) {
				tw.Begin()
				tw.SuccessorRead("before")
				s, err := tw.Drive(2)
				served(t, tw, s, err, 0)
			})
		})
	}
}

var runnable = []transition.Trigger{transition.TriggerSequencer, transition.TriggerCold}

// atPoint builds the world of the i-th failpoint: the seeded class and the
// seed rotate with i, so every class and every seed meets many points.
func atPoint(t *testing.T, i int, trigger transition.Trigger) *TransitionWorld {
	return NewTransition(New(t, seeds[i%len(seeds)]), SeedClasses[i%len(SeedClasses)], trigger)
}

// TestTransitionCrashControllerAtEveryFailpoint is R10 for the controller:
// a crash at each of the 104 controller failpoints of SEQUENCER and COLD
// (control root crashed, unsynced bytes lost, new controller launch), then
// the same attempt resumes to SERVING with exactly one restart.
func TestTransitionCrashControllerAtEveryFailpoint(t *testing.T) {
	points := transition.ControllerPoints()
	if len(points) != 104 {
		t.Fatalf("%d controller failpoints, want 104", len(points))
	}
	for _, trigger := range runnable {
		for i, p := range points {
			t.Run(fmt.Sprintf("%d/%s", trigger, p), func(t *testing.T) {
				tw := atPoint(t, i, trigger)
				tw.Begin()
				tw.CrashAt = p
				s, err := tw.Drive(3)
				if tw.CrashAt != "" || tw.Restarts != 1 {
					t.Fatalf("failpoint %s not reached: restarts %d", p, tw.Restarts)
				}
				served(t, tw, s, err, 1)
			})
		}
	}
}

// TestTransitionCrashParticipantAtEveryFailpoint is R10 for participants:
// each instance of each per-participant step crashes after persisting its
// answer (reply lost) or after acknowledging it. The controller resends the
// identical request without a restart; the participant answers from its
// persisted state and applies nothing twice.
func TestTransitionCrashParticipantAtEveryFailpoint(t *testing.T) {
	points := ParticipantPoints()
	if len(points) != 76 {
		t.Fatalf("%d participant failpoints, want 76", len(points))
	}
	// S1 and C2 both run at "each node in each old S" (Takeover.md R10):
	// old S is Authority.Admitted, every node but the crashed A answers.
	if !slices.Equal(instances("S1")[1:], instances("C2")) || instances("S1")[0] != NodeA {
		t.Fatalf("S1 instances %v, want A plus %v", instances("S1"), instances("C2"))
	}
	for _, trigger := range runnable {
		for i, p := range points {
			t.Run(fmt.Sprintf("%d/%s", trigger, p), func(t *testing.T) {
				tw := atPoint(t, i, trigger)
				tw.Begin()
				tw.CrashPart = p
				s, err := tw.Drive(2)
				if tw.CrashPart != "" || tw.ParticipantCrashes != 1 {
					t.Fatalf("failpoint %s not reached", p)
				}
				served(t, tw, s, err, 0)
			})
		}
	}
}

// TestTransitionTornTailFailsClosed crashes the controller inside a record
// write at the first step of every phase (D1, C1, S1, L1, M1, I1, V1): the
// torn last record makes the
// log fail closed, the attempt does not continue, nothing new is activated
// or served, and the recorded history (gated reads at B) passes the oracle.
func TestTransitionTornTailFailsClosed(t *testing.T) {
	points := []string{"D1.after-intent", "C1.after-effect", "S1.after-complete", "L1.after-intent", "M1.after-effect", "I1.before-intent", "V1.after-intent"}
	for i, p := range points {
		t.Run(p, func(t *testing.T) {
			if !firstOfPhase(strings.Split(p, ".")[0]) {
				t.Fatalf("%s is not the first step of its phase", p)
			}
			tw := atPoint(t, i, transition.TriggerSequencer)
			tw.Begin()
			tw.TearAt = p
			s, err := tw.Drive(3)
			if !errors.Is(err, transition.ErrCorrupt) || s.State != "BLOCKED" || tw.Ctrl != nil {
				t.Fatalf("torn log: %v %+v", err, s)
			}
			activated := 0 // before I4 nothing is activated; after it, exactly the one activation
			if strings.HasPrefix(p, "V1") {
				activated = 1
			}
			if tw.Activates != activated || tw.Servings != 0 || len(tw.Problems) != 0 {
				t.Fatalf("activations %d servings %d problems %q", tw.Activates, tw.Servings, tw.Problems)
			}
			if _, ok := tw.SuccessorRead("blocked"); ok {
				t.Fatal("successor serves from a torn controller log")
			}
			if r := tw.History.Check(); r.Verdict != sim.ConcurrentPass {
				t.Fatalf("oracle %s: %s", r.Verdict, r.Reason)
			}
		})
	}
}

// firstOfPhase reports whether id is the first step of its phase in the
// SEQUENCER/COLD step list.
func firstOfPhase(id string) bool {
	for i, s := range transition.Steps {
		if s.ID == id {
			return i == 0 || transition.Steps[i-1].Phase() != s.Phase()
		}
	}
	return false
}

// TestTransitionPartnerTriggerHolds: until the controller implements RC02b
// (I6-I10) it holds PARTNER at WAITING(partner-steps): no reservation, no
// activation, B never serves.
func TestTransitionPartnerTriggerHolds(t *testing.T) {
	tw := NewTransition(New(t, 1), "pending", transition.TriggerPartner)
	tw.Begin()
	s, err := tw.Drive(2)
	if err != nil || s.WaitReason != "partner-steps" || tw.Reserves != 0 || tw.Activates != 0 || tw.Servings != 0 {
		t.Fatalf("%v %+v reserves %d activations %d", err, s, tw.Reserves, tw.Activates)
	}
	if _, ok := tw.SuccessorRead("held"); ok {
		t.Fatal("successor serves under a held PARTNER attempt")
	}
}

// TestTransitionNegatives: each injected defect must be caught by the
// oracle or by the R10 checks.
func TestTransitionNegatives(t *testing.T) {
	t.Run("lost-history", func(t *testing.T) {
		for _, class := range []string{"published", "replied"} {
			tw := NewTransition(New(t, 3), class, transition.TriggerSequencer)
			tw.Begin()
			s, err := tw.Drive(2)
			served(t, tw, s, err, 0)
			last := len(tw.History.Trace.Reads) - 1
			caught(t, tw.World, class+": committed last slot missing after transfer", func(tr *sim.ConcurrentTrace) {
				setContent(tr, last, tw.File(), content(tr.Reads[last].View, tw.File())[:6])
			})
		}
	})
	t.Run("assume-rollback", func(t *testing.T) {
		tw := NewTransition(New(t, 5), "result", transition.TriggerSequencer)
		tw.RePersist = true
		tw.Begin()
		tw.CrashPart = "M2.participant-after-persist/B"
		_, _ = tw.Drive(2)
		if !slices.ContainsFunc(tw.Problems, func(p string) bool { return strings.HasPrefix(p, "repeated side effect M2") }) {
			t.Fatalf("repeated side effect not flagged: %q", tw.Problems)
		}
	})
	t.Run("double-activation", func(t *testing.T) {
		tw := NewTransition(New(t, 8), "decline", transition.TriggerSequencer)
		tw.BlindActivate = true
		tw.Begin()
		tw.CrashAt = "I4.after-effect"
		s, _ := tw.Drive(3)
		// Exactly one blind resend: coordination refuses it (Activated
		// stays 1) and the check flags the second attempt.
		if tw.Activates != 2 || tw.Activated != 1 || !slices.ContainsFunc(tw.Problems, func(p string) bool { return strings.HasPrefix(p, "second activation attempted") }) {
			t.Fatalf("second activation not flagged: %+v activations %d/%d %q", s, tw.Activates, tw.Activated, tw.Problems)
		}
	})
	t.Run("serve-without-activation", func(t *testing.T) {
		tw := NewTransition(New(t, 13), "staged", transition.TriggerSequencer)
		tw.Begin()
		tw.openServing() // B's V1 effect before any I4 activation
		if !slices.ContainsFunc(tw.Problems, func(p string) bool { return strings.HasPrefix(p, "serving opened without") }) {
			t.Fatalf("serving without activation not flagged: %q", tw.Problems)
		}
	})
	t.Run("missing-answer-never-verifies", func(t *testing.T) {
		tw := NewTransition(New(t, 21), "pending", transition.TriggerSequencer)
		tw.Begin()
		b := tw.machines[NodeB].id
		r := transition.Request{Attempt: tw.Attempt, Header: tw.header(), Step: mustStep("D3"), Instance: &b}
		ev := participantEvidence(r.Step, NodeB, make([]byte, 32))
		if ok, err := (transitionDriver{tw}).Verify(t.Context(), r, ev); ok || err != nil {
			t.Fatalf("evidence without a persisted answer verified: %v %v", ok, err)
		}
	})
}
