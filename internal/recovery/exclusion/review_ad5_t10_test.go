package exclusion_test

// Attacks of the independent review of T10 (docs/reviews/REVIEW-ad5-t10.md). A test with Shows in its name passes while the
// finding is there.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// storm is C3 with a broker, a wire, a disk and a guest of A that all misbehave by a seed.
type storm struct {
	*bench
	rnd     *rand.Rand
	attempt byte
	c       takeover.Case
	life    byte
	said    [][]byte // all that the broker ever signed
	calm    bool
	lies    int
}

func newStorm(t *testing.T, seed uint64) *storm {
	s := &storm{bench: newBench(t), rnd: rand.New(rand.NewPCG(seed, 10)), attempt: 100, life: 100}
	s.rig.Before = func(string, any) error {
		if !s.calm && s.rnd.IntN(5) == 0 {
			return []error{errAway, exclusion.ErrNotSent}[s.rnd.IntN(2)]
		}
		return nil
	}
	s.rig.After = func(_ string, raw []byte, err error) ([]byte, error) {
		if err == nil && len(raw) > 0 {
			s.said = append(s.said, bytes.Clone(raw))
		}
		if s.calm {
			return raw, err
		}
		switch s.rnd.IntN(8) {
		case 0:
			return nil, errAway
		case 1: // the answer to something else, of whichever kind and age
			if len(s.said) > 0 {
				s.lies++
				return s.said[s.rnd.IntN(len(s.said))], nil
			}
		case 2:
			return nil, exclusion.ErrNotStopped
		case 3:
			if len(raw) > 0 {
				raw = bytes.Clone(raw)
				raw[s.rnd.IntN(len(raw))] ^= 1 << s.rnd.IntN(8)
				return raw, nil
			}
		}
		return raw, err
	}
	s.next()
	return s
}

// next ends the attempt, if there is one, and begins another one.
func (s *storm) next() {
	if s.attempt > 100 {
		_ = s.asks.End(s.t.Context(), id(s.attempt), participant.AskNeedsOperator, "storm")
	}
	s.attempt++
	s.bench.attempt(s.attempt)
	s.look()
}

// look makes the case anew, as the controller does before each step: every launch of A is open.
func (s *storm) look() {
	var open []record.Launch
	for _, r := range s.runs {
		if r.Daemon.Node == id(nodeA) {
			open = append(open, r.Daemon)
		}
	}
	s.c = s.request(s.attempt, open...)
}

// boot starts the guest of A again if the broker allows it. Its daemon has a join record before it has rights.
func (s *storm) boot() {
	g := s.rig.Guest(id(nodeA))
	if g.Running {
		return
	}
	s.life++
	l := exclusiontest.Launch(id(nodeA), s.life)
	if err := s.rig.Broker.AuthorizeRecoveryLaunch(s.t.Context(), g.Target.VM, l,
		record.Artifact{Kind: 6, ID: exclusiontest.ID(8, s.life), Length: 9, SHA256: record.Hash{8, s.life}}); err != nil {
		return
	}
	g.Target.Launch, g.Running, g.Unseen = l, true, false
	s.daemon()
}

func (s *storm) daemon() {
	if g := s.rig.Guest(id(nodeA)); g.Running {
		s.life++
		s.runs = append(s.runs, exclusion.Run{Daemon: launch(nodeA, s.life), Guest: g.Target, Generations: []record.UUID{exclusiontest.ID(9, s.life)}})
	}
}

func (s *storm) once() string {
	g := s.rig.Guest(id(nodeA))
	switch s.rnd.IntN(14) {
	case 0:
		s.boot()
		return "boot"
	case 1:
		s.daemon()
		return "daemon"
	case 2:
		g.Hangs = !g.Hangs
		return "hangs"
	case 3:
		s.disks[id(nodeB)].Left, s.disks[id(nodeB)].Part = s.rnd.IntN(12), s.rnd.IntN(3)
		return "disk"
	case 4:
		s.reopen()
		return "restart"
	case 5:
		if s.attempt < 180 {
			s.disks[id(nodeB)].Left = -1 // the cut is for C3
			s.next()
		}
		return "attempt"
	}
	s.look()
	s.rig.Clock.Advance(2 * time.Hour)
	out, err := s.exc.Exclude(s.t.Context(), s.c, id(nodeA))
	if err == nil && len(out.Evidence) == 0 {
		s.t.Fatal("C3 is through without evidence")
	}
	if s.disks[id(nodeB)].Hit {
		s.reopen()
	}
	return errText(err)
}

