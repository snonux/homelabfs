package recovery_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func reviewSerialAnswer(t *testing.T, w *world, valid bool) {
	t.Helper()
	w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
	r := serialHistory(w).Reconcile(w.submission())
	if valid {
		if r.Hold != recovery.Running || r.Seal.State != 2 {
			t.Fatalf("valid control held: %v %q", r.Hold, r.Reason)
		}
		return
	}
	if r.Hold == recovery.Running || r.Seal.State != 0 || len(r.Resend) != 0 || len(r.Verdicts) != 0 {
		t.Fatalf("accepted conflicting serial history: %v %q, grants %d", r.Hold, r.Reason, len(r.Seal.Grants))
	}
}

// Two ordinary grants have distinct positions and a correct predecessor.
// The graph rules still require unique operations and unique anchored IDs.
func TestReviewSerialGrantIdentity(t *testing.T) {
	for _, conflict := range []string{"none", "operation", "anchored ID"} {
		t.Run(conflict, func(t *testing.T) {
			w := newWorld(t)
			first, next := w.newClaim(0x31, false), w.newClaim(0x32, false)
			if err := w.runTo(first, phasePublished); err != nil {
				t.Fatal(err)
			}
			w.grant(next)
			delete(w.aFrames, next.grantRef)
			w.aNext--
			switch conflict {
			case "operation":
				next.op, next.grant.Operation = first.op, first.op
			case "anchored ID":
				next.grant.Document.Internal.ID = first.grant.Document.Internal.ID
			}
			next.grantRef = w.aFrame(next.op, next.grant)
			if err := w.step(next, phaseStage); err != nil {
				t.Fatal(err)
			}
			if err := w.verifyGraph(); (err == nil) != (conflict == "none") {
				t.Fatalf("unexpected graph decision: %v", err)
			}
			reviewSerialAnswer(t, w, conflict == "none")
		})
	}
}

// A prepared acceptance can name the right grant as its target but
// contradict A's own frame bytes in the required dependencies.
func TestReviewSerialAcceptanceDependency(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phaseStage); err != nil {
		t.Fatal(err)
	}
	wrong := c.grantRef
	wrong.SHA256[0]++
	w.aFrame(c.op, record.MemoryAcceptance{Grant: c.grantRef, Slot: c.grant.Slot, Origin: w.stream,
		Recipient: w.authority.Sequencer, Phase: 1, Target: c.grantRef, Dependencies: []record.NormalRef{wrong}})
	reviewSerialAnswer(t, w, false)
}

// An origin cannot know its selection and persist the result before its
// own choice. Exercise the boundary before A emits RESULT_ACCEPT.
func TestReviewSerialResultBeforeChoice(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phasePrepared); err != nil {
		t.Fatal(err)
	}
	choice := record.OriginChoice{Grant: c.grantRef, Slot: c.grant.Slot, Choice: 1, Prepared: c.prepared, Fragment: []record.NormalRef{*c.fragment}}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: w.stream, Sequence: 3, Operation: c.op,
		Creator: w.current(), Observed: record.Time{Seconds: 2}, Payload: choice})
	if err != nil {
		t.Fatal(err)
	}
	later, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	c.choice = &later
	for _, p := range []phase{phaseChoiceAccept, phaseSelected, phaseResult, phaseChoice} {
		if err := w.step(c, p); err != nil {
			t.Fatal(err)
		}
	}
	if *c.choice != later || c.result.Sequence != 2 {
		t.Fatal("fixture did not produce the intended references")
	}
	reviewSerialAnswer(t, w, false)
}
