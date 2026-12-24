package sequencer_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Attacks of the independent review of r15 slice 4d-1.

// runWithNewB lets a run of A's, whose M is B, get its turn, makes B again before the first
// grant, and lets the run go on. It returns what the messages of the run met.
func (p *pair) runWithNewB() []error {
	p.t.Helper()
	p.gate.wait = true
	p.setup(launchA)
	if e := p.stepStrict(); e.Kind != sequencer.RunStarted {
		p.t.Fatalf("no turn: %+v", e)
	}
	p.makeB()
	p.word()
	p.gate.wait = false
	for range 20 {
		if _, err := p.advance(); err != nil {
			p.t.Fatal(err)
		}
	}
	return p.failed
}

// B's order is made again while a run has its turn and no slot is open. The run "goes to
// its end", so its next grant goes to a B that does not know its predecessor.
func TestReview4d1BMakesItsOrderAgainInARun(t *testing.T) {
	for _, c := range []struct {
		name string
		n    int
		lost bool
	}{{"few slots", 10, false}, {"more than one message", sequencer.MaxUnseen + 50, false}, {"cannot be read", 10, true}} {
		t.Run(c.name, func(t *testing.T) {
			p := newPair(t)
			p.word()
			p.writes(c.n)
			p.catchUp()
			p.lost = c.lost
			if failed := p.runWithNewB(); len(failed) != 0 {
				chain := p.chain()
				t.Errorf("B refuses the run's grant: %v; serial %d is open: %v", failed[0], len(chain), chain[len(chain)-1].selected == nil)
			}
		})
	}
}

// A write of A's passed the check of B, was staged, and then found no room at its install.
// Meanwhile B's order is lost. The grant still goes out.
func TestReview4d1AStagedWriteGoesToALostB(t *testing.T) {
	p := newPair(t)
	p.word()
	p.writes(3)
	p.catchUp()
	p.ledgers[volume].next = func() error { return segment.ErrNoRoom }
	p.write(launchA)
	if _, err := p.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	p.now = p.now.Add(sequencer.HolderWait * 10)
	did, err := p.machine.AnswerOverdue(t.Context())
	t.Logf("a staged write without room for 50 s: answered %v, %v; due %v", did, err, p.machine.Due())
	p.makeB()
	p.lost = true
	p.word()
	if err := p.machine.RunsBlocked(); !errors.Is(err, sequencer.ErrLost) {
		t.Fatal(err)
	}
	p.ledgers[volume].next = nil
	if e, err := p.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Granted {
		t.Logf("%+v, %v", e, err)
		return
	}
	o := p.origin(launchA)
	o.stage()
	if _, err := o.tryAccept(1, o.grant); err != nil {
		t.Errorf("a grant for a B that A knows to be lost: %v", err)
	}
}

// B's phase role lost its copies (Memory.Lose) or was sealed. B still gives the word, and A
// starts a run whose M is B.
func TestReview4d1TheWordOfARoleThatRefusesEverything(t *testing.T) {
	for _, how := range []string{"lost", "sealed"} {
		t.Run(how, func(t *testing.T) {
			p := newPair(t)
			if how == "lost" {
				p.b.Phases().Lose()
			} else if _, err := p.b.Phases().Seal(); err != nil {
				t.Fatal(err)
			}
			p.word()
			if err := p.machine.RunsBlocked(); err != nil {
				return
			}
			p.setup(launchA)
			for range 20 {
				if _, err := p.advance(); err != nil {
					t.Fatal(err)
				}
			}
			if len(p.failed) != 0 {
				t.Errorf("A took the word; B refuses the grant: %v; slots %d, the last one is open: %v", p.failed[0], len(p.chain()), p.chain()[0].selected == nil)
			}
		})
	}
}

// A B made again under the same launch is asked for what it accepted, as Recover asks. It
// had accepted slots, and says that there were none, instead of ErrLost.
func TestReview4d1ABMadeAgainProvesThatItAcceptedNothing(t *testing.T) {
	p := newPair(t)
	p.word()
	p.run(nil) // phase slots whose M is B
	old := p.b
	p.makeB()
	p.word()
	if err := p.machine.RunsBlocked(); !errors.Is(err, sequencer.ErrLost) { // the owner's decision on C5: no healing
		t.Fatal(err)
	}
	before, err := old.Phases().Seal()
	if err != nil || len(before) == 0 {
		t.Fatal(len(before), err)
	}
	if after, err := p.b.Phases().Seal(); err == nil {
		t.Errorf("the first B proves %d frames, the one made again %d, without an error", len(before), len(after))
	}
}

