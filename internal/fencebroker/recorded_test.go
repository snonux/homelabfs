package fencebroker_test

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	jr "git.buetow.org/homelabfs/internal/journal/record"
)

// asker is the node's side: what it asked, and the floor it keeps.
type asker struct {
	*twin
	floor codec.Floor
	drawn byte
}

func newAsker(t *testing.T) *asker {
	t.Helper()
	w := newTwin(t, false)
	w.start(&lifeline{left: -1})
	return &asker{twin: w}
}

// question is a new one of attempt 1 about launch l of the first VM, under the floor.
func (a *asker) question(l codec.NodeLaunch) codec.StopQuestion {
	a.t.Helper()
	req, err := codec.DecodeRequest(a.Request(), codec.Form1)
	if err != nil {
		a.t.Fatal(err)
	}
	a.drawn++
	return codec.StopQuestion{Run: req.Run, Attempt: jr.UUID{1}, Promise: jr.Hash{0xaa}, Nonce: jr.Hash{a.drawn}, Target: codec.Target{VM: a.VM(0), Launch: l},
		Views: a.Views(), Floor: a.floor}
}

func (a *asker) verify(q codec.StopQuestion, answer []byte) (codec.RecordedStop, error) {
	allow := a.Allowlist()
	return codec.VerifyRecordedStop(codec.StopPins{Question: q, AllowlistSHA256: sha256.Sum256(allow), Allowlist: allow}, answer)
}

// proofFloor is the floor of a node that accepted this first proof and no answer yet.
func (a *asker) proofFloor(res fencebroker.Result) codec.Floor {
	a.t.Helper()
	s, err := codec.DecodeAttestation(res.Attestation, codec.Form1)
	if err != nil {
		a.t.Fatal(err)
	}
	return s.Floor()
}

// accepted asks, with an inventory that was not changed since the stop, verifies and
// raises the floor.
func (a *asker) accepted(what string, l codec.NodeLaunch, first fencebroker.Result, revision uint64) []byte {
	a.t.Helper()
	a.Present(l, a.Views()...)
	q := a.question(l)
	answer, err := a.b.RecordedStop(a.t.Context(), q)
	if err != nil {
		a.t.Fatalf("%s: %v", what, err)
	}
	s, err := a.verify(q, answer)
	if err != nil || s.Guard.Revision != revision || s.Proof != first.Ref {
		a.t.Fatalf("%s: revision %d, want %d: %v", what, s.Guard.Revision, revision, err)
	}
	a.floor = s.Floor()
	return answer
}

func (a *asker) refused(what string, l codec.NodeLaunch, want error) {
	a.t.Helper()
	a.Present(l, a.Views()...)
	if answer, err := a.b.RecordedStop(a.t.Context(), a.question(l)); !errors.Is(err, want) || answer != nil {
		a.t.Errorf("%s: %x %v, want %v", what, answer, err, want)
	}
}

func (a *asker) stop(l codec.NodeLaunch, nonce byte) fencebroker.Result {
	a.t.Helper()
	a.Host(false, 0)
	res, err := a.b.Submit(a.t.Context(), a.RequestOn(0, l, nonce))
	if err := completed(res, err); err != nil {
		a.t.Fatal(err)
	}
	return res
}

func (a *asker) grantAgain(l codec.NodeLaunch) {
	a.t.Helper()
	if err := a.AuthorizeAgain(l); err != nil {
		a.t.Fatal(err)
	}
}

func (a *asker) grant(l codec.NodeLaunch) {
	a.t.Helper()
	if err := a.Authorize(l); err != nil {
		a.t.Fatal(err)
	}
}

