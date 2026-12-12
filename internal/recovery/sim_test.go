package recovery_test

import (
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/vfs"
)

// expected is the claim's result for a crash after phase last: once O's
// COMMIT (or DECLINE) is durable the original choice decides; before it, the
// successor's DECLINE makes it NO_EFFECT.
func expected(c *claim, last phase) record.GrantResult {
	if last >= phaseChoice && !c.decline {
		return c.grant.Result
	}
	return c.grant.NoEffectResult
}

func expectedClass(last phase, decline bool) recovery.Class {
	switch {
	case last < phaseChoice:
		return recovery.ClassStaged
	case last >= phasePublished:
		// O's reply is RAM knowledge lost in the crash and A cannot know it,
		// so a replied claim restarts as published: the same stable answer.
		return recovery.ClassPublished
	case last >= phaseResultAccept:
		return recovery.ClassResult
	case decline:
		return recovery.ClassDecline
	}
	return recovery.ClassPending
}

// TestRestartBetweenEveryPhase restarts O between every pair of protocol
// phases, on a real OriginSource whose unsynced state the crash drops, then
// runs the restart machine against A's continuous ledger and completes the
// claim under the successor. The same claim keeps its original result: the
// one durable result in O's stream, A's publication and the client reply
// agree, the codec graph verifier accepts the whole history (one choice and
// one result per grant, the seal and DECLINE rules), and A expects only the
// successor afterwards.
func TestRestartBetweenEveryPhase(t *testing.T) {
	for _, decline := range []bool{false, true} {
		for last := phaseStage; last <= phaseReplied; last++ {
			name := last.String()
			if decline {
				name = "decline/" + name
			}
			t.Run(name, func(t *testing.T) {
				w := newWorld(t)
				c := w.newClaim(0x31, decline)
				if err := w.runTo(c, last); err != nil {
					t.Fatal(err)
				}
				old := w.current()
				w.crash()
				h, s := w.recover()
				if s.Phase != recovery.Serving || s.Hold != recovery.Running {
					t.Fatalf("restart status %+v", s)
				}
				if got := w.verdicts[c.grantRef].Class; got != expectedClass(last, decline) {
					t.Fatalf("class %v, want %v", got, expectedClass(last, decline))
				}
				if err := w.finish(c, h.machine); err != nil {
					t.Fatal(err)
				}
				want := expected(c, last)
				if got := w.storedResult(c); !sameResult(got, want) || !sameResult(*c.reply, want) {
					t.Fatalf("result %+v reply %+v, want %+v", got, *c.reply, want)
				}
				if err := w.verifyGraph(); err != nil {
					t.Fatalf("history rejected by graph verifier: %v", err)
				}
				checkInstalled(t, w, old)
			})
		}
	}
}

// checkInstalled: A expects exactly the successor; the old lifetime has no
// role any more.
func checkInstalled(t *testing.T, w *world, old record.Launch) {
	t.Helper()
	if got, ok := w.auth.Expected(nodeO); !ok || got != w.current() {
		t.Fatalf("A expects %v, want successor %v", got, w.current())
	}
	if w.auth.Permitted(old) != 0 {
		t.Fatal("old lifetime still permitted at A")
	}
}

// A crash after A issued the grant but before O staged it: the grant is not
// durably staged at O, so the closure waits (the dz3 model blocks there
// too). Nothing is sealed, A keeps the old expectation, and the claim is
// not eligible for a fresh grant.
func TestRestartBeforeStagingWaits(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phaseGrant); err != nil {
		t.Fatal(err)
	}
	old := w.current()
	w.crash()
	_, s := w.recover()
	if s.Hold != recovery.Waiting || s.Reason != recovery.ReasonGrantNotDurable || s.Phase != recovery.Reconciling {
		t.Fatalf("status %+v, want WAITING(%s) in RECONCILING", s, recovery.ReasonGrantNotDurable)
	}
	if got, _ := w.auth.Expected(nodeO); got != old {
		t.Fatalf("successor installed without a seal: %v", got)
	}
	if len(w.oFrames()) != 0 {
		t.Fatal("a held restart appended to the stream")
	}
}

