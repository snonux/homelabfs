package fencebroker_test

// A launch that is over because its guest was started again (docs/spec/Takeover/04-rc14-rc15-rc04-accept-loss.md, "A later start of the guest").

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	jr "git.buetow.org/homelabfs/internal/journal/record"
)

// newRestarter is the asker of an ordinary takeover: it takes a later start of the guest, and no restart of the host.
func newRestarter(t *testing.T) *rebooter {
	t.Helper()
	r := newRebooter(t)
	r.cold, r.later = false, true
	return r
}

// provesBy: l is over by the start of next, which is audit record n.
func (r *rebooter) provesBy(what string, l, seen, next codec.NodeLaunch, n uint64) codec.RecordedStop {
	r.t.Helper()
	k := machine(1, 1)
	s := r.proves(what, l, seen, k, k)
	if s.Succession.Next != n || s.Succession.By != next || s.Succession.Started >= n {
		r.t.Fatalf("%s: %+v, want audit %d", what, s.Succession, n)
	}
	return s
}

// The case it is made for: a guest was never fenced, ended by itself with nobody there, and started again in the same boot of the host. Each launch but the
// last one is over, and nobody is stopped.
func TestALaterStartEndsALaunch(t *testing.T) {
	t.Parallel()
	r := newRestarter(t)
	first, second, third := r.Old(0), r.Fresh(1), r.Fresh(2)
	r.starts(first)
	r.starts(first) // the same launch once more is no other one
	r.denies("alone", first, first, fencebroker.ErrNotFound, "no later start")
	r.starts(second)
	r.provesBy("the first", first, second, second, 3)
	r.Runs(0, true) // the present launch
	r.provesBy("beside the guest that runs", first, second, second, 3)
	r.denies("the one that runs", second, second, fencebroker.ErrNotFound, "no later start")
	r.refused("not asked for", first, fencebroker.ErrNotFound)
	r.starts(third)
	r.provesBy("the first by the one right behind it", first, third, second, 3)
	r.provesBy("the second", second, third, third, 4)
	r.cold = true
	r.provesBy("at a cold start", second, third, third, 4)
	r.later = false
	r.denies("a cold start of an older node", second, third, fencebroker.ErrNotFound, "present boot")
	if r.Stops() != 0 {
		t.Error("a guest was stopped")
	}
}

// A question takes what it says. In the next boot a restart of the host is the proof, and only a cold start takes that.
func TestALaterStartIsOfThePresentBoot(t *testing.T) {
	t.Parallel()
	r := newRestarter(t)
	first, second := r.Old(0), r.Fresh(1)
	r.starts(first)
	r.starts(second)
	r.boots(machine(1, 2))
	r.denies("both in the boot before", first, second, fencebroker.ErrNotFound, "boot before")
	third := r.Fresh(2)
	r.starts(third)
	r.denies("the later start in another boot", second, third, fencebroker.ErrNotFound, "boot before")
	r.cold = true
	for _, l := range []codec.NodeLaunch{first, second} {
		if s := r.proves("at a cold start", l, third, machine(1, 1), machine(1, 2)); s.Succession.Next != 0 {
			t.Errorf("%+v", s.Succession)
		}
	}
	r.denies("the one of this boot", third, third, fencebroker.ErrNotFound, "present boot")
}

