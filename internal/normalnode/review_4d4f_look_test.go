package normalnode

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/orderwire"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 slice 4d-4f (39e89f6e), my own attacks. Report: Part 3 of
// REVIEW-r15-4d4d-look.md.

// lookInstall installs x on A as the control plane's next authority.
func (w *powerWorld) lookInstall(x record.NormalAuthority) error {
	w.lineage = append(w.lineage, x)
	defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
	return w.nodes[roleA].r.Install(x)
}

// E2 with an install in between that failed half way. The look of the true successor is
// done; before it has the lock, another authority is installed on the node and fails behind
// the lock, where the roles were already touched: none is installed then. The generation
// counts it all the same, so the successor's look is old and it is refused, with nothing
// changed. Installed again, with a new look, it goes on and has every answer.
func TestLook4d4fAnInstallBetweenLookAndLockThatFailedHalfWay(t *testing.T) {
	w := newPowerWorld(t, 120, vfs.Lose)
	if !w.begin() || !w.work(2) {
		t.Fatal("dark")
	}
	w.cut(true)
	a := w.nodes[roleA].r
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	other := lookNext(w.authority)
	other.Volumes[0].Volume = sim.UUID(120, "another volume") // passes the look, fails at the view
	var between error
	ran := false
	a.before = func(_ context.Context, x record.NormalAuthority) (func(bool), error) {
		if h, err := record.NormalAuthorityHash(x); err != nil || h != hash || ran {
			return func(bool) {}, err
		}
		ran = true
		w.hide = func(e *runEvidence) { *e = runEvidence{} } // so its look finds nothing, and it comes to the lock
		between = a.Install(other)
		w.hide = nil
		return func(bool) {}, nil
	}
	err = w.lookInstall(w.authority)
	a.before = nil
	t.Logf("the install in between: %v", between)
	if !ran || between == nil || errors.Is(between, ErrEarlierData) || errors.Is(between, errOldLook) {
		t.Fatalf("the install in between did not fail behind the lock: ran %v, %v", ran, between)
	}
	if !errors.Is(err, errOldLook) || !errors.Is(err, fsapi.Stale) || !errors.Is(a.Ready(), ErrNotReady) {
		t.Fatalf("the successor behind an install that failed half way: %v, ready %v", err, a.Ready())
	}
	if !strings.Contains(err.Error(), "Install this authority again") {
		t.Fatalf("the refusal does not say what to do: %v", err)
	}
	w.finish() // again, with a new look
}

// E2 with a commit in between that nobody sees at the lock. Between the look and the lock
// of the second authority the first is installed, answers a client, and is taken away again
// by a third install that the look refuses. At the lock no authority is installed, as at the
// look. The second must still be refused: its history lacks the answered write.
func TestLook4d4fAnAuthorityThatCameAndWentBetweenLookAndLock(t *testing.T) {
	w := newLookWorld(t, 121)
	a := w.nodes[roleA].r
	var gone error
	ran := w.between(w.two, func() {
		w.lineage = w.lineage[:len(w.lineage)-1]
		if !w.begin() || !w.work(2) {
			t.Error("the first authority did not do its work")
			return
		}
		wrong := lookNext(w.two)
		hide := w.hide
		w.hide = func(e *runEvidence) { *e = runEvidence{} }
		gone = a.Install(wrong)
		w.hide = hide
	})
	w.lineage = append(w.lineage, w.one)
	err := a.Install(w.two)
	a.before = nil
	if !*ran || t.Failed() || gone == nil || !errors.Is(a.Ready(), ErrNotReady) {
		t.Fatalf("ran %v; the install that took the first away: %v; ready %v", *ran, gone, a.Ready())
	}
	if !errors.Is(err, errOldLook) {
		t.Fatalf("the second authority, whose look is from before the answered write: %v", err)
	}
}

