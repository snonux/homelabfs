package sequencer_test

import (
	"crypto/sha256"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// stepStrict makes one step and ends what it began; the real M retains a barrier too.
func (x *mixed) stepStrict() sequencer.Event {
	x.t.Helper()
	e, err := x.advance()
	if err != nil {
		x.t.Fatal(err)
	}
	if e.Kind != sequencer.BarrierIssued {
		x.finish(e)
		return e
	}
	b := x.net.barriers[len(x.net.barriers)-1]
	p := x.origin(b.to).barrier(b.operation)
	for range 2 { // the second is a repeat
		if _, err := x.real[p.Retained.Recipient].RetainBarrier(memory.BarrierRetain{Barrier: p.Frame, Durable: p.Durable}); err != nil {
			x.t.Fatalf("M refuses the barrier at serial %d: %v", e.Slot.Serial, err)
		}
	}
	if err := x.machine.CompleteBarrier(x.t.Context(), p); err != nil {
		x.t.Fatal(err)
	}
	return e
}

func (x *mixed) settleStrict() {
	x.t.Helper()
	for range 2000 {
		if x.stepStrict().Kind == sequencer.Idle {
			if len(x.failed) != 0 || x.seq.Err() != nil {
				x.t.Fatalf("messages failed %v, engine %v", x.failed, x.seq.Err())
			}
			return
		}
	}
	x.t.Fatal("the closure does not settle")
}

// Random histories of writes, declines, barriers and runs over the real memory roles,
// where any message of a phase may come twice and an old one much later: nobody is stuck.
func TestReview4cRepeatedAndLateMessages(t *testing.T) {
	late, barriers := 0, 0
	for seed := range uint64(12) {
		r := rand.New(rand.NewPCG(seed, 8)) //nolint:gosec // a seeded history
		x, _ := newStrict(t)
		var old []origintxn.Message
		x.intercept = func(m origintxn.Message) bool {
			if m.Kind == origintxn.MsgReply || m.Kind == origintxn.MsgDomain {
				return false
			}
			if m.Kind != origintxn.MsgGrant || m.Memory {
				if r.IntN(3) == 0 {
					_ = x.handle(m) // twice
				}
				old = append(old, m)
			}
			if r.IntN(4) == 0 {
				_ = x.handle(old[r.IntN(len(old))]) // whatever it answers, nothing may stop
				late++
			}
			return false
		}
		origins := []record.Launch{launchA, launchO1, launchO2}
		x.setup(origins[r.IntN(3)])
		number := uint64(0)
		for op := byte(1); op <= 20; op++ {
			o := origins[r.IntN(3)]
			switch r.IntN(4) {
			case 0:
				x.submitBarrier(o, op)
				barriers++
			case 1:
				number++
				x.plans.reject = 0
				if r.IntN(2) == 0 {
					x.plans.reject = fsapi.DestinationExists
				}
				x.rename(o, number)
			default:
				x.write(o, op)
			}
			if r.IntN(3) == 0 {
				x.settleStrict()
			}
		}
		x.settleStrict()
		x.chain()
	}
	t.Logf("%d late messages, %d barriers", late, barriers)
}

// behindA leaves some slots that only A was M of, and what B needs to know of them.
func behindA(t *testing.T) (*mixed, map[record.Launch]*memory.OneOrder) {
	t.Helper()
	x, orders := newStrict(t)
	x.setup(launchO1)
	x.settleStrict()
	if len(x.machine.Unseen()) < 2 {
		t.Fatal("nothing to learn")
	}
	return x, orders
}

// refusedForGood gives a write of A's its slot and asks B for it as often as one likes.
func refusedForGood(x *mixed) (last error) {
	x.t.Helper()
	x.write(launchA, 1)
	x.step(sequencer.Granted)
	o := x.origin(launchA)
	o.stage()
	for range 5 {
		if _, last = o.tryAccept(1, o.grant); last == nil {
			return nil
		}
	}
	x.write(launchO1, 2)
	for range 20 {
		if e, err := x.machine.Step(x.t.Context()); err != nil || e.Kind != sequencer.Waiting {
			x.t.Fatalf("event %+v, %v", e, err)
		}
	}
	return last
}

// B took the certificates that came ahead, and its answer is lost or still on its way. A
// cannot know, so it sends them again: ahead, or with its next grant.
func TestReview4cTheAnswerToLearnIsLost(t *testing.T) {
	t.Run("ahead again", func(t *testing.T) {
		x, orders := behindA(t)
		for i := range 2 {
			if err := orders[launchB].Learn(x.machine.Unseen()); err != nil {
				t.Errorf("time %d: %v", i+1, err)
			}
		}
	})
	t.Run("with a grant", func(t *testing.T) {
		x, orders := behindA(t)
		if err := orders[launchB].Learn(x.machine.Unseen()); err != nil {
			t.Fatal(err)
		}
		if err := refusedForGood(x); err != nil {
			t.Errorf("the slot is granted and B never takes it: %v", err)
		}
	})
	t.Run("with a phase grant", func(t *testing.T) {
		x, orders := behindA(t)
		if err := orders[launchB].Learn(x.machine.Unseen()); err != nil {
			t.Fatal(err)
		}
		x.rename(launchA, 1)
		if _, err := x.advance(); err != nil {
			t.Fatal(err)
		}
		if len(x.failed) == 0 {
			return
		}
		for range 5 { // the message has its certificates in it
			if err := x.handle(x.refused[0]); err == nil {
				return
			}
		}
		t.Errorf("the run holds the closure and B never takes its slot: %v", x.failed[0])
	})
}

// The same answer of B comes twice, the second time after new slots: it must not count
// for certificates that B never got.
func TestReview4cTheAnswerToLearnComesTwice(t *testing.T) {
	x, orders := behindA(t)
	n := len(x.machine.Unseen())
	if err := orders[launchB].Learn(x.machine.Unseen()); err != nil {
		t.Fatal(err)
	}
	answer := *orders[launchB].Taken() // C2: the answer names the last certificate, not a number
	if err := x.machine.PartnerLearned(answer); err != nil || len(x.machine.Unseen()) != 0 {
		t.Fatal(err, len(x.machine.Unseen()))
	}
	for op := byte(11); op < 11+byte(n); op++ {
		x.write(launchO2, op)
	}
	x.settleStrict()
	if err := x.machine.PartnerLearned(answer); err != nil || len(x.machine.Unseen()) != n {
		t.Fatalf("%v, %d certificates of %d", err, len(x.machine.Unseen()), n)
	}
	if err := refusedForGood(x); err != nil {
		t.Errorf("A forgot certificates that B never had: %v", err)
	}
}

// B's order made again under the same launch knows nothing, and A forgot what B knew.
func TestReview4cBMakesItsOrderAgain(t *testing.T) {
	x, _ := behindA(t)
	x.write(launchA, 9)
	x.settleStrict() // B is M: A forgets all certificates
	base := record.Hash(sha256.Sum256([]byte("baseline")))
	order, err := memory.NewOneOrder(launchB, x.authority, base, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.mem[launchB].Share(order, base); err != nil {
		t.Logf("the phase role refuses another order: %v", err)
	} else {
		t.Log("the phase role takes another order, since it had no grant itself")
	}
	r := admission.Resources{Bytes: 64 << 20, Operations: 4096, OwnerRAM: 64 << 20, Dependencies: 64 << 20}
	if x.real[launchB], err = memory.New(memory.Config{Limits: admission.Limits{Global: r, PerPeer: r, PerVolume: r}, Self: launchB, Authority: x.authority, Baseline: base, Stream: mStream{x.fixture, launchB}, OneOrder: order}); err != nil {
		t.Fatal(err)
	}
	t.Logf("the next slot of A's: %v", refusedForGood(x))
}

// A successor whose B never says that it knows the rule.
func TestReview4cASuccessorWithoutTheWord(t *testing.T) {
	x := newMixed(t)
	x.rebuildMachine(x.ledgers[volume])
	if err := x.machine.AllowRunsAlone(t, map[record.UUID]sequencer.Ledger{second: x.ledgers[second]}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := x.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(90)}, Slots: 1, First: true}); err != nil {
		t.Fatal(err)
	}
	x.write(launchO1, 1)
	for range 20 {
		if e, err := x.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Waiting {
			t.Fatalf("event %+v, %v", e, err)
		}
	}
	denied, err := x.machine.DenyWaiting(t.Context())
	t.Logf("no word: a write waits without an answer; DenyWaiting %v, %v; quiescent %v; %d replies", denied, err, x.machine.Quiescent(), x.net.count("reply"))
}

// What A keeps for B while B is the M of nothing.
func TestReview4cWhatAKeepsForB(t *testing.T) {
	x, _ := newStrict(t)
	bytes := func() (n int) {
		for _, c := range x.machine.Unseen() {
			n += len(c)
		}
		return n
	}
	for op := byte(1); op <= 30; op++ {
		x.write(launchO1, op)
		x.settleStrict()
	}
	if n := len(x.machine.Unseen()); n != 30 {
		t.Fatalf("%d certificates", n)
	}
	t.Logf("%d bytes for each slot", bytes()/30)
	x.write(launchA, 31)
	x.settleStrict()
	if bytes() != 0 {
		t.Fatal("B was M, and A keeps them")
	}
}