// Once another launch of the guest was started, no launch from before it starts again: not by itself, not with one identity of it, not by a grant, in
// whatever order an older guard recorded them. Else it could come back behind its proof.
func TestALaunchHasOneTurn(t *testing.T) {
	t.Parallel()
	r := newRestarter(t)
	first, second := r.Old(0), r.Fresh(1)
	mixed := []codec.NodeLaunch{r.Fresh(3), r.Fresh(4)}
	mixed[0].Launch, mixed[1].Incarnation = first.Launch, first.Incarnation
	r.starts(first)
	r.starts(second)
	never := func(what string, ls ...codec.NodeLaunch) {
		t.Helper()
		for _, l := range ls {
			if err := r.b.RecordStart(r.VM(0), l); !errors.Is(err, fencebroker.ErrInhibited) {
				t.Errorf("%s: %v starts: %v", what, l.Launch, err)
			}
			if err := r.b.CheckLaunch(r.VM(0), l); !errors.Is(err, fencebroker.ErrInhibited) {
				t.Errorf("%s: %v is permitted: %v", what, l.Launch, err)
			}
		}
	}
	never("behind another one", append(mixed, first)...)
	r.starts(second)
	r.provesBy("and it is over", first, second, second, 2)

	r.stop(second, 1)
	if err := r.Authorize(first); !errors.Is(err, fencebroker.ErrInhibited) {
		t.Error("a grant that no guard would take:", err)
	}
	never("fenced", first, second)

	r = newRestarter(t)
	for _, l := range []codec.NodeLaunch{first, second, first} { // an older guard let the first one come back
		r.put(fencebroker.PutStart(r.store, r.VM(0), l, machine(1, 1)))
	}
	never("behind an older guard", first, second)
	for _, l := range []codec.NodeLaunch{first, second} {
		r.denies("by an older guard", l, first, fencebroker.ErrNotFound, "no later start")
	}
	third := r.Fresh(2)
	r.starts(third)
	r.provesBy("the first", first, third, third, 4)
	r.provesBy("the second", second, third, third, 4)
}

// Nothing is proven where a fact is missing. What a stop can still settle is ErrNotFound, and then C3 may have one ordered; all else a person sees to.
func TestNoEndByALaterStartWithoutEachFact(t *testing.T) {
	t.Parallel()
	errKernel, both := errors.New("no such sysctl"), func(r *rebooter) { r.starts(r.Old(0)); r.starts(r.Fresh(1)) }
	in := func(k fencebroker.Kernel) func(*rebooter) {
		return func(r *rebooter) { r.starts(r.Old(0)); r.put(fencebroker.RecordStart(r.store, r.VM(0), r.Fresh(1), k)) }
	}
	for name, c := range map[string]struct {
		do   func(*rebooter)
		want error
		says string
	}{
		"no record of the start": {func(r *rebooter) { r.starts(r.Fresh(1)) }, fencebroker.ErrNotFound, "no start of launch"},
		"only an older guard": {func(r *rebooter) {
			r.starts(r.Old(0))
			r.put(fencebroker.PutStart(r.store, r.VM(0), r.Fresh(1), machine(1, 1)))
		}, fencebroker.ErrNotFound, "no later start"},
		"another guest": {func(r *rebooter) {
			r.starts(r.Old(0))
			r.put(fencebroker.PutStart(r.store, r.VM(1), r.Old(1), machine(1, 1)))
			r.put(r.b.RecordStart(r.VM(1), codec.NodeLaunch{Node: r.Old(1).Node, Incarnation: jr.UUID{5}, Launch: jr.UUID{6}}))
			r.starts(r.Old(0))
		}, fencebroker.ErrNotFound, "no later start"},
		"another machine":                  {func(r *rebooter) { both(r); r.boots(machine(2, 1)) }, fencebroker.ErrHistory, "another machine"},
		"a later start on another machine": {in(machine(2, 1)), fencebroker.ErrHistory, "another boot or machine"},
		"a later start in another boot":    {in(machine(1, 7)), fencebroker.ErrHistory, "another boot or machine"},
		"the kernel says nothing": {func(r *rebooter) {
			both(r)
			r.Says(func() (fencebroker.Kernel, error) { return fencebroker.Kernel{}, errKernel })
			r.start(&lifeline{left: -1})
		}, errKernel, ""},
		"nobody asks the kernel": {func(r *rebooter) { both(r); r.Says(nil); r.start(&lifeline{left: -1}) }, fencebroker.ErrNotFound, "does not ask the kernel"},
		"an incident since":      {func(r *rebooter) { both(r); r.put(fencebroker.PutIncident(r.store, r.VM(0))) }, fencebroker.ErrIncident, "after the start"},
		"an incident between the two": {func(r *rebooter) {
			r.starts(r.Old(0))
			r.put(fencebroker.PutIncident(r.store, r.VM(0)))
			r.starts(r.Fresh(1))
		}, fencebroker.ErrIncident, "after the start"},
		"an open operation": {func(r *rebooter) {
			both(r)
			r.start(&lifeline{left: 5})
			_, _ = r.b.Submit(r.t.Context(), r.RequestOn(0, r.Fresh(1), 1))
			r.start(&lifeline{left: -1})
		}, fencebroker.ErrConflict, "open operation"},
		"an old look": {func(r *rebooter) { both(r); r.starts(r.Fresh(2)) }, fencebroker.ErrCollateral, "started last"},
	} {
		r := newRestarter(t)
		c.do(r)
		r.denies(name, r.Old(0), r.Fresh(1), c.want, c.says)
	}
}

