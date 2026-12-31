package exclusion_test

// The second look of the review of a later start (docs/reviews/REVIEW-ad5-later-start.md): the older form of the question. A test with Shows in its name
// passes while the finding is there.

import (
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// The power goes at each write around both questions, the request, the proof and the floor, with an older broker. What left the node is on its disk, no nonce
// is used again, the guest is stopped once, and the attempt or the next one gets its proof, also if the broker is a new one by then.
func TestReviewAPowerCutBetweenTheTwoForms(t *testing.T) {
	for _, x := range []struct{ next, upgraded bool }{{false, false}, {true, false}, {false, true}} {
		t.Run(fmt.Sprint(x.next, x.upgraded), func(t *testing.T) {
			var b *bench
			var c takeover.Case
			var left map[record.Hash]int
			vfstest.Sweep(t, func(t *testing.T, d *vfstest.Cut) {
				b, left = benchOn(t, d), map[record.Hash]int{}
				b.rig.Before = func(_ string, sent any) error {
					if q, ok := sent.(codec.StopQuestion); ok {
						if left[q.Nonce]++; q.LaterStart {
							return errNotRead
						}
					}
					return nil
				}
				c = b.attempt(9)
			}, func(*testing.T, *vfstest.Cut) (err error) {
				for range 3 {
					if _, err = b.step(c); err == nil || takeover.WaitReason(err) == "" && err != nil {
						return err
					}
				}
				return err
			}, func(t *testing.T, _ *vfstest.Cut) {
				b.t, b.rig.T = t, t
				b.open()
				all, err := b.asks.Exchanges(id(9))
				if err != nil {
					t.Fatal(err)
				}
				stored := map[record.Hash]bool{}
				for _, x := range all {
					stored[x.Nonce] = true
				}
				for n := range left {
					if !stored[n] {
						t.Fatal("a question left that is not on the disk")
					}
				}
				if x.upgraded {
					b.rig.Before = nil
				}
				if x.next {
					b.end(9)
					c = b.attempt(10)
				}
				b.finish(c)
				if b.storedAll(c); b.rig.Stops(id(nodeA)) != 1 {
					t.Fatal("stops:", b.rig.Stops(id(nodeA)))
				}
				for n, times := range left {
					if times != 1 {
						t.Fatal("a nonce went", times, "times:", n)
					}
				}
			})
		})
	}
}

// A broker that is an older one now and a new one then, or somebody who forges that word, beside lies, lost replies, cuts, and guests that end and start by themselves:
// nothing that C4 closes runs, and nobody but A is stopped. Behind it one command is enough.
func TestReviewAStormOfBothForms(t *testing.T) {
	older := 0
	for seed := range uint64(60) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			s := newDeaths(t, 7000+seed)
			before := s.rig.Before
			s.rig.Before = func(call string, sent any) error {
				if q, ok := sent.(codec.StopQuestion); ok && !s.calm && s.rnd.IntN(2) == 0 {
					if older++; q.LaterStart || s.rnd.IntN(4) == 0 {
						return errNotRead
					}
				}
				return before(call, sent)
			}
			for range 60 {
				s.safe(s.dies())
			}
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
	if older < 500 {
		t.Fatal(older)
	}
}

// Two questions in a try: the bound of 1024 is reached after half as many tries, one question can come behind it, and then a person is named.
func TestReviewTheBoundOfTheQuestionsWithAnOlderBroker(t *testing.T) {
	b := newBench(t)
	b.rig.Before = func(string, any) error { return errNotRead }
	c := b.attempt(9)
	tries := 0
	for ; tries < 1100; tries++ {
		if _, err := b.step(c); takeover.WaitReason(err) == takeover.NewCommand+id(nodeA).String() {
			break
		} else if takeover.WaitReason(err) != waitA {
			t.Fatal(err)
		}
	}
	all, err := b.asks.Exchanges(id(9))
	if t.Log(tries, "tries,", len(all), "questions"); err != nil || tries != 512 || len(all) != 1024 {
		t.Fatal(err)
	}
}

// Shows: a request about a launch that is over, where the later start is no proof (the host started again since, and the command is no cold one), is sent again at
// each try of C3 and each time refused with one more audit record. Nothing slows that down: the question behind it is paused, and the request is not.
func TestReviewShowsARefusedRequestIsSentAtEachTry(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	b.rig.PowerCut()
	b.rises(nodeA, 12, launch(nodeA, 42))
	audits := func() int {
		all, err := b.rig.Broker.Audit()
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	before, asked := audits(), len(b.rig.Asked)
	const tries = 20
	for range tries {
		b.rig.Clock.Advance(time.Second)
		if _, err := b.exc.Exclude(t.Context(), c, id(nodeA)); takeover.WaitReason(err) != waitA {
			t.Fatal(err)
		}
	}
	t.Log(audits()-before, "audit records and", len(b.rig.Asked)-asked, "questions in", tries, "tries")
	if len(b.rig.Sent) != tries || audits()-before != tries {
		t.Error("cured:", len(b.rig.Sent))
	}
	if b.rig.Stops(id(nodeA)) != 0 {
		t.Error("stopped")
	}
}

// Shows: the way of the runbook for a guest that was fenced before is a grant for new identities, then its end, and then its start. If C3 stops the guest between the
// grant and that start, the stop proves nothing: not by its attestation and not as a recorded one. The takeover waits, with A stopped, until the guest starts as granted.
func TestReviewShowsAStopBehindAGrantProvesNothingBeforeTheStart(t *testing.T) {
	b := newBench(t)
	b.rig.Fence(id(nodeA), b.request(1).Predecessors[0])
	b.rig.Boot(id(nodeA), 12, true)
	b.runs[0].Guest = target(b, nodeA)
	next := exclusiontest.Launch(id(nodeA), 13)
	if err := b.rig.Broker.AuthorizeRecoveryLaunch(t.Context(), target(b, nodeA).VM, next, record.Artifact{Kind: 6, ID: exclusiontest.ID(8, 1), Length: 9, SHA256: record.Hash{8}}); err != nil {
		t.Fatal(err)
	}
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	b.waits(c, 5, waitA, "holds a grant for the later launch")
	if b.rig.Stops(id(nodeA)) != 2 || b.rig.Guest(id(nodeA)).Running { // the first one was the fence before
		t.Fatal("not stopped")
	}
	b.rises(nodeA, 13, launch(nodeA, 43))
	b.finish(b.request(9, launch(nodeA, 43)))
	if b.rig.Stops(id(nodeA)) != 3 {
		t.Fatal("stops")
	}
}