// Torn tails: a crash during the append of the fragment, the choice or the
// result leaves a partial final frame. Nothing at or past it was asserted
// durable, so A seals it, the successor releases it to the torn-evidence
// tree and the stream continues at its sequence.
func TestRestartWithTornTail(t *testing.T) {
	cases := []struct {
		torn   phase
		hold   recovery.Hold
		class  recovery.Class
		result func(*claim) record.GrantResult
	}{
		{phaseStage, recovery.Waiting, recovery.ClassNone, nil},
		{phaseChoice, recovery.Running, recovery.ClassStaged, func(c *claim) record.GrantResult { return c.grant.NoEffectResult }},
		{phaseResult, recovery.Running, recovery.ClassPending, func(c *claim) record.GrantResult { return c.grant.Result }},
	}
	for _, tc := range cases {
		t.Run(tc.torn.String(), func(t *testing.T) {
			w, c := tornAt(t, tc.torn)
			old := w.current()
			w.crash()
			h, s := w.recover()
			if s.Hold != tc.hold {
				t.Fatalf("status %+v, want hold %v", s, tc.hold)
			}
			if tc.hold != recovery.Running {
				if s.Reason != recovery.ReasonGrantNotDurable {
					t.Fatalf("torn fragment held for %q, want %s", s.Reason, recovery.ReasonGrantNotDurable)
				}
				return
			}
			if got := w.verdicts[c.grantRef].Class; got != tc.class {
				t.Fatalf("class %v, want %v", got, tc.class)
			}
			if !contains(w.log, "release") {
				t.Fatal("sealed torn tail not released")
			}
			if err := w.finish(c, h.machine); err != nil {
				t.Fatal(err)
			}
			if got := w.storedResult(c); !sameResult(got, tc.result(c)) {
				t.Fatalf("result %+v, want %+v", got, tc.result(c))
			}
			if err := w.verifyGraph(); err != nil {
				t.Fatalf("history rejected: %v", err)
			}
			checkInstalled(t, w, old)
		})
	}
}

// tornAt runs a claim up to phase torn and tears that phase's append.
func tornAt(t *testing.T, torn phase) (*world, *claim) {
	t.Helper()
	w := newWorldLoss(t, vfs.Keep)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, torn-1); err != nil {
		t.Fatal(err)
	}
	w.back.armed = true
	if err := w.step(c, torn); err == nil {
		t.Fatal("torn append reported success")
	}
	return w, c
}

// A torn tail whose sequence A holds a durable-prefix assertion for is
// corruption, not a torn write: QUARANTINED, nothing released or sealed.
func TestTornTailAssertedDurableQuarantines(t *testing.T) {
	w, _ := tornAt(t, phaseChoice)
	// A wrongly holds O's assertion that frame 2 (the torn one) is durable.
	w.durable = append(w.durable, w.durable[0])
	w.durable[len(w.durable)-1].Through = 2
	w.crash()
	_, s := w.recover()
	if s.Hold != recovery.Quarantined || s.Reason != "torn-asserted-durable" {
		t.Fatalf("status %+v, want QUARANTINED", s)
	}
	if contains(w.log, "release") || contains(w.log, "append") {
		t.Fatal("quarantined restart changed the stream")
	}
}

// The successor itself crashes during INSTALLING after appending its report
// and before its DECLINE (Takeover.md worked example "re-seal after a
// successor crash"). The next lifetime reports both earlier launches (the
// crashed successor first, EMPTY), A seals both under a new attempt and
// installs the newest successor, which DECLINEs the old grant; the claim
// still ends NO_EFFECT exactly once.
func TestSuccessorCrashDuringInstallReseals(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phasePrepared); err != nil {
		t.Fatal(err)
	}
	launch0 := w.current()
	launch1 := w.crash()
	h := w.harness(recovery.Hints{Pointer: w.pointer()})
	h.disk.limit = 1 // the report is appended, the DECLINE is not
	if _, err := h.machine.Run(w.ctx); err == nil {
		t.Fatal("injected install crash not reported")
	}
	if got, _ := w.auth.Expected(nodeO); got != launch1 {
		t.Fatalf("A expects %v after the first seal, want %v", got, launch1)
	}
	launch2 := w.crash()
	h, s := w.recover()
	if s.Phase != recovery.Serving {
		t.Fatalf("second restart %+v", s)
	}
	olds := sealedOlds(t, h, launch2)
	if len(olds) != 2 || olds[launch1] != 1 || olds[launch0] != 2 {
		t.Fatalf("seals %v, want EMPTY for launch1 and COMPLETE for launch0", olds)
	}
	if err := w.finish(c, h.machine); err != nil {
		t.Fatal(err)
	}
	if got := w.storedResult(c); !sameResult(got, c.grant.NoEffectResult) {
		t.Fatalf("result %+v", got)
	}
	if err := w.verifyGraph(); err != nil {
		t.Fatalf("history rejected: %v", err)
	}
	checkInstalled(t, w, launch1)
	if w.auth.Permitted(launch0) != 0 {
		t.Fatal("launch0 still permitted")
	}
}