// The case it is made for, and what becomes of the recovery launches after it: each is
// granted, ends, comes again, is fenced, and none of it changes the word about L.
func TestARecordedStopOutlivesRecoveryLaunches(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	old, one, two := a.Old(0), a.Fresh(1), a.Fresh(2)
	first := a.stop(old, 1)
	a.accepted("after the stop", old, first, 1)
	a.grant(one)
	if err := a.Verify(first); !errors.Is(err, codec.ErrGuard) {
		t.Errorf("Current is less strict than before: %v", err)
	}
	a.accepted("after the grant", old, first, 2)

	// The recovery launch ends by itself and comes again under the same grant. The
	// broker sees neither: no answer about it, and L's stays.
	for range 2 {
		if err := a.b.CheckLaunch(a.VM(0), one); err != nil {
			t.Fatal(err)
		}
		a.accepted("the recovery launch came again", old, first, 2)
		a.refused("about a launch that nobody stopped", one, fencebroker.ErrNotFound)
	}
	if err := a.b.CheckLaunch(a.VM(0), old); !errors.Is(err, fencebroker.ErrInhibited) {
		t.Errorf("L may start again: %v", err)
	}

	second := a.stop(one, 2) // the second revocation
	a.accepted("after the second stop", old, first, 3)
	a.accepted("about the second launch", one, second, 3)

	a.grant(two)
	a.Host(true, 0)
	if res, err := a.b.Submit(t.Context(), a.RequestOn(0, two, 3)); err != nil || res.Outcome != fencebroker.Unknown {
		t.Fatalf("%+v %v", res, err)
	}
	a.refused("about a launch whose stop is unknown", two, fencebroker.ErrNotFound)
	a.accepted("beside an unknown stop", old, first, 5)
}

// A stop that ended UNKNOWN gives no answer, a later completed one of the same launch does,
// although the tombstone names the first request.
func TestARecordedStopNeedsACompletedOne(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.refused("never stopped", a.Old(0), fencebroker.ErrNotFound)
	a.Host(true, 0)
	if res, err := a.b.Submit(t.Context(), a.RequestOn(0, a.Old(0), 1)); err != nil || res.Outcome != fencebroker.Unknown {
		t.Fatalf("%+v %v", res, err)
	}
	a.refused("unknown", a.Old(0), fencebroker.ErrNotFound)
	first := a.stop(a.Old(0), 2)
	a.accepted("completed later", a.Old(0), first, 1)
}

// The question itself: whatever is missing or of something else is refused. An answer
// writes nothing, sends no stop, and is the same for the same question.
func TestWhoMayAskForARecordedStop(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.stop(a.Old(0), 1)
	life := &lifeline{left: -1}
	a.start(life)
	stops := a.Stops()
	for name, c := range map[string]struct {
		change func(*codec.StopQuestion)
		want   error
	}{
		"no run":      {func(q *codec.StopQuestion) { q.Run = jr.UUID{} }, fencebroker.ErrBinding},
		"another run": {func(q *codec.StopQuestion) { q.Run[3]++ }, fencebroker.ErrBinding},
		"no attempt":  {func(q *codec.StopQuestion) { q.Attempt = jr.UUID{} }, fencebroker.ErrBinding},
		"no nonce":    {func(q *codec.StopQuestion) { q.Nonce = jr.Hash{} }, fencebroker.ErrBinding},
		"no promise":  {func(q *codec.StopQuestion) { q.Promise = jr.Hash{} }, fencebroker.ErrBinding},
		"half a floor": {func(q *codec.StopQuestion) {
			q.Floor = codec.RecordedStop{Guard: codec.GuardBinding{Revision: 1}}.Floor()
		}, fencebroker.ErrBinding},
		"views not in order":  {func(q *codec.StopQuestion) { q.Views[0], q.Views[1] = q.Views[1], q.Views[0] }, fencebroker.ErrBinding},
		"one view less":       {func(q *codec.StopQuestion) { q.Views = q.Views[:1] }, codec.ErrViews},
		"one view more":       {func(q *codec.StopQuestion) { q.Views = append(q.Views, jr.UUID{0xff}) }, codec.ErrViews},
		"not enrolled":        {func(q *codec.StopQuestion) { q.Target.VM[3]++ }, fencebroker.ErrTarget},
		"another node":        {func(q *codec.StopQuestion) { q.Target.Launch.Node[3]++ }, fencebroker.ErrTarget},
		"another VM":          {func(q *codec.StopQuestion) { q.Target.VM = a.VM(1) }, fencebroker.ErrTarget},
		"half of the launch":  {func(q *codec.StopQuestion) { q.Target.Launch.Launch[3]++ }, fencebroker.ErrNotFound},
		"another incarnation": {func(q *codec.StopQuestion) { q.Target.Launch.Incarnation[3]++ }, fencebroker.ErrNotFound},
	} {
		q := a.question(a.Old(0))
		c.change(&q)
		if answer, err := a.b.RecordedStop(a.t.Context(), q); !errors.Is(err, c.want) || answer != nil {
			t.Errorf("%s: %x %v", name, answer, err)
		}
	}
	q := a.question(a.Old(0))
	one, err1 := a.b.RecordedStop(a.t.Context(), q)
	two, err2 := a.b.RecordedStop(a.t.Context(), q)
	if err1 != nil || err2 != nil || !bytes.Equal(one, two) {
		t.Errorf("the same question: %v %v", err1, err2)
	}
	if life.puts != 0 || a.Stops() != stops {
		t.Errorf("%d writes, %d stops", life.puts, a.Stops()-stops)
	}
}

