package sequencer_test

import (
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// These tests ask the code of 4c what the text of 4d (part 6) relies on.

// Item 2: "If the session ends between the two, A sends both again; B skips what it
// knows." A cannot tell whether the grant came through. If it did, B has the slot open,
// and Learn refuses the very same certificates; Taken then says nothing either.
func TestReview4dBothSentAgainAfterTheGrantCameThrough(t *testing.T) {
	x, orders := behindA(t)
	b, row := orders[launchB], x.machine.Unseen()
	if err := b.Learn(row); err != nil {
		t.Fatal(err)
	}
	x.write(launchA, 1)
	x.step(sequencer.Granted)
	o := x.origin(launchA)
	o.stage()
	if _, err := o.tryAccept(1, o.grant); err != nil {
		t.Fatal(err)
	}
	t.Logf("B's answer beside the open slot: %v", b.Taken())
	if err := b.Learn(row); err != nil {
		t.Errorf("48 comes again before the repeated grant: %v", err)
	}
	if _, err := x.real[launchB].Prepare(memory.Prepare{Fragment: o.whole}); err != nil {
		t.Fatalf("the grant itself again: %v", err)
	}
}

// fullLedger has no room for a grant, as a stream that nobody may trim.
type fullLedger struct{ *roomLedger }

func (fullLedger) Admits([]byte) error { return segment.ErrNoRoom }

// Item 4: "A's stream then fills, and writes are refused for want of room, as today."
// Today they are not refused: they wait, and get no answer.
func TestReview4dAFullStreamAnswersNobody(t *testing.T) {
	x := newMixed(t)
	x.rebuildMachine(fullLedger{x.ledgers[volume]})
	x.write(launchO1, 1)
	x.write(launchO2, 2)
	x.submitBarrier(launchO1, 3)
	for range 50 {
		e, err := x.machine.Step(t.Context())
		if err != nil || e.Kind != sequencer.Waiting {
			t.Fatalf("event %+v, %v", e, err)
		}
	}
	_, holder := x.machine.Holder()
	t.Logf("%d replies to three requests, a holder is named: %v", x.net.count("reply"), holder)
	if x.net.count("reply") != 0 || holder {
		t.Fatal("somebody was answered")
	}
}

// Item 3: a successor's first run is taken back, writes go on, and then the word comes,
// within the 256 slots. Nothing in the Machine keeps a later run from going first, though
// the setup of the old chain can no longer be the first turn.
func TestReview4dALateWordAfterTheFirstRunWasTakenBack(t *testing.T) {
	x := newMixed(t)
	var err error
	x.machine, err = sequencer.New(sequencer.Config{Authority: x.authority, Closure: "closure", Stream: x.stream(launchA.Node), Baseline: sha256.Sum256([]byte("baseline")),
		Planner: x.planner, View: headView{x.view}, Verifier: allow{}, Ledger: x.ledgers[volume], Frames: x.flaky, Network: x.net, Budget: x.budget})
	if err != nil {
		t.Fatal(err)
	}
	if err := x.machine.AllowRunsAlone(t, map[record.UUID]sequencer.Ledger{second: x.ledgers[second]}, 0); err != nil {
		t.Fatal(err)
	}
	x.write(launchO1, 1) // the first run is gone, an ordinary write is the first turn
	x.finish(x.step(sequencer.Granted))
	if err := x.machine.PartnerKnowsOrder(launchB); err != nil {
		t.Fatal(err)
	}
	r := origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(90)}, Slots: 1, First: true}
	if _, err := x.machine.SubmitRun(r); err == nil {
		t.Fatal("a first run after a write")
	}
	r.First = false
	if _, err := x.machine.SubmitRun(r); err != nil {
		t.Fatal(err)
	}
	x.step(sequencer.RunStarted)
	t.Log("the setup can never come first again, and a new run starts without it")
}
