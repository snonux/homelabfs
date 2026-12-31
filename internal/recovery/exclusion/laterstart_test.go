package exclusion_test

// C3 about a guest that ended by itself and was started again (task ad5; docs/spec/Takeover/04-rc14-rc15-rc04-accept-loss.md, "A later start of
// the guest"). No command says that anything was cold.

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// ends: the guest of a node panics or loses its power, nobody saw it, and the launch guard starts it again as launch n with a daemon in it.
func (b *bench) endsAndRises(node, n byte, daemon record.Launch) {
	g := b.rig.Guest(id(node))
	g.Running, g.Unseen = false, true
	b.rises(node, n, daemon)
}

// withC is c with l as the C of the pair.
func withC(c takeover.Case, l record.Launch) takeover.Case {
	c.Pair[1], c.Successors[0].PartnerIncarnation = l, l.Incarnation
	return c
}

// ordinary: each question takes a later start of the guest, and none a restart of the host.
func (b *bench) ordinary() {
	b.t.Helper()
	if len(b.rig.Asked) == 0 || slices.ContainsFunc(b.rig.Asked, func(q codec.StopQuestion) bool { return q.HostBoot || !q.LaterStart }) {
		b.t.Fatal("asked for something else")
	}
}

// The guest of C or of B was started again before A was lost. The first launch is over by that, and only A is stopped. The next attempt, a later
// process of the node and the question of I5 all have it.
func TestAnEarlierGuestOfThePairIsOver(t *testing.T) {
	b := newBench(t)
	b.endsAndRises(nodeC, 14, newC)
	c := withC(b.attempt(9, daemonC), newC)
	b.finish(c)
	b.counts(2, 1, 1)
	b.ordinary()
	ev, err := b.again(c)
	if err != nil || len(ev) != 2 {
		t.Fatal(ev, err)
	}
	b.open()
	if ok, err := b.exc.Verify(t.Context(), c.Attempt, record.UUID{}, ev); err != nil || !ok {
		t.Fatal(ok, err)
	}
	b.end(9)
	b.endsAndRises(nodeC, 15, launch(nodeC, 45))
	c = withC(b.attempt(10, daemonC, newC), launch(nodeC, 45))
	b.finish(c)
	if b.ordinary(); b.rig.Stops(id(nodeA)) != 1 || len(b.closed(c)) != len(c.Open) {
		t.Fatal("stops or open launches")
	}
}

// Two launches of A's guest, whichever comes first in the records: the first is over by the start of the second, and that one is stopped, once.
func TestTwoLaunchesOfAAndNoRecordedStop(t *testing.T) {
	for _, turned := range []bool{false, true} {
		b := newBench(t)
		newA := launch(nodeA, 42)
		b.endsAndRises(nodeA, 12, newA)
		if turned {
			slices.Reverse(b.runs)
		}
		c := b.attempt(9, newA)
		if ev := b.finish(c); len(ev) != 2 {
			t.Fatal(ev)
		}
		if len(b.rig.Sent) != 1 || decoded(t, b.rig.Sent[0]).Target != target(b, nodeA) || b.rig.Stops(id(nodeA)) != 1 {
			t.Fatal(turned, len(b.rig.Sent), "requests")
		}
		b.ordinary()
	}
}

// The guest of A starts again behind the close, where its daemon gets no join record: the launch that joined is not closed before the present one is, which is
// stopped. Its stale record could else hide a daemon that runs.
func TestALaterGuestOfAThatNobodyJoined(t *testing.T) {
	b := newBench(t)
	was := target(b, nodeA)
	a := b.rig.Guest(id(nodeA))
	a.Running, a.Unseen = false, true
	b.rig.Boot(id(nodeA), 12, false)
	c := b.attempt(9)
	b.rig.Refuse = errAway
	b.waits(c, 3, waitA, "which no join record names")
	if b.provenIn(c, was) {
		t.Fatal("closed while its guest is in a launch that nobody knows")
	}
	b.rig.Refuse = nil
	b.finish(c)
	if !b.provenIn(c, was) || !b.provenIn(c, target(b, nodeA)) || a.Running || b.rig.Stops(id(nodeA)) != 1 {
		t.Fatal("A's guest runs, or was stopped twice")
	}
}

