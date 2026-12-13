package handoff

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestRunFinishesFivePhasesInOrder(t *testing.T) {
	w := newWorld(t)
	c := w.begin()
	s, err := c.Run(context.Background())
	if err != nil || c.Result() != Finished || s.State != "OPEN" {
		t.Fatalf("run: %v %v %+v", err, c.Result(), s)
	}
	if want := []Phase{Reserve, Close, Transfer, Install, Reopen}; !slices.Equal(w.fake.order, want) {
		t.Fatalf("order %v, want %v", w.fake.order, want)
	}
	recs := c.cfg.Log.Records()
	var types []uint8
	for _, r := range recs {
		types = append(types, r.Type)
	}
	want := []uint8{TypeAttempt}
	for range 5 {
		want = append(want, TypeIntent, TypeComplete)
	}
	want = append(want, TypeFinished)
	if !slices.Equal(types, want) {
		t.Fatalf("record types %v, want %v", types, want)
	}
	// Every COMPLETE names its exact evidence bodies, sorted, and each body
	// is kept in the control root.
	for _, r := range recs {
		if r.Type != TypeComplete {
			continue
		}
		if len(r.Evidence) != 2 || !slices.IsSortedFunc(r.Evidence, compareHash) {
			t.Fatalf("phase %s evidence %x", r.Phase, r.Evidence)
		}
		for _, h := range r.Evidence {
			if _, err := w.store.Evidence(context.Background(), testAttempt, h); err != nil {
				t.Fatalf("phase %s evidence %x: %v", r.Phase, h, err)
			}
		}
	}
}

// TestCrashAtEveryFailpointResumesSameAttempt crashes the control root at
// each of the 20 controller failpoints and resumes under a new controller
// launch: same attempt ID, no repeated completed effect, FINISHED once.
func TestCrashAtEveryFailpointResumesSameAttempt(t *testing.T) {
	points := Points()
	if len(points) != 20 {
		t.Fatalf("%d failpoints, want 20", len(points))
	}
	for _, p := range points {
		t.Run(p, func(t *testing.T) {
			w := newWorld(t)
			w.fail = p
			c := w.begin()
			if _, err := c.Run(context.Background()); !errors.Is(err, errCrash) {
				t.Fatalf("failpoint not reached: %v", err)
			}
			c = w.crash()
			s, err := c.Run(context.Background())
			if err != nil || c.Result() != Finished || s.State != "OPEN" {
				t.Fatalf("resume: %v %v %+v", err, c.Result(), s)
			}
			if len(w.fake.attempts) != 1 || !w.fake.attempts[testAttempt] {
				t.Fatalf("attempt IDs used: %v", w.fake.attempts)
			}
			for ph, n := range w.fake.performs {
				if n > 2 {
					t.Fatalf("phase %s performed %d times", ph, n)
				}
			}
			c = w.crash()
			before := len(w.fake.order)
			if _, err := c.Run(context.Background()); err != nil || c.Result() != Finished || len(w.fake.order) != before {
				t.Fatal("finished attempt acted after restart")
			}
		})
	}
}

func TestHoldIsRecordedOnceAndResumes(t *testing.T) {
	w := newWorld(t)
	w.fake.scripts[Transfer] = script{{Hold: Waiting, Reason: "transfer-chunks"}, {Hold: Waiting, Reason: "transfer-chunks"}, {}}
	c := w.begin()
	if _, err := c.Run(context.Background()); err != nil || c.Result() != Finished {
		t.Fatalf("run: %v %v", err, c.Result())
	}
	var holds, resumes int
	for _, r := range c.cfg.Log.Records() {
		switch r.Type {
		case TypeHold:
			holds++
		case TypeResume:
			resumes++
		}
	}
	if holds != 1 || resumes != 1 {
		t.Fatalf("holds %d resumes %d, want one each", holds, resumes)
	}
}

// TestFailedVerificationHoldsBeforeComplete: evidence the participants
// cannot verify yet is recorded as one HOLD WAITING(evidence:<phase>) and no
// COMPLETE; the next verification resumes and completes the phase.
func TestFailedVerificationHoldsBeforeComplete(t *testing.T) {
	w := newWorld(t)
	w.fake.verifyFail[Install] = 1
	c := w.begin()
	if _, err := c.Run(context.Background()); err != nil || c.Result() != Finished {
		t.Fatalf("run: %v %v", err, c.Result())
	}
	var got []string
	for _, r := range c.cfg.Log.Records() {
		if r.Phase == Install || r.Type == TypeResume {
			got = append(got, fmt.Sprintf("%d/%s", r.Type, r.Reason))
		}
	}
	want := []string{
		fmt.Sprintf("%d/", TypeIntent), fmt.Sprintf("%d/evidence:%s", TypeHold, Install),
		fmt.Sprintf("%d/", TypeResume), fmt.Sprintf("%d/", TypeComplete),
	}
	if !slices.Equal(got, want) {
		t.Fatalf("install records %v, want %v", got, want)
	}
}