// sameResult compares results by value; decoding yields empty, not nil,
// slices.
func sameResult(a, b record.GrantResult) bool {
	return a.Code == b.Code && a.AcceptedBytes == b.AcceptedBytes && reflect.DeepEqual(append([]record.ObjectID{}, a.Objects...), append([]record.ObjectID{}, b.Objects...)) &&
		string(a.Data) == string(b.Data)
}

// sealedOlds returns the state of each old launch A sealed in this attempt,
// checking every seal names the successor.
func sealedOlds(t *testing.T, h *harness, successor record.Launch) map[record.Launch]uint8 {
	t.Helper()
	olds := map[record.Launch]uint8{}
	for _, raw := range h.machine.Seals() {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		p := r.Payload.(record.LifetimeSeal)
		if p.Successor != successor {
			t.Fatalf("seal names successor %v", p.Successor)
		}
		olds[p.Old] = p.State
	}
	return olds
}

func contains(log []string, s string) bool {
	for _, l := range log {
		if l == s {
			return true
		}
	}
	return false
}

// A second restart after a completed one: launch0's grant is DECLINEd and
// its NO_EFFECT result durable, so launch0 is closed and only launch1 (which
// wrote the report, the DECLINE and the result) is reported and sealed,
// EMPTY because A issued it no grant. The claim keeps its result.
func TestSecondRestartSealsOnlyOpenLaunch(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phaseStage); err != nil {
		t.Fatal(err)
	}
	w.crash()
	h, _ := w.recover()
	if err := w.finish(c, h.machine); err != nil {
		t.Fatal(err)
	}
	launch1 := w.current()
	w.crash()
	h, s := w.recover()
	if s.Phase != recovery.Serving {
		t.Fatalf("status %+v", s)
	}
	seals := h.machine.Seals()
	if len(seals) != 1 {
		t.Fatalf("%d seals, want one for launch1", len(seals))
	}
	r, _ := record.DecodeNormal(seals[0])
	if p := r.Payload.(record.LifetimeSeal); p.Old != launch1 || p.State != 1 {
		t.Fatalf("seal %+v, want EMPTY for launch1", p)
	}
	if got := w.storedResult(c); !sameResult(got, c.grant.NoEffectResult) {
		t.Fatalf("result changed to %+v", got)
	}
	if err := w.verifyGraph(); err != nil {
		t.Fatalf("history rejected: %v", err)
	}
	checkInstalled(t, w, launch1)
}

// The first successor appends its DECLINE and crashes before the NO_EFFECT
// result. launch0 stays open (a DECLINE without its result is unsettled), so
// the next lifetime reports launch1 (its DECLINE) and launch0 (the fragment,
// with launch1's DECLINE as context); A classifies the grant decline and the
// claim still completes NO_EFFECT exactly once.
func TestRestartAfterSuccessorDeclineBeforeResult(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phaseStage); err != nil {
		t.Fatal(err)
	}
	launch0 := w.current()
	w.crash()
	if _, s := w.recover(); s.Phase != recovery.Serving {
		t.Fatalf("first restart %+v", s)
	}
	launch1 := w.current()
	w.crash()
	h, s := w.recover()
	if s.Phase != recovery.Serving {
		t.Fatalf("second restart %+v", s)
	}
	olds := sealedOlds(t, h, w.current())
	if olds[launch0] == 0 || olds[launch1] == 0 || len(olds) != 2 {
		t.Fatalf("sealed %v, want launch0 and launch1", olds)
	}
	if got := w.verdicts[c.grantRef].Class; got != recovery.ClassDecline {
		t.Fatalf("class %v, want decline", got)
	}
	if err := w.finish(c, h.machine); err != nil {
		t.Fatal(err)
	}
	if got := w.storedResult(c); !sameResult(got, c.grant.NoEffectResult) {
		t.Fatalf("result %+v", got)
	}
	if err := w.verifyGraph(); err != nil {
		t.Fatalf("history rejected: %v", err)
	}
	checkInstalled(t, w, launch1)
}
