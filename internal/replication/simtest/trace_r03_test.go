package simtest

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
)

// R03 (SN03; Simulation.md "R03: synchronous partner restarts while the
// owner stays healthy"). B crashes (RAM lost, disk intact) and restarts as a
// new incarnation while A stays continuous; the RC02b PARTNER attempt (SN04)
// backfills B' = C and A serves again. Implemented: the head-slot classes
// none (the head is published: seeded classes published and replied) and
// w-head (an unpublished W head: staged, decline, pending, result), each
// with rotation. The owner-* classes, the B' = B variant and the
// three-primary cell are owed (see the spec section).

// r03Class names the R03 head-slot class of a seeded boundary class.
func r03Class(seeded string) string {
	if slices.Contains(unpublishedClasses, seeded) {
		return "w-head"
	}
	return "none"
}

// TestR03PartnerRestartBackfill runs steps 1-7 for every seeded class in
// every rotation: B's node restarts RECOVERING with no role, W slots keep
// completing only without an unpublished head, A is not ready before the
// RC02b backfill (I10 at A and B'), and the attempt serves with the head
// published once and nothing lost.
func TestR03PartnerRestartBackfill(t *testing.T) {
	t.Parallel()
	for _, seeded := range SeedClasses {
		t.Run(r03Class(seeded)+"/"+seeded, func(t *testing.T) {
			eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
				tw := NewTransition(NewRotated(t, seed, rot), seeded, transition.TriggerPartner)
				linearizable(t, tw.World) // step 1: the prefix
				r03RestartB(t, tw)
				r03WhileLost(t, tw, seeded)
				tw.Begin()
				r03NotReadyBeforeBackfill(t, tw)
				s, err := tw.Drive(2)
				served(t, tw, s, err, 1)
				if got := tw.A.publishedTimes(tw.Last.ID); got > 1 {
					t.Fatalf("head published %d times", got)
				}
				if seeded == "replied" {
					caught(t, tw.World, "acknowledged-head-lost", func(tr *sim.ConcurrentTrace) {
						last := len(tr.Reads) - 1
						setContent(tr, last, tw.File(), content(tr.Reads[last].View, tw.File())[:6])
					})
				}
			})
		})
	}
}

// r03RestartB is step 2: B restarts as a new incarnation. It holds no
// memory role (the installed authority names the old launch) and its node,
// as an origin, answers reads as RECOVERING.
func r03RestartB(t *testing.T, tw *TransitionWorld) {
	t.Helper()
	old := tw.Launch(NodeB)
	tw.Restart(NodeB)
	if tw.Launch(NodeB) == old || !errors.Is(tw.B.RoleErr, memory.ErrRole) {
		t.Fatalf("new B incarnation: launch %v (old %v) role %v", tw.Launch(NodeB), old, tw.B.RoleErr)
	}
	tw.unavailable(NodeB, "b-recovering", "RECOVERING")
}

// r03WhileLost is step 3: a W slot from another origin completes while B is
// lost when the head is published (class none), and waits behind the hole
// of an unpublished head (w-head); reads at A succeed either way.
func r03WhileLost(t *testing.T, tw *TransitionWorld, seeded string) {
	t.Helper()
	n := tw.originsFor()[2]
	if n == tw.LastOrigin {
		n = tw.originsFor()[1]
	}
	c := tw.Submit(n, "while-lost", write("f", 8, "ZZ"))
	tw.Run()
	if r03Class(seeded) == "none" {
		if state(tw.World, c) != origin.Replied {
			t.Fatalf("W slot did not complete while B was lost: %v", state(tw.World, c))
		}
		tw.Calls = append(tw.Calls, c)
	} else if tw.A.granted(c.ID) {
		t.Fatal("a W slot leapt an unpublished head")
	}
	tw.History.Read("at-a-while-lost")
}

// r03NotReadyBeforeBackfill is step 5: the controller crashes just before
// I10. B' is not backfilled yet, so the RC02b gate is closed and a read at
// the successor A is unavailable; the controller then resumes.
func r03NotReadyBeforeBackfill(t *testing.T, tw *TransitionWorld) {
	t.Helper()
	tw.CrashAt = "I10.before-intent"
	if _, err := tw.Drive(1); err == nil || tw.CrashAt != "" {
		t.Fatalf("I10 failpoint not reached: %v", err)
	}
	miss := tw.partnerGate()
	if !slices.Contains(miss, "I10 at B'") || !slices.Contains(miss, "I10 at A") || tw.serving {
		t.Fatalf("gate before I10: missing %v serving %v", miss, tw.serving)
	}
	if _, ok := tw.SuccessorRead("before-backfill"); ok {
		t.Fatal("successor served before B' was backfilled")
	}
}

// TestR03ReadyBeforeBackfillIsCaught: opening A's service before the RC02b
// backfill (I8-I10) is flagged, in every rotation (negative
// ready-before-backfill).
func TestR03ReadyBeforeBackfillIsCaught(t *testing.T) {
	t.Parallel()
	for k := range Rotations {
		tw := NewTransition(NewRotated(t, 21, Rotate(k)), "pending", transition.TriggerPartner)
		r03RestartB(t, tw)
		tw.Begin()
		tw.CrashAt = "I8.before-intent"
		_, _ = tw.Drive(1)
		tw.openServing()
		if !slices.ContainsFunc(tw.Problems, func(p string) bool { return strings.HasPrefix(p, "serving opened before the RC02b gate") }) {
			t.Fatalf("rotation %d: ready before backfill not flagged: %q", k, tw.Problems)
		}
	}
}