// Two installs of two authorities at once, without a hook, many times. Whoever wins: the
// other is refused or comes behind it, nothing hangs, and what is installed began from a
// look of its own.
func TestLook4d4fTwoInstallsOfTwoAuthoritiesAtOnce(t *testing.T) {
	t.Parallel()
	won := map[string]int{}
	for round := 0; round < rounds(); round++ {
		w := newLookWorld(t, 122)
		a := w.nodes[roleA].r
		w.lineage = append(w.lineage, w.one)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, x := range []record.NormalAuthority{w.one, w.two} {
			wg.Go(func() { errs[i] = a.Install(x) })
		}
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(gcWait):
			t.Fatal("two installs at once hang")
		}
		installed, hash, _, ok := a.installedAt()
		switch {
		case !ok:
			won["none"]++
			if errs[0] == nil && errs[1] == nil {
				t.Fatal("both installs say that they went, and none is installed")
			}
		default:
			name := map[uint64]string{w.one.RegistryRevision: "one", w.two.RegistryRevision: "two"}[installed.RegistryRevision]
			won[name]++
			if a.roles.begins == nil || a.roles.begins.hash != hash {
				t.Fatalf("%s is installed, and the roles began from the look of another authority", name)
			}
			if name == "one" && errs[0] != nil || name == "two" && errs[1] != nil {
				t.Fatalf("%s is installed, and its install said %v", name, errs)
			}
		}
		for i, err := range errs {
			if err != nil && !errors.Is(err, errOldLook) && !errors.Is(err, ErrEarlierData) && !errors.Is(err, fsapi.Stale) && !errors.Is(err, fsapi.Busy) && !errors.Is(err, fsapi.Unavailable) {
				t.Fatalf("install %d: %v", i, err)
			}
		}
	}
	t.Logf("installed at the end: %v", won)
}

func rounds() int {
	if lookStep(2) == 1 {
		return 60
	}
	return 8
}

// B2: an install gives up on a domain, and a later gate must not take that domain for
// clean on the word of the old question. The first gate asks, the domain is silent, the
// gate ends as in an install. The domain is still in that call when the gate of the next
// roles asks it: that is a question of its own, and while the domain is silent in it too the
// transaction is refused. The late word of the first call, a clean one, comes in between
// and changes nothing, in neither gate.
func TestLook4d4fTheWordOfAnOldQuestionCleansNoLaterGate(t *testing.T) {
	d := newSilentDomain()
	r := newSilentWorld(t, 123, d, 0)
	first := silentGate(t, r, d, 50*time.Millisecond)
	d.silent.Store(true)
	if err := enters(t, first); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("beside a silent domain: %v", err)
	}
	first.Close() // the install
	second := silentGate(t, r, d, 50*time.Millisecond)
	answered := make(chan error, 1)
	go func() { answered <- enters(t, second) }()
	for deadline := time.Now().Add(10 * time.Second); d.asked() < 2; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the second gate does not ask the domain itself")
		}
	}
	d.let <- struct{}{} // one call ends, clean: the old one or the new one, the domain cannot tell
	err := <-answered
	if err == nil {
		// The call that was let go may be the second gate's own: then the word is in time
		// only if it came inside the limit, and it is a word about now.
		t.Log("the call that answered was the second gate's own, inside its limit")
	} else if !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("the second gate: %v", err)
	}
	if err := enters(t, first); err == nil || !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("the gate of the roles that ended takes a transaction: %v", err)
	}
	if n := d.asked(); n > 3 {
		t.Fatalf("the domain was asked %d times by two gates with one transaction each", n)
	}
}

// b70e4fe9 from the other side: a session that is READY, at a node that has no part in the
// one order. A phase frame there is foreign for good: it is refused as not routed, never as
// "not READY", which would say that the next session helps.
func TestLook4d4fAPhaseFrameAtANodeWithoutAnEnd(t *testing.T) {
	r := newRunWorld(t, 124)
	r.ready()
	var mu sync.Mutex
	var phase []byte
	a, b := r.nodes[roleA].launch, r.nodes[roleB].launch
	r.net.lose.set(func(f transport.Frame) bool {
		mu.Lock()
		defer mu.Unlock()
		if phase == nil && f.Kind == transport.Data && f.Source == a.Node && f.Destination == b.Node && orderwire.Phase(f.Body) {
			phase = f.Body
		}
		return false
	})
	if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	r.net.settle()
	mu.Lock()
	frame := phase
	mu.Unlock()
	if frame == nil {
		t.Fatal("no phase frame from A to B")
	}
	c := r.net.carriers[roleC]
	l, err := c.link(a)
	if err != nil || r.nodes[roleC].r.order.end.Load() != nil {
		t.Fatalf("C has no session with A, or has an End: %v", err)
	}
	for i := 0; i < 3; i++ { // again and again: it never turns into a frame that waits
		err = c.data(t.Context(), l, frame)
		if err == nil || errors.Is(err, ErrNotReady) || !errors.Is(err, fsapi.Unsupported) {
			t.Fatalf("a phase frame on a READY session at a node without a part in the order, time %d: %v", i, err)
		}
	}
	if err := r.nodes[roleC].r.Admit(reversed(l.header)); err != nil {
		t.Fatalf("the refusal of the frame alone ended C's session: %v", err)
	}
}