// reopen is a new process over the disk as the cut left it.
func (s *storm) reopen() {
	d := s.disks[id(nodeB)]
	if d.Hit {
		s.shut()
		d.Crash()
	}
	d.Left, d.Hit = -1, false
	s.open()
	s.look()
}

// safe: what C4 would close is over, and nobody but A was stopped.
func (s *storm) safe(did string) {
	s.t.Helper()
	if s.disks[id(nodeB)].Hit {
		return // the process is over
	}
	s.look()
	g := s.rig.Guest(id(nodeA))
	for _, k := range s.closed(s.c) {
		i := slices.IndexFunc(s.runs, func(r exclusion.Run) bool { return r.Daemon == k.Launch })
		if s.runs[i].Guest == g.Target && g.Running {
			s.t.Fatalf("after %q: %v is closed, and its guest runs", did, k)
		}
	}
	if s.rig.Stops(id(nodeB))+s.rig.Stops(id(nodeC)) != 0 {
		s.t.Fatal("a guest of the pair was stopped")
	}
}

func TestReviewStorm(t *testing.T) {
	again, lies, stops := 0, 0, 0
	for seed := range uint64(60) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			s := newStorm(t, seed)
			for range 60 {
				did := s.once()
				s.safe(did)
			}
			s.calm = true
			s.rig.Guest(id(nodeA)).Hangs = false
			s.reopen()
			err := errAway
			for commands := 0; err != nil; commands++ {
				if commands == 3 {
					t.Fatal("three commands do not help: ", err)
				}
				if commands > 0 {
					again++
					if !strings.Contains(err.Error(), "was accepted before") {
						t.Fatal(err)
					}
				}
				err = s.command()
			}
			s.safe("calm")
			if len(s.closed(s.c)) != len(s.c.Open) {
				t.Fatal("C3 is through and C4 is not")
			}
			seen := map[record.Hash]bool{}
			for _, q := range s.rig.Asked {
				if seen[q.Nonce] {
					t.Fatal("a nonce twice")
				}
				seen[q.Nonce] = true
			}
			lies, stops = lies+s.lies, stops+s.rig.Stops(id(nodeA))
		})
	}
	t.Logf("%d answers to something else, %d stops, and %d times a new command was needed", lies, stops, again)
}

// command is a new attempt with nothing in its way.
func (s *storm) command() (err error) {
	s.next()
	for range 12 {
		s.look()
		if _, err = s.step(s.c); err == nil {
			return nil
		}
	}
	return err
}

// The stop of A ended UNKNOWN in one attempt, and A had an earlier launch that is recorded. In the next attempt the recorded
// stop of the earlier one gives a floor of the revision that revoked both, and the attestation of the new stop has the same
// one. A is stopped, and the attempt refuses the proof for ever. Nothing was lost, slow or a lie.
func TestReviewShowsAProofRefusedAfterUnknown(t *testing.T) {
	b := newBench(t)
	b.finish(b.attempt(9))
	b.end(9)
	b.rig.Boot(id(nodeA), 40, true)
	later := exclusion.Run{Daemon: launch(nodeA, 40), Guest: target(b, nodeA), Generations: []record.UUID{id(70)}}
	b.runs = append(b.runs, later)
	c := b.attempt(10, later.Daemon)
	b.rig.Guest(id(nodeA)).Hangs = true
	b.waits(c, 1, waitA, "is stored")
	b.waits(c, 1, waitA, "ended UNKNOWN")
	b.end(10)
	b.rig.Guest(id(nodeA)).Hangs = false
	c = b.attempt(11, later.Daemon)
	b.waits(c, 1, waitA, "is stored")
	b.waits(c, 20, waitA, "revision 3 was accepted before")
	if b.rig.Guest(id(nodeA)).Running {
		t.Fatal("A runs")
	}
	b.end(11)
	b.finish(b.attempt(12, later.Daemon))
}