// A request that is stored is refused or ends UNKNOWN, as its guest is in the next launch already. The first is over by that, and the second is stopped.
func TestAStoredRequestIsOvertakenByAStart(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	newA := launch(nodeA, 42)
	b.endsAndRises(nodeA, 12, newA)
	c = b.request(9, newA)
	b.finish(c)
	if b.rig.Guest(id(nodeA)).Running || !b.provenIn(c, target(b, nodeA)) {
		t.Fatal("A runs")
	}
}

// The broker refuses such a request before it revokes anything. So the guest that runs keeps its permission, and the end of the one before is proven in the
// same try.
func TestAnOvertakenRequestRevokesNothing(t *testing.T) {
	b := newBench(t)
	was := target(b, nodeA)
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	newA := launch(nodeA, 42)
	b.endsAndRises(nodeA, 12, newA)
	b.rig.Refuse = errAway
	c = b.request(9, newA)
	if _, err := b.step(c); err == nil || !b.provenIn(c, was) {
		t.Fatal(err)
	}
	now := target(b, nodeA)
	if err := b.rig.Broker.CheckLaunch(now.VM, now.Launch); err != nil || b.rig.Stops(id(nodeA)) != 0 {
		t.Fatal(err)
	}
	b.rig.Refuse = nil
	b.finish(c)
	if len(b.rig.Sent) != 2 || b.rig.Stops(id(nodeA)) != 1 {
		t.Fatal(len(b.rig.Sent), "requests")
	}
}

// What the records do not say is not proven: with an older guard no stop proves both launches of A, and one of the pair waits for a recorded stop.
func TestALaterStartThatProvesNothing(t *testing.T) {
	for name, x := range map[string]struct {
		do    func(*bench)
		waits string
		says  string
	}{
		"C, by an older guard": {func(b *bench) { b.rig.Forget(); b.endsAndRises(nodeC, 14, newC) }, waitC, "no start of launch"},
		"C, in another boot":   {func(b *bench) { b.rig.PowerCut(); b.endsAndRises(nodeC, 14, newC) }, waitC, "only at a cold start"},
		"C, by a look from before": {func(b *bench) {
			b.endsAndRises(nodeC, 14, newC)
			b.rig.Guest(id(nodeC)).Target.Launch = exclusiontest.Launch(id(nodeC), 99)
		}, waitC, "look anew"},
		"C, beside a permit": {func(b *bench) { b.endsAndRises(nodeC, 14, newC); b.rig.Guest(id(nodeC)).Permit = true }, waitC, "a permit of the launch guard"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			x.do(b)
			b.waits(withC(b.attempt(9, daemonC), newC), 2, x.waits, x.says)
			b.counts(2, 0, 0)
			b.ordinary()
		})
	}
	b := newBench(t)
	b.rig.Forget()
	newA := launch(nodeA, 42)
	b.endsAndRises(nodeA, 12, newA)
	b.waits(b.attempt(9, newA), 3, waitA, "no stop proves both")
	b.counts(len(b.rig.Asked), 0, 0)
}

// dies is what the storms before do not have: a guest of A that ends by itself, and one that the guard starts again though nobody saw the end.
func (s *storm) dies() string {
	g := s.rig.Guest(id(nodeA))
	switch s.rnd.IntN(6) {
	case 0:
		if g.Running {
			g.Running, g.Unseen = false, true
		}
		return "it ends unseen"
	case 1:
		if s.life++; !g.Running && s.life < 200 && s.rig.Broker.CheckLaunch(g.Target.VM, exclusiontest.Launch(id(nodeA), s.life)) == nil {
			s.rig.Boot(id(nodeA), s.life, false)
			if s.rnd.IntN(4) > 0 { // else its daemon came too late to join
				s.daemon()
			}
		}
		return "the guard starts it"
	}
	return s.twist()
}