// An incident gives no answer, neither while it lasts nor after a person has put the
// tombstone back.
func TestNoRecordedStopAfterAnIncident(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.stop(a.Old(0), 1)
	good := stored(t, a.store)
	guard := fencebroker.TombstonePath(a.VM(0))
	files := stored(t, a.store)
	delete(files, guard)
	a.store = memStore(t, files)
	a.start(&lifeline{left: -1})
	a.refused("tombstone gone", a.Old(0), fencebroker.ErrIncident)
	if _, err := a.b.Submit(t.Context(), a.RequestOn(0, a.Fresh(1), 2)); !errors.Is(err, fencebroker.ErrIncident) {
		t.Fatal(err)
	}
	put(t, a.store, guard, good[guard])
	a.start(&lifeline{left: -1})
	if err := a.b.CheckLaunch(a.VM(0), a.Old(0)); !errors.Is(err, fencebroker.ErrInhibited) {
		t.Fatalf("the records do not agree again: %v", err)
	}
	a.refused("put right by hand", a.Old(0), fencebroker.ErrIncident)
}

// A store set back to an older copy. Alone it is an incident. Together with its copy it
// agrees with itself: before the stop it knows no proof; after it the answer is true about L,
// and only the node's floor shows that a guard was lost.
func TestARecordedStopFromAnOlderStore(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	type both struct{ store, copy map[string][]byte }
	now := func() both { return both{stored(t, a.store), stored(t, a.copy)} }
	back := func(store, copied map[string][]byte) {
		a.store, a.copy = memStore(t, store), memStore(t, copied)
		a.start(&lifeline{left: -1})
	}
	empty := now()
	first := a.stop(a.Old(0), 1)
	stopped := now()
	a.grant(a.Fresh(1))
	granted := now()
	a.accepted("before", a.Old(0), first, 2)
	seen := a.floor
	a.floor = codec.Floor{} // what follows is refused without one too

	back(stopped.store, granted.copy)
	a.refused("the store alone", a.Old(0), fencebroker.ErrIncident)
	back(granted.store, stopped.copy)
	a.refused("the copy alone", a.Old(0), fencebroker.ErrIncident)
	back(empty.store, empty.copy)
	a.refused("before the stop", a.Old(0), fencebroker.ErrNotFound)

	back(stopped.store, stopped.copy)
	a.floor = seen
	lower := func(what string) {
		t.Helper()
		a.refused(what, a.Old(0), fencebroker.ErrHistory)
		// The node finds it by itself too, if the broker answers a question without a floor.
		a.floor = codec.Floor{}
		q := a.question(a.Old(0))
		answer, err := a.b.RecordedStop(t.Context(), q)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if _, err := a.verify(q, answer); err != nil {
			t.Errorf("%s: a node without a floor, the limit in the text: %v", what, err)
		}
		a.floor = seen
		q.Floor = seen
		if _, err := a.verify(q, answer); !errors.Is(err, codec.ErrBinding) {
			t.Errorf("%s: an answer without the node's floor: %v", what, err)
		}
	}
	lower("a lower revision")
	a.grant(a.Fresh(2)) // another history at the same revision
	lower("another tombstone at the same revision")
	a.grant(a.Fresh(3))
	lower("a longer history that lost the first grant")
	back(granted.store, granted.copy)
	a.accepted("the right one again", a.Old(0), first, 2)
}