// A opens a view after the request was stored, and the inventory of the broker, which a person wrote, does not know it yet.
// A is stopped. This attempt never closes the view, and neither does any later one: the recorded stop wants exactly the views
// of the request, and there is never another request for a launch that ended.
func TestReviewShowsAViewAfterTheRequestBlocksForGood(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	b.run(nodeA, func(r *exclusion.Run) { r.Views = []exclusion.View{{ID: viewOne}} })
	c = b.request(9)
	if _, err := b.step(c); err != nil {
		t.Fatal("the stored request is not sent any more:", err)
	}
	if got := b.closed(c); len(got) != len(c.Open)-1 {
		t.Fatal(got, c.Open)
	}
	b.end(9)
	b.rig.Guest(id(nodeA)).Views = []record.UUID{viewOne} // the person puts the inventory right
	for n := byte(10); n < 13; n++ {
		b.waits(b.attempt(n), 2, waitA, "the request of the stop does not name it")
		b.end(n)
	}
	b.counts(7, 1, 1)
}

// A launch that never had a serving generation cannot be named in a request.
func TestReviewShowsNoGenerationNoStop(t *testing.T) {
	b := newBench(t)
	b.run(nodeA, func(r *exclusion.Run) { r.Generations = nil })
	b.waits(b.attempt(9), 4, waitA, "no request can be made")
}

// The guest of A was started again while its request was open. The new launch needs a request of its own, and the open one
// forbids it although the stop that it asked for is proven. The error has no name, and each try asks for an approval.
func TestReviewShowsAnOpenRequestBesideAProof(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	b.rig.After = func(string, []byte, error) ([]byte, error) { return nil, errAway }
	b.waits(c, 1, waitA, "did not say")
	b.rig.After = nil
	b.rig.Boot(id(nodeA), 40, true)
	later := exclusion.Run{Daemon: launch(nodeA, 40), Guest: target(b, nodeA), Generations: []record.UUID{id(70)}}
	b.runs = append(b.runs, later)
	c = b.request(9, later.Daemon)
	for range 4 {
		if _, err := b.step(c); err == nil || takeover.WaitReason(err) != "" || !strings.Contains(err.Error(), "beside a request that is open") {
			t.Fatal(err)
		}
	}
	if b.rig.Stops(id(nodeA)) != 1 {
		t.Fatal("stops")
	}
	b.end(9)
	b.finish(b.attempt(10, later.Daemon)) // a new command helps
}

// C4 does not go round C3 for a view that the guest had, and a stale join record is believed: C3 has the broker's word that
// the guest runs in another launch by now, and says nothing.
func TestReviewShowsAStaleJoinRecordIsBelieved(t *testing.T) {
	b := newBench(t)
	b.finish(b.attempt(9))
	b.end(9)
	was := target(b, nodeA)
	b.rig.Boot(id(nodeA), 40, true)
	b.runs = append(b.runs, exclusion.Run{Daemon: launch(nodeA, 40), Guest: was, Generations: []record.UUID{id(70)}}) // runs in 40
	c := b.attempt(10, launch(nodeA, 40))
	b.finish(c)
	if !b.rig.Guest(id(nodeA)).Running {
		t.Fatal("A is down")
	}
	all, err := b.asks.Exchanges(c.Attempt)
	if err != nil {
		t.Fatal(err)
	}
	s, err := codec.OpenRecordedStop(all[0].Proof, b.rig.Key.Public().(ed25519.PublicKey))
	if err != nil || s.Present[0].Target == was || s.Present[0].Target != target(b, nodeA) {
		t.Fatal("the answer does not say that another launch runs", err)
	}
}