// One read of A's stream fails and all later ones succeed.
func TestReview4d1OnePassingReadError(t *testing.T) {
	p := newPair(t)
	p.word()
	p.writes(2*sequencer.MaxUnseen + 7)
	p.lost = true
	if _, err := p.machine.NextPart(); err == nil {
		t.Fatal("no error")
	}
	p.lost = false
	p.word()
	t.Logf("after the error has passed: %v", p.machine.RunsBlocked())
	p.writes(3)
	p.catchUp() // more than 256 slots are owed until B has them
	if got := p.own(); got != fsapi.OK {
		t.Errorf("A's own write, for the life of the authority: %v", got)
	}
}

// A successor whose B says its word a moment after the 5 s. B follows the order and A could
// give it every certificate, but A's own writes are refused for good.
func TestReview4d1ALateWordAndAsOwnWrites(t *testing.T) {
	p := newPair(t)
	p.first(false)
	p.step(sequencer.Waiting)
	p.now = p.now.Add(sequencer.HolderWait)
	p.overdue(true)
	p.word()
	p.writes(1)
	if part, err := p.machine.NextPart(); err != nil || len(part) != 1 {
		t.Logf("for B: %d certificates, %v", len(part), err)
	}
	if got := p.own(); got != fsapi.OK {
		t.Errorf("A's own write after a word at 5 s: %v", got)
	}
}

// B accepted the result of A's write, and the session ended before A got that. B's word
// after the next READY names a slot that A has selected and does not know to be protected.
func TestReview4d1TheWordBetweenResultAndProtect(t *testing.T) {
	p := newPair(t)
	p.write(launchA)
	p.step(sequencer.Granted)
	o := p.origin(launchA)
	o.stage()
	if err := p.machine.Choose(t.Context(), o.choose(true)); err != nil {
		t.Fatal(err)
	}
	proof := o.protect()
	if err := p.machine.PartnerSays(p.b.Known()); err != nil {
		t.Errorf("B's honest word: %v", err)
	}
	if err := p.machine.Protect(t.Context(), proof); err != nil {
		t.Fatal(err)
	}
	p.word()
}

// The other volume's stream has no room for a run, because its trim stops for B. No write
// waits, so A never sends B what it lacks although B is well.
func TestReview4d1TheOtherStreamIsFull(t *testing.T) {
	p := newPair(t)
	p.word()
	p.run(nil) // M is B: nothing owed
	p.setup(launchO1)
	p.settleStrict()
	p.ledgers[second].room = 0
	turn, err := p.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: second, Operations: []record.UUID{uid(91)}, Slots: 1})
	if err != nil {
		t.Fatal(err)
	}
	e, err := p.machine.Step(t.Context())
	t.Logf("%+v, %v, state %v; the trim stops at %d streams", e, err, turn.State(), len(p.stop))
	if len(p.stop) > 0 && !p.machine.Due() {
		t.Error("a run found no room, the trim stops for B, and nothing is due for B")
	}
}

// A write that got BUSY for want of room has no effect later, and a repeat of the same
// operation has none either: it must come as a new one (DenyWaiting).
func TestReview4d1AnAnsweredWriteHasNoEffect(t *testing.T) {
	p := newPair(t)
	p.word()
	p.full.full = true
	p.write(launchO1)
	p.step(sequencer.Waiting)
	p.now = p.now.Add(sequencer.HolderWait)
	p.overdue(true)
	p.full.full = false
	p.settleStrict()
	p.count = 0 // the same operation again
	p.write(launchO1)
	if e := p.stepStrict(); e.Kind != sequencer.Denied || e.Code != fsapi.Stale || len(p.chain()) != 0 {
		t.Fatalf("%+v, %d slots", e, len(p.chain()))
	}
	p.writes(1)
}