// An answer that was kept shows nothing later: not to a new question, another attempt or
// beside a newer floor, and it is no proof of another kind.
func TestAKeptAnswerIsNotTakenLater(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	first := a.stop(a.Old(0), 1)
	q := a.question(a.Old(0))
	kept, err := a.b.RecordedStop(a.t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.verify(a.question(a.Old(0)), kept); !errors.Is(err, codec.ErrBinding) {
		t.Errorf("a new nonce: %v", err)
	}
	other := q
	other.Attempt[0]++
	if _, err := a.verify(other, kept); !errors.Is(err, codec.ErrBinding) {
		t.Errorf("another attempt: %v", err)
	}
	other = q
	other.Promise[0]++
	if _, err := a.verify(other, kept); !errors.Is(err, codec.ErrBinding) {
		t.Errorf("another promise: %v", err)
	}
	a.grant(a.Fresh(1))
	a.accepted("the present one", a.Old(0), first, 2)
	q.Floor = a.floor
	if _, err := a.verify(q, kept); !errors.Is(err, codec.ErrBinding) {
		t.Errorf("the same question under a newer floor: %v", err)
	}
}

// Attempts that ask at once, beside a grant and a second stop: each gets an answer of its own
// or a refusal, and no attempt can use another's.
func TestAttemptsThatAskAtOnce(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.stop(a.Old(0), 1)
	a.Host(false, 0)
	const attempts, each = 6, 20
	questions, answers := make([]codec.StopQuestion, attempts*each), make([][]byte, attempts*each)
	for i := range questions {
		questions[i] = a.question(a.Old(0))
		questions[i].Attempt = jr.UUID{byte(i%attempts) + 1}
	}
	var all sync.WaitGroup
	for n := range attempts {
		all.Go(func() {
			for i := n; i < len(questions); i += attempts {
				var err error
				if answers[i], err = a.b.RecordedStop(a.t.Context(), questions[i]); err != nil {
					t.Errorf("question %d: %v", i, err)
				}
			}
		})
	}
	all.Go(func() {
		if err := a.Authorize(a.Fresh(1)); err != nil {
			t.Error(err)
		}
		if err := completed(a.b.Submit(t.Context(), a.RequestOn(0, a.Fresh(1), 2))); err != nil {
			t.Error(err)
		}
	})
	all.Wait()
	for i, answer := range answers {
		if s, err := a.verify(questions[i], answer); err != nil || s.Guard.Revision < 1 || s.Guard.Revision > 3 {
			t.Errorf("question %d: %+v %v", i, s.Guard, err)
		}
		if _, err := a.verify(questions[i], answers[(i+1)%len(answers)]); !errors.Is(err, codec.ErrBinding) {
			t.Errorf("question %d with the next one's answer: %v", i, err)
		}
	}
}

// The broker is killed at each write of a stop, a grant and a second stop, before and after it
// landed. The next one answers about L only if L's stop is complete, no operation is open and
// L cannot start.
func TestRecordedStopAfterAKillAtEveryWrite(t *testing.T) {
	t.Parallel()
	answered, refused := 0, 0
	for _, after := range []bool{false, true} {
		for kill := 0; ; kill++ {
			a := newAsker(t)
			life := &lifeline{left: kill, after: after}
			a.start(life)
			a.Host(false, 0)
			_, err := a.b.Submit(t.Context(), a.RequestOn(0, a.Old(0), 1))
			if err == nil {
				if err = a.Authorize(a.Fresh(1)); err == nil {
					a.Host(false, 0)
					_, err = a.b.Submit(t.Context(), a.RequestOn(0, a.Fresh(1), 2))
				}
			}
			if err == nil {
				break // no write was left to be killed at
			}
			a.start(&lifeline{left: -1})
			q := a.question(a.Old(0))
			answer, err := a.b.RecordedStop(a.t.Context(), q)
			if err != nil {
				refused++
				continue
			}
			answered++
			if _, err := a.verify(q, answer); err != nil {
				t.Errorf("kill %d (%v): %v", kill, after, err)
			}
			if err := a.b.CheckLaunch(a.VM(0), a.Old(0)); !errors.Is(err, fencebroker.ErrInhibited) {
				t.Errorf("kill %d (%v): answered, and L may start: %v", kill, after, err)
			}
			if err := a.Authorize(a.Fresh(3)); err != nil {
				t.Errorf("kill %d (%v): answered beside an open operation: %v", kill, after, err)
			}
		}
	}
	if answered < 4 || refused < 20 {
		t.Errorf("%d answered, %d refused", answered, refused)
	}
}
