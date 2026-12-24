package fencebroker

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the review of f8b768ec (REVIEW-mb5-authorizer.md, third part).

// storm is one stop that is killed twice, at any write, and refused at one look or at every
// look from there on; afterwards time passes and nobody but EndExpired comes.
type storm struct {
	kill, again, refuse int
	forGood, resubmit   bool
}

func (s storm) run(t *testing.T, raw []byte) (ends [2]bool) {
	t.Helper()
	r := newRig(t)
	r.exec.exitAfter = 1
	looks := 0
	r.exec.onLook = func() {
		looks++
		r.exec.inventoryErr = nil
		if s.refuse > 0 && (looks == s.refuse || s.forGood && looks > s.refuse) {
			r.exec.inventoryErr = errGone
		}
	}
	call := func() (done bool) {
		res, err := r.b.Submit(t.Context(), raw)
		return err == nil && res.Outcome == Completed
	}
	proven := false
	r.store.CrashAfter(s.kill)
	proven = call()
	r.restart()
	r.store.CrashAfter(s.again)
	if s.resubmit {
		proven = call() || proven
	} else {
		r.clock.Advance(TotalBudget)
		_ = r.b.EndExpired(t.Context()) // killed, or refused: the next one shows it
	}
	for range 2 { // the first may only give a lost state its start
		r.restart()
		r.clock.Advance(TotalBudget)
		if err := r.b.EndExpired(t.Context()); err != nil {
			t.Fatalf("%+v: %v", s, err)
		}
	}
	proven = call() || proven

	ops, err := readOperations(r.store)
	if err != nil || len(ops) > 0 && ops[0].open {
		t.Fatalf("%+v: still open: %+v %v", s, ops, err)
	}
	proofs, err := r.store.List("attest/")
	if err != nil {
		t.Fatal(err)
	}
	vm, old := uid(0x10), oldLaunch(0)
	launch := r.b.CheckLaunch(vm, old)
	revoked := errors.Is(launch, ErrInhibited)
	if launch != nil && !revoked {
		t.Fatalf("%+v: %v", s, launch)
	}
	switch running := r.exec.vm(vm).running; {
	case proven != (len(proofs) == 1):
		t.Errorf("%+v: proven %v, %d proofs", s, proven, len(proofs))
	case proven && (running || !revoked):
		t.Errorf("%+v: counted as stopped: running %v, revoked %v", s, running, revoked)
	case r.exec.stopCalls > 0 && !revoked, !running && !revoked:
		t.Errorf("%+v: %d stops, running %v, and it is not revoked", s, r.exec.stopCalls, running)
	}
	if revoked { // the way to start again
		if err := r.b.AuthorizeRecoveryLaunch(t.Context(), vm, freshLaunch(), request(t, 0, 1).Authorization); err != nil {
			t.Errorf("%+v: no recovery launch: %v", s, err)
		}
		if err := r.b.CheckLaunch(vm, freshLaunch()); err != nil {
			t.Errorf("%+v: the recovery launch: %v", s, err)
		}
	}
	return [2]bool{proven, revoked}
}

// Whatever is killed and refused: a guest that is counted as stopped is down and revoked,
// a guest that was sent a stop is revoked, and each guest has a way to start.
func TestNoKillAndRefusalMixUpAStop(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	met := map[[2]bool]int{}
	for kill := 1; kill <= 12; kill++ {
		for again := range 9 {
			for refuse := range 6 {
				for mode := range 4 {
					met[storm{kill, again, refuse, mode&1 != 0, mode&2 != 0}.run(t, raw)]++
				}
			}
		}
	}
	if met[[2]bool{true, true}] == 0 || met[[2]bool{false, true}] == 0 || met[[2]bool{false, false}] == 0 {
		t.Errorf("ends met: %v", met)
	}
}

// Finding F2: the clock of f3 was ahead when the request came, the broker was killed, and
// the clock was put right. The operation then neither ends by itself nor lets any launch
// of its guest through until the wrong time is reached. When this fails the
// gap is closed: turn it round.
func TestKnownGapAStartInTheFutureNeverEnds(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	r := newRig(t)
	const ahead = 365 * 24 * time.Hour
	r.clock.Advance(ahead)
	r.store.CrashAfter(3)
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCrashed) {
		t.Fatal(err)
	}
	r.clock.Advance(-ahead)
	r.restart()
	for range 30 {
		r.clock.Advance(24 * time.Hour)
		if err := r.b.EndExpired(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	st, err := readState(r.store, record.Hash(sha256.Sum256(raw)))
	if err != nil || st.Step.terminal() {
		t.Errorf("%+v %v: the gap is closed", st, err)
	}
	if err := r.b.CheckLaunch(uid(0x10), oldLaunch(0)); !errors.Is(err, ErrInhibited) {
		t.Errorf("%v: the gap is closed", err)
	}
}
