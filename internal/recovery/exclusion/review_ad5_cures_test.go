package exclusion_test

// Attacks of the review of the cures of T10 (docs/reviews/REVIEW-ad5-t10.md, "The cures"). A test with Shows in its name
// passes while its finding is there.

import (
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// twist is what the storm of the first review did not have: a request that the network delivers again much later, also behind
// a new launch of the guest, and stops that a person has recorded beside every attempt. The recorded stop that is asked for
// behind an attestation may then be of anybody.
func (s *storm) twist() string {
	switch s.rnd.IntN(8) {
	case 0:
		if n := len(s.rig.Sent); n > 0 {
			_, _ = s.rig.Broker.Submit(s.t.Context(), s.rig.Sent[s.rnd.IntN(n)])
		}
		return "a late request"
	case 1:
		if g := s.rig.Guest(id(nodeA)); g.Running && !g.Hangs && s.life < 200 {
			s.rig.Fence(id(nodeA), s.c.Predecessors[0])
		}
		return "a stop by a person"
	}
	return s.once()
}

// Late requests and foreign stops: nothing that C4 closes runs, nobody but A is stopped, and one calm command is enough.
func TestReviewCuresStormOfLateAndForeignStops(t *testing.T) {
	for seed := range uint64(30) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			s := newStorm(t, 1000+seed)
			for range 60 {
				s.safe(s.twist())
			}
			s.calm = true
			s.rig.Guest(id(nodeA)).Hangs = false
			s.reopen()
			if err := s.command(); err != nil {
				t.Fatal("one command does not help: ", err)
			}
			s.safe("calm")
			if len(s.closed(s.c)) != len(s.c.Open) {
				t.Fatal("C3 is through and C4 is not")
			}
		})
	}
}

// The same with a store of the broker that is put back together with its copy, at any time. Nothing has to go on then, but
// what C4 closes is over.
func TestReviewCuresStormOfStoresThatWerePutBack(t *testing.T) {
	back := 0
	for seed := range uint64(30) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			s := newStorm(t, 2000+seed)
			kept := []exclusiontest.Kept{s.rig.Keep()}
			for range 60 {
				did := ""
				switch s.rnd.IntN(12) {
				case 0:
					kept = append(kept, s.rig.Keep())
				case 1:
					if s.rig.Broker == nil {
						continue // it has no plan yet
					}
					s.rig.PutBack(kept[s.rnd.IntN(len(kept))])
					did = "put back"
					back++
				default:
					did = s.twist()
				}
				s.safe(did)
			}
		})
	}
	if back < 40 {
		t.Fatalf("%d stores put back: the test tests nothing", back)
	}
}

// The floor is of a stop that the broker forgot, as its store and copy were put back, and the host too: A runs again. The next
// stop comes to the very same revision. Its attestation does not raise the floor, and the recorded stop that is asked for
// instead is refused for the same floor. So the sign of the store that was put back is not lost by the cure of finding 1.
func TestReviewCuresAForgottenStopIsNoWayRoundTheFloor(t *testing.T) {
	b := newBench(t)
	if _, err := b.rig.Run(t.Context(), id(8), codec.Target{}); err != nil { // the broker runs, and has recorded nothing
		t.Fatal(err)
	}
	kept := b.rig.Keep()
	b.finish(b.attempt(9))
	b.end(9)
	b.rig.PutBack(kept)
	b.rig.Guest(id(nodeA)).Running = true
	c := b.attempt(10)
	b.waits(c, 1, waitA, "is stored")
	b.waits(c, 12, waitA, "does not raise the floor")
	b.waits(c, 1, waitA, "the store does not hold what the node accepted")
	if b.rig.Stops(id(nodeA)) != 2 || len(b.closed(c)) != 0 {
		t.Fatal(b.rig.Stops(id(nodeA)), b.closed(c))
	}
}

// A request that is stored and did not reach the broker, and then a person has the stop recorded: the broker refuses the request
// for good, and has a recorded stop of this very launch. While nobody answers only the request goes, and behind the refusal the recorded stop is
// asked for, which ends it. (K3; the test had Shows in its name.)
func TestReviewCuresARefusedRequestHidesNoRecordedStop(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	b.rig.Before = func(call string, _ any) error {
		if call == "submit" {
			return errAway
		}
		return nil
	}
	asked := len(b.rig.Asked)
	b.waits(c, 2, waitA, "did not say")
	if len(b.rig.Asked) != asked {
		t.Fatal("a question beside a request that can be under way")
	}
	b.rig.Before = nil
	b.rig.Fence(id(nodeA), c.Predecessors[0])
	b.finish(c)
	if len(b.rig.Asked) != asked+1 || len(b.rig.Sent) != 1 || b.rig.Stops(id(nodeA)) != 1 {
		t.Fatal(len(b.rig.Asked), "questions,", len(b.rig.Sent), "requests,", b.rig.Stops(id(nodeA)), "stops")
	}
}

// The broker refuses the request, and it knows no stop: as when the plan of the run is not there yet. Nothing else is ordered, however often it says so,
// and the same request goes on once it is taken.
func TestARefusedRequestIsNoReasonForAnotherOne(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	b.rig.Before = func(call string, _ any) error {
		if call == "submit" {
			return exclusion.ErrRefused
		}
		return nil
	}
	b.waits(c, 5, waitA, "answered with an error")
	if all, err := b.asks.Exchanges(c.Attempt); err != nil || slices.ContainsFunc(all[1:], func(x participant.Exchange) bool { return !x.Question && x.Nonce != all[1].Nonce }) {
		t.Fatal("another request:", err)
	}
	b.rig.Before = nil
	b.finish(c)
	if b.rig.Stops(id(nodeA)) != 1 || len(b.rig.Sent) != 1 {
		t.Fatal(b.rig.Stops(id(nodeA)), len(b.rig.Sent))
	}
}
