package recovery_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/recovery"
)

// continuous is a remote-origin slot under a continuous A with every fact
// proven absent; each trace sets the facts of its phase.
func continuous() recovery.SlotEvidence {
	n := recovery.No
	return recovery.SlotEvidence{Sequencer: recovery.Yes, Partner: recovery.Unknown, Staged: n, Commit: n, Decline: n, Selected: n, ResultProtected: n, Published: n, Replied: n}
}

// One unit trace per boundary class (Takeover.md:180-187), plus the held
// cases. Each names the dz3 seed it maps onto.
func TestClassifyBoundaryClasses(t *testing.T) {
	y, u := recovery.Yes, recovery.Unknown
	cases := []struct {
		name      string
		edit      func(*recovery.SlotEvidence)
		class     recovery.Class
		treatment recovery.Treatment
		hold      recovery.Hold
		reason    string
	}{
		{"staged: grant fragment durable, no choice", func(e *recovery.SlotEvidence) { e.Staged = y }, recovery.ClassStaged, recovery.TreatDecline, recovery.Running, ""},
		{"decline: durable DECLINE, NO_EFFECT incomplete", func(e *recovery.SlotEvidence) { e.Staged, e.Decline = y, y }, recovery.ClassDecline, recovery.TreatNoEffect, recovery.Running, ""},
		{"pending: durable COMMIT, nothing selected", func(e *recovery.SlotEvidence) { e.Staged, e.Commit = y, y }, recovery.ClassPending, recovery.TreatReaccept, recovery.Running, ""},
		{"pending: selected, result not protected", func(e *recovery.SlotEvidence) { e.Staged, e.Commit, e.Selected = y, y, y }, recovery.ClassPending, recovery.TreatReaccept, recovery.Running, ""},
		{"result: selected and protected, not published", func(e *recovery.SlotEvidence) { e.Staged, e.Commit, e.Selected, e.ResultProtected = y, y, y, y }, recovery.ClassResult, recovery.TreatPublish, recovery.Running, ""},
		{"result: NO_EFFECT selected and protected", func(e *recovery.SlotEvidence) { e.Staged, e.Decline, e.Selected, e.ResultProtected = y, y, y, y }, recovery.ClassResult, recovery.TreatPublish, recovery.Running, ""},
		{"published: reply lost", func(e *recovery.SlotEvidence) {
			e.Staged, e.Commit, e.Selected, e.ResultProtected, e.Published, e.Replied = y, y, y, y, y, u
		}, recovery.ClassPublished, recovery.TreatKeep, recovery.Running, ""},
		{"replied", func(e *recovery.SlotEvidence) {
			e.Staged, e.Commit, e.Selected, e.ResultProtected, e.Published, e.Replied = y, y, y, y, y, y
		}, recovery.ClassReplied, recovery.TreatKeep, recovery.Running, ""},
		{"grant not durably staged", func(*recovery.SlotEvidence) {}, recovery.ClassNone, recovery.TreatHold, recovery.Waiting, recovery.ReasonGrantNotDurable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := continuous()
			c.edit(&e)
			got := recovery.Classify(e)
			want := recovery.Verdict{Class: c.class, Treatment: c.treatment, Hold: c.hold, Reason: c.reason}
			if got != want {
				t.Fatalf("Classify = %+v, want %+v", got, want)
			}
		})
	}
}

// An unknown A, an unknown B for an owner-origin slot, or any unknown fact
// that decides the class goes to WAITING; nothing unknown becomes a class
// (which would let a fresh operation take the claim's place).
func TestClassifyUnknownWaits(t *testing.T) {
	y, u := recovery.Yes, recovery.Unknown
	cases := []struct {
		name   string
		edit   func(*recovery.SlotEvidence)
		reason string
	}{
		{"unknown A", func(e *recovery.SlotEvidence) { e.Sequencer, e.Staged, e.Commit = u, y, y }, recovery.ReasonSequencer},
		{"discontinuous A", func(e *recovery.SlotEvidence) { e.Sequencer, e.Staged = recovery.No, y }, recovery.ReasonSequencer},
		{"owner origin, unknown B", func(e *recovery.SlotEvidence) { e.OwnerOrigin, e.Staged, e.Commit = true, y, y }, recovery.ReasonPartner},
		{"unknown choice", func(e *recovery.SlotEvidence) { e.Staged, e.Commit = y, u }, recovery.ReasonUnknownBoundary},
		{"unknown DECLINE", func(e *recovery.SlotEvidence) { e.Staged, e.Decline = y, u }, recovery.ReasonUnknownBoundary},
		{"unknown staging", func(e *recovery.SlotEvidence) { e.Staged = u }, recovery.ReasonUnknownBoundary},
		{"COMMIT, unknown selection", func(e *recovery.SlotEvidence) { e.Staged, e.Commit, e.Selected = y, y, u }, recovery.ReasonUnknownBoundary},
		{"COMMIT, unknown publication", func(e *recovery.SlotEvidence) { e.Staged, e.Commit, e.Published = y, y, u }, recovery.ReasonUnknownBoundary},
		{"selected, unknown protection", func(e *recovery.SlotEvidence) { e.Staged, e.Commit, e.Selected, e.ResultProtected = y, y, y, u }, recovery.ReasonUnknownBoundary},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := continuous()
			c.edit(&e)
			got := recovery.Classify(e)
			if got.Hold != recovery.Waiting || got.Reason != c.reason || got.Class != recovery.ClassNone || got.Treatment != recovery.TreatHold {
				t.Fatalf("Classify = %+v, want WAITING(%s)", got, c.reason)
			}
		})
	}
}

// An owner-origin slot under continuous A and B classifies normally.
func TestClassifyOwnerOriginWithKnownPartner(t *testing.T) {
	e := continuous()
	e.OwnerOrigin, e.Partner, e.Staged, e.Commit = true, recovery.Yes, recovery.Yes, recovery.Yes
	if got := recovery.Classify(e); got.Class != recovery.ClassPending {
		t.Fatalf("Classify = %+v, want pending", got)
	}
}

func TestClassifyBothChoicesQuarantines(t *testing.T) {
	e := continuous()
	e.Staged, e.Commit, e.Decline = recovery.Yes, recovery.Yes, recovery.Yes
	if got := recovery.Classify(e); got.Hold != recovery.Quarantined {
		t.Fatalf("Classify = %+v, want QUARANTINED", got)
	}
}
