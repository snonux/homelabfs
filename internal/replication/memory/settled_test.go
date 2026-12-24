package memory_test

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// asking is a CoverageVerifier that runs a function of the test.
type asking func(memory.Coverage) error

func (f asking) VerifyCoverage(c memory.Coverage) error { return f(c) }

// Settled lists a slot from its result until its release, and the verifier learns every
// frame that the release forgets.
func TestSettledAndTheFramesOfARelease(t *testing.T) {
	w := newWorld(t)
	var asked []memory.Coverage
	r := recipient(t, w, options{coverage: asking(func(c memory.Coverage) error { asked = append(asked, c); return nil })})
	s := w.grant(grantOptions{})
	prepared, err := r.Prepare(s.prepare())
	if err != nil {
		t.Fatal(err)
	}
	chosen, err := r.Choose(s.commit(prepared.Ref))
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Settled(); len(got) != 0 {
		t.Fatalf("settled before the result: %+v", got)
	}
	if _, err := r.Result(s.resolve(1, chosen.Ref)); err != nil {
		t.Fatal(err)
	}
	if got := r.Settled(); !slices.Equal(got, []memory.Settled{{Grant: s.grantRef, Slot: s.grant.Slot, Result: s.resultRef}}) {
		t.Fatalf("settled: %+v", got)
	}
	if err := r.Release(s.grantRef, s.coverage(launchC)); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].Grant != s.grantRef || !slices.Equal(asked[0].Frames, []record.NormalRef{s.fragmentRef, s.choiceRef, s.resultRef}) {
		t.Fatalf("the verifier was asked %+v", asked)
	}
	if got := r.Settled(); len(got) != 0 {
		t.Fatalf("settled after the release: %+v", got)
	}
}

// The verifier runs without M's lock, so M's other steps go on. One of two releases of
// the same slot at once ends with ErrState, and the credits are given back once.
func TestReleaseVerifiesWithoutTheLock(t *testing.T) {
	w := newWorld(t)
	var r *memory.Recipient
	var s *slot
	calls := 0
	r = recipient(t, w, options{coverage: asking(func(memory.Coverage) error {
		if calls++; calls == 1 { // takes the lock, and the slot
			return r.Release(s.grantRef, s.coverage(launchC))
		}
		return nil
	})})
	s = w.grant(grantOptions{})
	run(t, r, s, 1)
	if err := r.Release(s.grantRef, s.coverage(launchC)); !errors.Is(err, memory.ErrState) || errors.Is(err, memory.ErrCoverage) {
		t.Fatalf("the second release: %v", err)
	}
	if u := r.Usage(); calls != 2 || u.Accepted != 0 || u.Used.Bytes != 0 {
		t.Fatalf("%d calls, usage %+v", calls, u)
	}
	// The slot's fragment is not taken again: its serial is over.
	if _, err := r.Prepare(s.prepare()); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("a released fragment again: %v", err)
	}
}