// The last launch can be stopped still, whatever else is wrong, so C3 has to hear that no later start is there.
func TestTheLastLaunchHasNoLaterStart(t *testing.T) {
	t.Parallel()
	r := newRestarter(t)
	r.starts(r.Old(0))
	r.put(fencebroker.PutIncident(r.store, r.VM(0)))
	r.denies("an incident of a launch that nothing followed", r.Old(0), r.Old(0), fencebroker.ErrNotFound, "no later start")
}

// The host is asked last. A guest that is there is the present launch. With a permit or an open configuration it can be anything.
func TestTheHostIsAskedForALaterStart(t *testing.T) {
	t.Parallel()
	type standing = fencebroker.Standing
	for name, c := range map[string]struct {
		do   func(*standing)
		says string
	}{
		"another boot": {func(s *standing) { s.HostBoot = machine(1, 2).Boot }, "is of boot"},
		"a permit":     {func(s *standing) { s.NoPermit = false }, "permit"},
		"an open one":  {func(s *standing) { s.Closed = false }, "not closed"},
		"a guest":      {func(s *standing) { s.NoProcess, s.NoContext = false, false }, ""},
	} {
		r := newRestarter(t)
		r.starts(r.Old(0))
		r.starts(r.Fresh(1))
		r.Stands(func(s standing) (standing, error) { c.do(&s); return s, nil })
		if c.says == "" {
			r.provesBy(name, r.Old(0), r.Fresh(1), r.Fresh(1), 2)
		} else {
			r.denies(name, r.Old(0), r.Fresh(1), fencebroker.ErrStanding, c.says)
		}
		if r.Looks() != 1 {
			t.Errorf("%s: asked %d times", name, r.Looks())
		}
	}
}

// The guard dies in the write of the next start. If the record did not land, nothing is proven and the launch can start again. If it did, though
// nobody was told, the launch is over and stays so.
func TestAGuardThatDiesInTheRecordOfAStart(t *testing.T) {
	t.Parallel()
	for _, landed := range []bool{false, true} {
		r := newRestarter(t)
		first, second := r.Old(0), r.Fresh(1)
		r.starts(first)
		r.start(&lifeline{left: 0, after: landed})
		if err := r.b.RecordStart(r.VM(0), second); !errors.Is(err, errKilled) {
			t.Fatal(err)
		}
		r.start(&lifeline{left: -1})
		if landed {
			r.provesBy("landed", first, second, second, 2)
		} else {
			r.denies("lost", first, first, fencebroker.ErrNotFound, "no later start")
		}
		if err := r.b.RecordStart(r.VM(0), first); landed != errors.Is(err, fencebroker.ErrInhibited) || !landed && err != nil {
			t.Errorf("landed %v: %v", landed, err)
		}
	}
}

