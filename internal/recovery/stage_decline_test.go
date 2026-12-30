package recovery_test

import (
	"bytes"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Takeover part 2, stage-then-DECLINE: A issued a grant that O's disk never had.

// unstagedAt is a world on O's first return. torn leaves a part of the fragment, and
// prepared is A's receipt for a fragment that O lost.
func unstagedAt(t *testing.T, torn, prepared bool) (*world, *claim) {
	t.Helper()
	var w *world
	var c *claim
	if torn {
		w, c = tornAt(t, phaseStage)
	} else {
		w = newWorld(t)
		c = w.newClaim(0x31, false)
		if err := w.runTo(c, phaseGrant); err != nil {
			t.Fatal(err)
		}
	}
	if prepared {
		ref := w.accept(c, 1, c.grantRef, 0)
		c.prepared = &ref
	}
	w.firstReturn = true
	w.crash()
	return w, c
}

// checkStaged wants report, fragment and DECLINE of the successor, and nothing else.
func checkStaged(t *testing.T, w *world, c *claim) {
	t.Helper()
	frames := w.oFrames()
	if len(frames) != 3 {
		t.Fatalf("%d frames", len(frames))
	}
	for i, kind := range []uint16{record.NormalLifetimeReportKind, record.NormalFragmentKind, record.NormalChoiceKind} {
		if frames[i].Ref.Kind != kind || frames[i].Ref.Creator != w.current() || frames[i].Ref.Sequence != uint64(i)+1 {
			t.Fatalf("frame %d: %v", i, frames[i].Ref)
		}
	}
	if part := frames[1].Record.Payload.(record.OriginFragment); !bytes.Equal(part.GrantBytes, w.aFrames[c.grantRef]) {
		t.Fatal("the fragment has other bytes than A's grant")
	}
}

func TestFirstReturnStagesAndDeclines(t *testing.T) {
	for name, tc := range map[string]struct{ torn, prepared bool }{
		"nothing": {}, "torn": {torn: true}, "A has it": {prepared: true}, "torn, A has it": {torn: true, prepared: true},
	} {
		t.Run(name, func(t *testing.T) {
			w, c := unstagedAt(t, tc.torn, tc.prepared)
			old := w.previous()
			h, s := w.recover()
			if s.Phase != recovery.Serving {
				t.Fatalf("status %+v", s)
			}
			checkStaged(t, w, c)
			if err := w.finish(c, h.machine); err != nil {
				t.Fatal(err)
			}
			if got := w.storedResult(c); !sameResult(got, c.grant.NoEffectResult) {
				t.Fatalf("result %+v", got)
			}
			if err := w.verifyGraph(); err != nil {
				t.Fatalf("history rejected: %v", err)
			}
			checkInstalled(t, w, old)
		})
	}
}

// A step that failed is repeated with the same bytes.
func TestStageAndDeclineRetries(t *testing.T) {
	for limit := range 3 {
		w, c := unstagedAt(t, false, true)
		h := w.harness(recovery.Hints{Pointer: w.pointer()})
		h.disk.limit = limit
		if _, err := h.machine.Run(w.ctx); err == nil {
			t.Fatal("the append did not fail")
		}
		before := w.oFrames()
		h.disk.limit = -1
		if s, err := h.machine.Run(w.ctx); err != nil || s.Phase != recovery.Serving {
			t.Fatalf("%+v %v", s, err)
		}
		checkStaged(t, w, c)
		for i, f := range w.oFrames()[:len(before)] {
			if !bytes.Equal(f.Raw, before[i].Raw) {
				t.Fatalf("frame %d changed", i)
			}
		}
	}
}

// What O knows to be wrong in A's answer stops it before it writes anything.
func TestStageRefusesOtherGrants(t *testing.T) {
	retimed := func(w *world, s *recovery.Sealed) {
		r, err := record.DecodeNormal(s.Grant)
		if err != nil {
			w.t.Fatal(err)
		}
		r.Observed.Seconds++
		if s.Grant, err = record.EncodeNormal(r); err != nil {
			w.t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		world  func(t *testing.T) *world
		reply  func(w *world, s *recovery.Sealed)
		reason string
	}{
		"no grant":    {func(t *testing.T) *world { w, _ := unstagedAt(t, false, false); return w }, func(_ *world, s *recovery.Sealed) { s.Grant = nil }, "seal-unresolved"},
		"other bytes": {func(t *testing.T) *world { w, _ := unstagedAt(t, false, false); return w }, retimed, "seal-unstaged"},
		"not a frame": {func(t *testing.T) *world { w, _ := unstagedAt(t, false, false); return w }, func(_ *world, s *recovery.Sealed) { s.Grant = []byte("x") }, "seal-unstaged"},
		"one that O has": {func(t *testing.T) *world {
			w, _ := crashedAt(t, phasePrepared)
			w.firstReturn = true
			return w
		}, func(w *world, s *recovery.Sealed) { s.Grant = w.aFrames[w.claims[0].grantRef] }, "seal-unstaged"},
		"a second return": {func(t *testing.T) *world {
			w := newWorld(t)
			w.firstReturn = true
			if err := w.runTo(w.newClaim(0x31, false), phaseReplied); err != nil {
				t.Fatal(err)
			}
			if err := w.runTo(w.newClaim(0x32, false), phaseGrant); err != nil {
				t.Fatal(err)
			}
			w.crash()
			h := w.harness(recovery.Hints{Pointer: w.pointer()})
			h.disk.limit = 0
			if _, err := h.machine.Run(w.ctx); err == nil {
				t.Fatal("the append did not fail")
			}
			w.crash()
			return w
		}, nil, "seal-unstaged"},
	} {
		t.Run(name, func(t *testing.T) {
			w := tc.world(t)
			before := len(w.oFrames())
			h := w.harness(recovery.Hints{Pointer: w.pointer()})
			if tc.reply != nil {
				h.seq.reply = func(s *recovery.Sealed) { tc.reply(w, s) }
			}
			s, err := h.machine.Run(w.ctx)
			if err != nil || s.Hold != recovery.Quarantined || s.Reason != tc.reason {
				t.Fatalf("status %+v %v, want %s", s, err, tc.reason)
			}
			if len(w.oFrames()) != before {
				t.Fatal("it wrote something")
			}
		})
	}
}

// A choice that A has and O's disk does not is a lost word, not a grant to stage. And
// without the first return the grant waits as ever.
func TestStageOnlyWithoutAnyChoice(t *testing.T) {
	w, c := unstagedAt(t, false, true)
	l, s := w.ledger(w.previous()), w.submission()
	choice := record.NormalRef{Stream: w.stream, Sequence: 2, Creator: w.previous(), Kind: record.NormalChoiceKind}
	l.Grants[0].Choice = &choice
	if r := recovery.Reconcile(l, s); r.Hold != recovery.Quarantined || r.Reason != "choice-differs" {
		t.Fatalf("a choice: %+v", r)
	}
	ref := w.accept(c, 2, choice, 2)
	l = w.ledger(w.previous())
	if r := recovery.Reconcile(l, s); r.Hold != recovery.Quarantined {
		t.Fatalf("an accepted choice %v: %+v", ref, r)
	}
	w, _ = unstagedAt(t, false, true)
	w.firstReturn = false
	if r := recovery.Reconcile(w.ledger(w.previous()), w.submission()); r.Hold != recovery.Waiting || r.Reason != recovery.ReasonGrantNotDurable {
		t.Fatalf("without the first return: %+v", r)
	}
}