// revives is what a person does about a guest that is down and whose end nobody saw: the guard starts it again. If its stop ended UNKNOWN, the broker wants to
// hear first that this proof is given up.
func (s *storm) revives() {
	g := s.rig.Guest(id(nodeA))
	if g.Running || !g.Unseen {
		return
	}
	s.life++
	s.rig.Clock.Advance(time.Hour)
	b, l := s.rig.Broker, exclusiontest.Launch(id(nodeA), s.life)
	grant := func() error {
		if b.CheckLaunch(g.Target.VM, l) == nil {
			return nil
		}
		return b.AuthorizeRecoveryLaunch(s.t.Context(), g.Target.VM, l, record.Artifact{Kind: 6, ID: exclusiontest.ID(8, s.life), Length: 9, SHA256: record.Hash{8, s.life}})
	}
	err := b.EndExpired(s.t.Context())
	if err == nil {
		err = grant()
	}
	if errors.Is(err, fencebroker.ErrUnproven) {
		for n := range s.life { // the broker takes it for the launch that was revoked last
			if b.GiveUpProof(s.t.Context(), g.Target.VM, exclusiontest.Launch(id(nodeA), n), "a person") == nil {
				break
			}
		}
		err = grant()
	}
	if err != nil {
		s.t.Fatal(err)
	}
	s.rig.Boot(id(nodeA), s.life, false)
	s.daemon()
}

// newDeaths is a storm with a broker that runs already.
func newDeaths(t *testing.T, seed uint64) *storm {
	s := newStorm(t, seed)
	if _, err := s.rig.Run(t.Context(), id(8), codec.Target{}); err != nil {
		t.Fatal(err)
	}
	return s
}

// byNext counts the answers by a later start.
func (s *storm) byNext() (n int) {
	for _, raw := range s.said {
		if a, err := codec.OpenRecordedStop(raw, s.rig.Key.Public().(ed25519.PublicKey)); err == nil && a.Succession.Next != 0 {
			n++
		}
	}
	return n
}

// Whatever comes together, nothing that C4 closes runs, and nobody but A is stopped. Behind it one command is enough, once
// a guest that is down with its end unseen was started again.
func TestAStormOfGuestsThatEndByThemselves(t *testing.T) {
	by := 0
	for seed := range uint64(40) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			s := newDeaths(t, 3000+seed)
			for range 60 {
				s.safe(s.dies())
			}
			by += s.byNext()
			s.calm = true
			s.rig.Guest(id(nodeA)).Hangs = false
			s.revives()
			s.reopen()
			if err := s.command(); err != nil {
				t.Fatal("one command does not help: ", err)
			}
			s.safe("calm")
		})
	}
	if by < 20 {
		t.Fatalf("%d answers by a later start: the test tests nothing", by)
	}
}

// The same with a store of the broker and the guard that is put back together with its copy, at any time.
func TestAStormOfLaterStartsInStoresThatWerePutBack(t *testing.T) {
	by := 0
	for seed := range uint64(40) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			s := newDeaths(t, 4000+seed)
			kept := []exclusiontest.Kept{s.rig.Keep()}
			for range 60 {
				switch s.rnd.IntN(14) {
				case 0:
					kept = append(kept, s.rig.Keep())
				case 1:
					s.rig.PutBack(kept[s.rnd.IntN(len(kept))])
					s.safe("put back")
				default:
					s.safe(s.dies())
				}
			}
			by += s.byNext()
		})
	}
	if by < 20 {
		t.Fatalf("%d answers by a later start: the test tests nothing", by)
	}
}