// TestLostTransferBlocksReopening is the crash rule of Preferred-owner.md: a
// failed or missing transfer blocks reopening. The attempt falls through to
// crash recovery, stays there across a restart, never runs phases 4 and 5,
// cannot be canceled, and ends only SUPERSEDED by a later transition.
func TestLostTransferBlocksReopening(t *testing.T) {
	w := newWorld(t)
	w.fake.scripts[Transfer] = script{{Lost: "transfer-chunk-lost"}}
	c := w.begin()
	s, err := c.Run(context.Background())
	if err != nil || c.Result() != Active || s.State != "FALLTHROUGH" || s.WaitReason != "crash-recovery:transfer-chunk-lost" {
		t.Fatalf("run: %v %v %+v", err, c.Result(), s)
	}
	c = w.crash()
	if s, err := c.Run(context.Background()); err != nil || s.State != "FALLTHROUGH" {
		t.Fatalf("after restart: %v %+v", err, s)
	}
	if slices.Contains(w.fake.order, Install) || slices.Contains(w.fake.order, Reopen) {
		t.Fatalf("phases after a lost transfer ran: %v", w.fake.order)
	}
	if err := c.Cancel(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("cancel after close: %v", err)
	}
	if err := c.ReopenAllowed(); !errors.Is(err, ErrFallThrough) {
		t.Fatalf("reopen after loss: %v", err)
	}
	successor := digest([]byte("transition attempt ordinal 1"))
	if err := c.Supersede(context.Background(), successor); err != nil || c.Result() != Superseded {
		t.Fatalf("supersede: %v %v", err, c.Result())
	}
	last := c.cfg.Log.Records()[len(c.cfg.Log.Records())-1]
	if last.Type != TypeSuperseded || len(last.Evidence) != 1 || last.Evidence[0] != successor {
		t.Fatalf("last record %+v", last)
	}
	c = w.crash()
	if c.Result() != Superseded {
		t.Fatal("superseded attempt resumed")
	}
}

func TestLostBeforeCloseIsAnActionDefect(t *testing.T) {
	w := newWorld(t)
	w.fake.scripts[Reserve] = script{{Lost: "x"}}
	c := w.begin()
	if _, err := c.Run(context.Background()); !errors.Is(err, ErrEvidence) {
		t.Fatalf("lost in phase 1: %v", err)
	}
}

func TestCancelOnlyBeforeCloseAndAfterReconcile(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.fake.scripts[Reserve] = script{{Hold: Waiting, Reason: "gate"}}
	c := w.begin()
	if _, err := c.Step(ctx); err != nil {
		t.Fatal(err)
	}
	w.fake.reconciled = false
	if err := c.Cancel(ctx); !errors.Is(err, ErrNotReconciled) {
		t.Fatalf("cancel without reconcile: %v", err)
	}
	w.fake.reconciled = true
	if err := c.Cancel(ctx); err != nil || c.Result() != Canceled {
		t.Fatalf("cancel: %v %v", err, c.Result())
	}
	if s, _ := c.Step(ctx); s.State != "CANCELED" || slices.Contains(w.fake.order, Close) {
		t.Fatalf("canceled attempt progressed: %+v %v", s, w.fake.order)
	}

	// After phase 2's INTENT the attempt can never roll back in place.
	w2 := newWorld(t)
	w2.fail = "close.after-intent"
	c2 := w2.begin()
	if _, err := c2.Run(ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	c2 = w2.crash()
	if err := c2.Cancel(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("cancel after close intent: %v", err)
	}
}

func TestRecordedEvidenceIsReverified(t *testing.T) {
	w := newWorld(t)
	w.fail = "transfer.after-complete"
	c := w.begin()
	if _, err := c.Run(context.Background()); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	w.fake.verifyBad[Close] = true
	c = w.crash()
	s, err := c.Run(context.Background())
	if err != nil || !s.OperatorNeeded || s.WaitReason != "quarantined:evidence:close" {
		t.Fatalf("re-verify: %v %+v", err, s)
	}
	if slices.Contains(w.fake.order, Install) {
		t.Fatal("phase ran after failed re-verification")
	}
}

func TestSupersedeByActionNeedsTheSuccessorHash(t *testing.T) {
	w := newWorld(t)
	h := digest([]byte("later"))
	w.fake.scripts[Install] = script{{Superseded: &h}}
	c := w.begin()
	if _, err := c.Run(context.Background()); err != nil || c.Result() != Superseded {
		t.Fatalf("run: %v %v", err, c.Result())
	}
	if slices.Contains(w.fake.order, Reopen) {
		t.Fatal("reopen ran after supersession")
	}
}

func TestEvidenceIsDurableBeforeComplete(t *testing.T) {
	w := newWorld(t)
	w.fail = "reserve.after-complete"
	c := w.begin()
	if _, err := c.Run(context.Background()); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	c = w.crash() // unsynced bytes dropped: the evidence must have been synced
	if s, err := c.Run(context.Background()); err != nil || s.OperatorNeeded {
		t.Fatalf("resume: %v %+v", err, s)
	}
}

func TestMissingEvidenceIsAnActionDefect(t *testing.T) {
	w := newWorld(t)
	w.fake.scripts[Close] = script{{Evidence: [][]byte{}}}
	c := w.begin()
	if _, err := c.Run(context.Background()); !errors.Is(err, ErrEvidence) {
		t.Fatalf("empty evidence: %v", err)
	}
}