// A stop that proves nothing is no obstacle, as a person gave its proof up and the guest got a grant: the next start of the guard says that the guest
// was down. One that proves the end is named first.
func TestALaterStartBehindAStop(t *testing.T) {
	t.Parallel()
	r := newRestarter(t)
	first, second, third := r.Old(0), r.Fresh(1), r.Fresh(2)
	r.starts(first)
	r.unknownStop(first, 1)
	r.giveUp(first)
	r.grant(second)
	r.denies("a grant is no start", first, second, fencebroker.ErrNotFound, "no later start")
	r.starts(second)
	if s, err := r.ended(first, second); err != nil || s.Guard.Revision != 2 || s.Succession.By != second {
		t.Fatalf("%+v, %v", s, err)
	}
	r.Host(false, 0)
	res := r.stop(second, 2)
	r.grant(third)
	r.starts(third)
	if s, err := r.ended(second, third); err != nil || s.Proof != res.Ref || s.Succession != (codec.Succession{}) {
		t.Fatalf("%+v, %v", s, err)
	}
}

// What the node accepted has to be in the records, however long they are by now.
func TestAStoreFromBeforeALaterStartIsRefused(t *testing.T) {
	t.Parallel()
	r := newRestarter(t)
	first := r.Old(0)
	r.starts(first)
	before := copyOf(t, r.store)
	r.starts(r.Fresh(1))
	r.provesBy("first", first, r.Fresh(1), r.Fresh(1), 2)
	r.store = before
	r.start(&lifeline{left: -1})
	r.denies("put back", first, first, fencebroker.ErrNotFound, "no later start")
	r.starts(r.Fresh(2))
	r.starts(r.Fresh(3))
	r.denies("put back and gone on", first, r.Fresh(3), fencebroker.ErrHistory, "does not hold")
}

// The bytes of an old record of a start stay, and the new one differs in its kind alone. A build that knows only the old kind refuses the store.
func TestTheRecordOfAStartInTurn(t *testing.T) {
	t.Parallel()
	const kind = 8 // behind the magic and the length of the frame, and the number
	var raw [2]string
	for i := range raw {
		r := newRestarter(t)
		if i == 0 {
			r.put(fencebroker.PutStart(r.store, r.VM(0), r.Old(0), machine(1, 1)))
		} else {
			r.starts(r.Old(0))
		}
		b, err := r.store.Get("audit/00000000000000000001.bin")
		if err != nil {
			t.Fatal(err)
		}
		raw[i] = string(b[:len(b)-4])
	}
	at := -1
	for i := range raw[0] {
		if raw[0][i] != raw[1][i] {
			if at >= 0 {
				t.Fatal("two bytes differ:", at, i)
			}
			at = i
		}
	}
	if at < kind || raw[0][at] != 11 || raw[1][at] != 12 || fencebroker.EventStarted != 11 || fencebroker.EventStartedInTurn != 12 {
		t.Fatal(at, len(raw[0]), len(raw[1]))
	}
}

// Any order of starts, ends, restarts of the host, stops, grants and permits that were left, with a store that is put back or not: no launch is called over
// while it runs. With no store put back, none runs again once a later start called it over.
func TestNoLaunchComesBackBehindItsProof(t *testing.T) {
	t.Parallel()
	for putBacks := range 3 {
		signed := 0
		for seed := range uint64(250) {
			r := newReality(t, seed, putBacks)
			r.cold, r.later = seed%2 == 0, true
			over := map[codec.NodeLaunch]bool{}
			for range 20 {
				r.step()
				if putBacks == 0 && r.runs != nil && over[*r.runs] {
					t.Fatalf("seed %d: a launch runs that was called over: %v", seed, r.did)
				}
				r.asks()
				for _, l := range r.pool {
					r.floor = codec.Floor{}
					if s, err := r.ended(l, r.last); err == nil && s.Succession.Next != 0 {
						over[l] = true
						signed++
					}
				}
			}
			if r.lied > 0 {
				t.Fatalf("seed %d, %d put back: %v", seed, putBacks, r.did)
			}
		}
		if signed < 200 {
			t.Fatalf("%d put back: only %d by a later start", putBacks, signed)
		}
		t.Log(putBacks, "put back:", signed, "by a later start, none false")
	}
}
