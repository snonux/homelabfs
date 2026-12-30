//go:build linux

package daemoncli

// The proof of T9 with clients (slice 9f of task ad5): A is not lost, only said to be, and serves until D2: the etcd gate
// of every node ends at the reservation.

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// hears marks what is open at the daemon of this process as soon as its first answer is on its disk, until the test ends.
func (s *seat) hears() {
	m := 3 - s.m
	go func() {
		for ; s.t.Context().Err() == nil; time.Sleep(time.Millisecond) {
			if len(s.answers(m)) > 0 {
				s.p.says(m)
				return
			}
		}
	}()
}

// promise is what C1 would send. Its attempt is of this test, as a survey only needs one above the old authority.
func (s *seat) promise() []byte {
	h := s.auth.Volumes[0]
	c := &controller{t: s.t, s: s.serveCluster, auth: s.auth, hash: s.hash, attempt: coord.Attempt{Attempt: uuidN(60),
		Reserved: []coord.MemberReservation{{Volume: h.Volume, History: cluster.History{Epoch: h.Epoch + 1, CoordinatorTerm: 2}}}}}
	return c.request(participant.StepPromise, record.Launch{}).Closes[0].Promise
}

// keepsEveryWrite ends clients and daemons. A successor that surveys the three disks then has every write that a client was
// told is done, and no client was told so behind the stop of its node.
func (s *seat) keepsEveryWrite() {
	s.t.Helper()
	at := [3]int{1: s.p.acknowledged(1), 2: s.p.acknowledged(2)}
	time.Sleep(50 * proofPause)
	for _, m := range []int{1, 2} {
		if now := s.p.acknowledged(m); len(s.answers(m)) > 0 && now != at[m] {
			s.t.Errorf("%s stopped, and its client has %d more writes", nameOf(m), now-at[m])
		}
	}
	s.p.victim().ends(s.t)
	s.stop() // first: a write that waits for a B that is gone ends only with its daemon
	s.p.ends()
	s.p.moreAfter()
	var journals [3][]survey.Journal
	for m := range journals {
		journals[m] = s.p.journalsOf(m)
	}
	s.p.selects(s.promise(), journals)
}

// Clients of B and C write all the time while a takeover goes on beside an A that lives. Its controller goes through, or is
// killed at one point. Within seconds of the reservation the volume serves nobody, also if the controller ends before it asks any node for
// D3. In the end no write that a client was told is done is lost.
func TestTakeoverKeepsEveryWrite(t *testing.T) {
	for _, x := range []struct {
		m     int
		point string
		quiet bool // no client at the controller's node
	}{{2, nowhere, false}, {2, beforeD3, true}, {2, "D3 there sent", false}, {2, "D3 here answered", false}, {2, "step 13 written", false},
		{1, nowhere, false}, {1, beforeD3, false}, {1, "D3 there sent", false}} {
		t.Run(nameOf(x.m)+"/"+x.point, func(t *testing.T) {
			t.Parallel()
			s := newSeat(t, seatPlan{m: x.m, point: x.point, writes: true, quiet: x.quiet})
			s.hears()
			if x.point == nowhere {
				s.atD5(s.begun(x.m))
				s.keepsEveryWrite()
				return
			}
			if r, err := s.begins(x.m); err != nil && !errors.Is(err, admin.ErrTakeoverUnknown) { // it ends in the middle, or was quicker
				t.Fatal(r, err)
			}
			s.dies(x.point)
			if x.quiet {
				s.servesNobody()
			}
			if live := s.controller(x.m).Attempt; x.m == 2 {
				s.goesOn(live)
			} else {
				s.noWayOn(live)
			}
			s.keepsEveryWrite()
		})
	}
}

// servesNobody: no node was asked to stop, and yet no client is told that a write is done once the gate of its node has ended.
func (s *seat) servesNobody() {
	s.t.Helper()
	m := 3 - s.m
	if n := len(s.answers(m)); n != 0 {
		s.t.Fatalf("daemon %d has %d answers", m, n)
	}
	for _, i := range []int{0, m} {
		s.await("the end of the gate of "+nameOf(i), func() bool { return s.serves[i].etcdGate.keeper.Status().State == etcdgate.Superseded })
	}
	before := s.p.acknowledged(m)
	time.Sleep(50 * proofPause)
	if now := s.p.acknowledged(m); now != before {
		s.t.Fatalf("%d writes at %s were acknowledged behind the reservation", now-before, nameOf(m))
	}
}

const beforeD3 = "step 5 written" // D2 is done