// One node that was put back is enough if the next pair has another partner: the text says that both have to be.
func TestReviewShowsOneFloorPutBackIsEnough(t *testing.T) {
	b := newBench(t)
	vm := target(b, nodeA).VM
	b.finish(b.attempt(9)) // at B and C
	c, a := b.floors[id(nodeC)], b.floors[id(nodeA)]
	kept, err := c.Floor(t.Context(), vm)
	if err != nil || len(kept) == 0 {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	old := newBench(t) // C as it was before
	was, err := old.floors[id(nodeC)].Floor(t.Context(), vm)
	of, bad := a.Floor(t.Context(), vm)
	if err != nil || bad != nil {
		t.Fatal(err, bad)
	}
	top, err := participant.HighestFloor(was, of, vm, b.rig.Key.Public().(ed25519.PublicKey))
	if err != nil || len(top) != 0 {
		t.Fatal("the pair of A and C knows of the floor", err)
	}
}

// A new key of the broker makes every floor a lost one at every node, so none can be taken from the others.
func TestReviewShowsANewKeyLosesEveryFloor(t *testing.T) {
	b := newBench(t)
	vm := target(b, nodeA).VM
	b.finish(b.attempt(9))
	b.shut()
	fresh := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{21}, 32)).Public().(ed25519.PublicKey)
	for _, n := range []byte{nodeB, nodeC} {
		f, err := participant.OpenFloorStore(t.Context(), b.disks[id(n)], cluster, fresh)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Floor(t.Context(), vm); !errors.Is(err, participant.ErrFloorLost) {
			t.Fatal(err)
		}
		if err := f.Settle(t.Context(), vm, [2][]byte{}); !errors.Is(err, participant.ErrFloorLost) {
			t.Fatal(err)
		}
		_ = f.Close()
	}
}

// The approval of a stop in one attempt is taken in the next one: C3 leaves that to whoever gives the approvals.
func TestReviewShowsAnApprovalOfAnotherAttempt(t *testing.T) {
	b := newBench(t)
	b.attach = func(c *exclusion.Config) { c.Orders = sameApproval{c.Orders} }
	b.open()
	b.rig.Guest(id(nodeA)).Hangs = true
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	b.waits(c, 1, waitA, "ended UNKNOWN")
	b.end(9)
	c = b.attempt(10)
	b.waits(c, 1, waitA, "is stored")
	b.waits(c, 1, waitA, "ended UNKNOWN")
	if one, two := decoded(t, b.rig.Sent[0]), decoded(t, b.rig.Sent[1]); one.Authorization != two.Authorization {
		t.Fatal("refused")
	}
}

// An open request, and a recorded stop of the same revision that came in between: the attestation has no history, so it counts
// as lower than the floor, for as long as the attempt lives.
func TestReviewShowsAnAttestationBelowAnAnswerOfItsRevision(t *testing.T) {
	b := newBench(t)
	b.finish(b.attempt(8))
	b.end(8)
	was := b.runs[0]
	b.rig.Boot(id(nodeA), 40, true)
	b.runs[0].Guest = target(b, nodeA) // the daemon launch of the first guest is not known yet
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	b.rig.After = func(string, []byte, error) ([]byte, error) { return nil, errAway }
	b.waits(c, 1, waitA, "did not say")
	b.rig.After = nil
	older := exclusion.Run{Daemon: launch(nodeA, 77), Guest: was.Guest, Generations: was.Generations}
	b.runs = append([]exclusion.Run{older}, b.runs...)
	c = b.request(9, older.Daemon)
	b.waits(c, 4, waitA, "was accepted before")
	b.end(9)
	b.finish(b.attempt(10, older.Daemon))
}

// slowOrders lets the caller's context end while a person thinks.
type slowOrders struct {
	exclusion.Orders
	end context.CancelFunc
}

func (s slowOrders) Stop(ctx context.Context, o exclusion.Order, e []record.Artifact) (record.Hash, record.Artifact, error) {
	s.end()
	return s.Orders.Stop(ctx, o, e)
}

// An attempt that is ended while an approval is awaited sends nothing.
func TestReviewAnEndWhileAPersonThinks(t *testing.T) {
	b := newBench(t)
	ctx, end := context.WithCancel(t.Context())
	b.attach = func(c *exclusion.Config) { c.Orders = slowOrders{c.Orders, end} }
	b.open()
	c := b.attempt(9)
	if _, err := b.exc.Exclude(ctx, c, id(nodeA)); err == nil {
		t.Fatal("through")
	}
	b.end(9)
	if _, err := b.exc.Exclude(t.Context(), c, id(nodeA)); !errors.Is(err, participant.ErrAttemptOver) {
		t.Fatal(err)
	}
	b.counts(1, 0, 0)
}
