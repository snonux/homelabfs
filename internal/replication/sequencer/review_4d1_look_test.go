package sequencer_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Attacks of the second independent review of r15 slice 4d-1 (c35c1d5e), on the cures of
// the six conditions of the first one.

// written is how many frames A's streams hold.
func (p *pair) written() int {
	n := 0
	for _, l := range p.ledgers {
		n += len(l.refs)
	}
	return n
}

// loseB ends B's phase role and carries what B says about it to A.
func (p *pair) loseB(seal bool) {
	p.t.Helper()
	if seal {
		if _, err := p.b.Phases().Seal(); err != nil {
			p.t.Fatal(err)
		}
	} else {
		p.b.Phases().Lose()
	}
	if len(p.told) != 1 || !p.told[0].Lost {
		p.t.Fatalf("B told A %+v", p.told)
	}
	p.says(p.told[0])
}

// states are the states of the engine's replies about transactions.
func (p *pair) states() (out []origintxn.State) {
	for _, r := range p.mixed.replies {
		out = append(out, r.State)
	}
	return out
}

// Attack 1. B is lost in a rename of A's, and its word that it is lost overtakes the n-th
// acceptance that it made before: a carrier that sends "at once" what Partners.New tells
// it does that, for the acceptance still lies in B's outbox. After the loss A writes no
// frame, the transaction is never answered in two ways, and it is never answered as
// unknown once a grant went out; all that is behind gets its answer.
func TestLook4d1TheLostWordOvertakesAnAcceptance(t *testing.T) {
	for _, seal := range []bool{false, true} {
		for n := 0; ; n++ {
			p := newPair(t)
			p.word()
			p.setup(launchA)
			p.settleStrict()
			before := len(p.chain())
			p.mixed.replies = nil
			p.rename(launchA, 1)
			seen, lost, frames, granted := 0, false, 0, 0
			p.intercept = func(m origintxn.Message) bool {
				if lost || m.From != launchB || m.Kind != origintxn.MsgChoiceAccept && m.Kind != origintxn.MsgResultAccept {
					return false
				}
				if seen++; seen <= n {
					return false
				}
				lost = true
				p.loseB(seal)
				frames, granted = p.written(), len(p.chain())-before
				return false // the acceptance comes after the word
			}
			for range 40 {
				if _, err := p.advance(); err != nil {
					t.Fatalf("sealed %v, %d acceptances: %v", seal, n, err)
				}
			}
			if !lost {
				if n < 10 {
					t.Fatalf("the rename has only %d acceptances of B", seen)
				}
				break
			}
			name := fmt.Sprintf("sealed %v, the word before acceptance %d", seal, n+1)
			states := p.states()
			terminal := 0
			for _, s := range states {
				switch s {
				case origintxn.Committed, origintxn.Aborted, origintxn.Rejected:
					terminal++
				case origintxn.Unknown:
					if granted > 0 {
						t.Errorf("%s: answered as unknown after %d grants", name, granted)
					}
				}
			}
			if terminal > 1 {
				t.Errorf("%s: answered %v", name, states)
			}
			if got := p.written(); got != frames {
				t.Errorf("%s: A wrote %d frames after the loss", name, got-frames)
			}
			if granted > 0 && (!errors.Is(p.machine.Stuck(), sequencer.ErrLost) || !errors.Is(p.seq.Err(), sequencer.ErrLost)) {
				t.Errorf("%s: stuck %v, engine %v", name, p.machine.Stuck(), p.seq.Err())
			}
			// The same request again: PENDING, or what was said before; never another outcome.
			p.mixed.replies = nil
			p.rename(launchA, 1)
			p.deliver()
			again := p.states()
			if len(again) != 1 || again[0] != origintxn.Pending && (terminal == 0 || again[0] != states[len(states)-1]) {
				t.Errorf("%s: answered %v, and asked again %v", name, states, again)
			}
			// Who is behind gets an answer, and nothing more is granted.
			p.write(launchO1)
			p.step(sequencer.Denied)
			if got := p.written(); got != frames {
				t.Errorf("%s: a frame for a write behind the run", name)
			}
			if n == 0 || terminal > 0 {
				t.Logf("%s: %d grants of the rename, replies %v, again %v", name, granted, states, again)
			}
		}
	}
}

// Attack 1, beside it. A run of two origins: its first works are of another node (M is
// A), a later one is A's own (M is B). B is lost between them. The Machine counts the run
// as one that does not need B, so it goes on, and the next grant goes to a B that A knows
// to be lost.
func TestLook4d1ARunOfTwoOriginsAfterTheLoss(t *testing.T) {
	p := newPair(t)
	p.word()
	lost, slots := false, 0
	p.intercept = func(m origintxn.Message) bool {
		if !lost && m.Kind == origintxn.MsgResultAccept {
			lost = true
			p.loseB(false)
			slots = len(p.chain())
		}
		return false
	}
	if err := p.seq.Together(func() error {
		if err := p.seq.OpenSession(launchO1, p.op(launchO1), p.session, record.Credentials{UID: 1000, GID: 1000}); err != nil {
			return err
		}
		return p.seq.PublishAffinity(launchA, []record.UUID{p.op(launchA), p.op(launchA)})
	}); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if _, err := p.advance(); err != nil {
			t.Fatal(err)
		}
	}
	if !lost || slots != 1 {
		t.Fatalf("lost %v after %d slots", lost, slots)
	}
	if got := len(p.chain()); got != slots {
		t.Errorf("A granted %d slots more to a B that it knows to be lost; B: %v; stuck: %v", got-slots, p.failed, p.machine.Stuck())
	}
}

// Beside attack 1, older than this slice (4a): a run that has its turn and no grant is
// taken back by Withdraw, and the engine is asked to go on by another call than Advance.
// It then grants for a turn that it no longer has, which fails the engine and poisons the
// Machine. PartnerSays takes such a run back too, but all runs are off then, so no call
// but Advance comes that far.
func TestLook4d1ARunTakenBackBeforeAdvance(t *testing.T) {
	p := newPair(t)
	p.word()
	p.setup(launchA)
	p.settleStrict()
	p.gate.wait = true
	p.rename(launchA, 1)
	if e, err := p.advance(); err != nil || e.Kind != sequencer.RunStarted {
		t.Fatalf("%+v, %v", e, err)
	}
	if err := p.machine.Withdraw(uid(launchA.Node[15] + 208)); err != nil {
		t.Fatal(err)
	}
	p.gate.wait = false
	p.rename(launchO1, 2) // pumps the engine before any Advance
	p.deliver()
	if _, err := p.machine.Step(t.Context()); errors.Is(err, sequencer.ErrPoisoned) {
		t.Errorf("a run that was taken back poisons the closure: engine %v", p.seq.Err())
	}
}

// Attack 2. Over the real view: a candidate that has a grant is not dropped, whatever is
// overdue; one that was dropped is never granted, and its operation never comes again.
func TestLook4d1UnstageAndTheGrant(t *testing.T) {
	f := newFixture(t)
	source := &blindSource{}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	now := time.Unix(1, 0)
	if err := f.machine.AllowRunsWith(t, sequencer.RunInputs{Certificates: gone{}, Stop: func(map[record.UUID]uint64) {}, Now: func() time.Time { return now }}); err != nil {
		t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(f.authority)
	if err != nil {
		t.Fatal(err)
	}
	word := origintxn.OrderKnown{Authority: hash, Launch: launchB, Order: uid(77)}
	if err := f.machine.PartnerSays(word); err != nil {
		t.Fatal(err)
	}
	write := fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3}

	// Staged, no room, then room: granted. Nothing that is overdue takes it back.
	source.full = true
	f.submit(launchO1, 1, write)
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	source.full = false
	f.step(sequencer.Granted)
	now = now.Add(10 * sequencer.HolderWait)
	if did, err := f.machine.AnswerOverdue(t.Context()); did || err != nil {
		t.Fatalf("a granted write is overdue: %v, %v", did, err)
	}
	if len(f.view.Claims()) != 1 {
		t.Fatal("the candidate of a granted write left the view")
	}
	f.origin(launchO1).complete(true)

	// A's own write is staged and has no room; B is lost. It is refused, its candidate
	// leaves the view, and the same operation is stale for good, also once there is room.
	source.full = true
	claim := f.submit(launchA, 2, write)
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	grants := f.net.count("grant")
	word.Lost = true
	if err := f.machine.PartnerSays(word); err != nil {
		t.Fatal(err)
	}
	source.full = false
	if e := f.step(sequencer.Denied); e.Code != fsapi.Unavailable || e.Operation != claim {
		t.Fatalf("%+v", e)
	}
	if got := len(f.view.Claims()); got != 1 {
		t.Fatalf("%d claims in the view", got)
	}
	now = now.Add(10 * sequencer.HolderWait)
	if did, err := f.machine.AnswerOverdue(t.Context()); did || err != nil {
		t.Fatalf("answered twice: %v, %v", did, err)
	}
	f.submit(launchA, 2, write)
	if e := f.step(sequencer.Denied); e.Code != fsapi.Stale && e.Code != fsapi.Unavailable {
		t.Fatalf("the same operation again: %+v", e)
	}
	f.submit(launchO2, 2, write) // also from another node, whose M is A
	if e := f.step(sequencer.Denied); e.Code != fsapi.Stale {
		t.Fatalf("the same operation from another node: %+v", e)
	}
	if f.net.count("grant") != grants {
		t.Fatal("a grant for a dropped candidate")
	}
	f.submit(launchO1, 3, write)
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
}

// flakyReader fails in one way for its first reads, and reads well afterwards.
type flakyReader struct {
	p     *pair
	bad   int
	how   func(raw []byte) ([]byte, error)
	reads int
}

func (r *flakyReader) Certificate(ref record.NormalRef) ([]byte, error) {
	raw, ok := r.p.frames.Frame(ref)
	if !ok {
		return nil, sequencer.ErrCertificateGone
	}
	if r.reads++; r.reads <= r.bad {
		return r.how(raw)
	}
	return raw, nil
}

// Attack 3. What passes and what is a proof. An error passes, whatever it is, as long as
// it does not say that the certificate is gone. A read that gives no error and not the
// whole frame (nothing, or a short one) is no proof that another frame is in its place.
func TestLook4d1WhatAPassingReadIs(t *testing.T) {
	for name, c := range map[string]struct {
		how   func(raw []byte) ([]byte, error)
		proof bool
	}{
		"an error":               {func([]byte) ([]byte, error) { return nil, fsapi.IO }, false},
		"not found, as an error": {func([]byte) ([]byte, error) { return nil, fsapi.NotFound }, false},
		"a deadline":             {func([]byte) ([]byte, error) { return nil, fmt.Errorf("read: %w", errors.New("deadline")) }, false},
		"gone":                   {func([]byte) ([]byte, error) { return nil, fmt.Errorf("trim: %w", sequencer.ErrCertificateGone) }, true},
		"nothing and no error":   {func([]byte) ([]byte, error) { return nil, nil }, false},
		"a short read":           {func(raw []byte) ([]byte, error) { return raw[:len(raw)/2], nil }, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPair(t)
			p.word()
			p.writes(2*sequencer.MaxUnseen + 7)
			p.machine.ReadFrom(&flakyReader{p: p, bad: 3, how: c.how})
			var first error
			for range 5 {
				if _, err := p.machine.NextPart(); err != nil && first == nil {
					first = err
				}
			}
			if first == nil {
				t.Fatal("no read failed")
			}
			off := errors.Is(p.machine.RunsBlocked(), sequencer.ErrUnread)
			if off != c.proof {
				t.Errorf("counted as a proof: %v, want %v (%v)", off, c.proof, first)
			}
			if off {
				if len(p.stop) != 0 {
					t.Errorf("the trim still stops at %v", p.stop)
				}
				return
			}
			p.requireStop(0)
			p.catchUp()
			if got := p.own(); got != fsapi.OK {
				t.Errorf("A's own write after the reads work again: %v", got)
			}
			p.run(nil)
		})
	}
}

// Attack 3. An error that never passes ends as the text says: the stream runs out of
// room, A gives the row up, and the trim goes on. Until then nothing is given up and the
// trim stops.
func TestLook4d1AnErrorThatNeverPasses(t *testing.T) {
	p := newPair(t)
	p.word()
	p.writes(sequencer.MaxUnseen + 3)
	p.lost = true
	for range 50 {
		if _, err := p.machine.NextPart(); err == nil || errors.Is(err, sequencer.ErrUnread) {
			t.Fatal(err)
		}
	}
	p.requireStop(0)
	p.run(sequencer.ErrSilent)
	if got := p.own(); got != fsapi.Unavailable {
		t.Fatal(got)
	}
	p.writes(2) // others go on
	p.full.full = true
	p.write(launchO1)
	p.step(sequencer.Waiting)
	if len(p.stop) != 0 {
		t.Fatalf("the stream is full, B owes %d slots, and the trim stops at %v", sequencer.MaxUnseen+5, p.stop)
	}
	p.run(sequencer.ErrGivenUp)
	p.full.full = false
	p.step(sequencer.Granted)
}

// Attack 4. B's word may name A's own slot only once A has selected it, only with A's
// certificate, and only while B is its M. Each word that is refused changes nothing.
func TestLook4d1TheWordAboutAsOwnSlot(t *testing.T) {
	p := newPair(t)
	p.word()
	p.writes(3) // B lacks three certificates, and gets them with the grant

	p.write(launchA)
	p.step(sequencer.Granted)
	o := p.origin(launchA)
	o.stage()
	choice := o.choose(true) // B holds the grant with A's certificates; nothing is selected
	head := *p.machine.Last()
	guess := head
	guess.Slot.Serial++
	k := p.b.Known()
	k.Last = &guess
	if err := p.machine.PartnerSays(k); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("a word about a slot that A has not selected: %v", err)
	}
	if err := p.machine.Choose(t.Context(), choice); err != nil {
		t.Fatal(err)
	}
	proof := o.protect() // B took the result
	honest := p.b.Known()
	if honest.Last == nil || honest.Last.Slot.Serial != 4 {
		t.Fatalf("B's word: %+v", honest.Last)
	}
	other := honest
	other.Order[0]++
	other.Last = nil
	// the same slot from an order made again is the loss, not the word: tried last
	p.says(honest)
	p.says(honest) // twice
	if tail, _ := p.machine.InRAM(); tail != 3 {
		t.Fatalf("%d certificates in the row before Protect", tail)
	}
	p.net.fail = true // PUBLISHED does not go out: the slot is protected, and not gone
	if err := p.machine.Protect(t.Context(), proof); err == nil {
		t.Fatal("no error")
	}
	p.net.fail = false
	p.says(honest)
	if err := p.machine.Resend(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.says(honest) // and late, when it is the head
	if tail, parts := p.machine.InRAM(); tail != 0 || parts != 0 || len(p.stop) != 0 {
		t.Fatalf("%d certificates, %d parts, the trim stops at %v", tail, parts, p.stop)
	}
	if got := p.own(); got != fsapi.OK {
		t.Fatal(got)
	}
	p.run(nil)

	// A slot of another node, selected: B is not its M and cannot know it.
	p.write(launchO1)
	p.step(sequencer.Granted)
	o1 := p.origin(launchO1)
	o1.stage()
	if err := p.machine.Choose(t.Context(), o1.choose(true)); err != nil {
		t.Fatal(err)
	}
	proof = o1.protect()
	k = p.b.Known()
	k.Last = &o1.cut
	if err := p.machine.PartnerSays(k); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("a word about a selected slot whose M is A: %v", err)
	}
	if err := p.machine.Protect(t.Context(), proof); err != nil {
		t.Fatal(err)
	}
	p.catchUp()
	if got := p.own(); got != fsapi.OK {
		t.Fatal(got)
	}

	// The same window, and the word comes from another order: lost, not INVALID.
	p.write(launchA)
	p.step(sequencer.Granted)
	o.stage()
	if err := p.machine.Choose(t.Context(), o.choose(true)); err != nil {
		t.Fatal(err)
	}
	proof = o.protect()
	other.Last = p.b.Known().Last
	p.says(other)
	if !errors.Is(p.machine.Stuck(), sequencer.ErrLost) {
		t.Fatal("another order names A's slot, and A is not stuck")
	}
	if err := p.machine.Protect(t.Context(), proof); err != nil {
		t.Fatal(err)
	}
	if err := p.machine.Stuck(); err != nil {
		t.Fatal(err)
	}
	if got := p.own(); got != fsapi.Unavailable {
		t.Fatal(got)
	}
	p.writes(2)
}

// Attack 4. The first word may come in the window too.
func TestLook4d1TheFirstWordInTheWindow(t *testing.T) {
	p := newPair(t)
	p.write(launchA) // the first slot needs no word
	p.step(sequencer.Granted)
	o := p.origin(launchA)
	o.stage()
	if err := p.machine.Choose(t.Context(), o.choose(true)); err != nil {
		t.Fatal(err)
	}
	proof := o.protect()
	p.word()
	if err := p.machine.Protect(t.Context(), proof); err != nil {
		t.Fatal(err)
	}
	p.word()
	p.run(nil)
	p.writes(2)
	p.catchUp()
	if got := p.own(); got != fsapi.OK {
		t.Fatal(got)
	}
}

// chooseAfter is origin.choose(true) for a grant that M has prepared already.
func (o *origin) chooseAfter(prepared record.NormalRef) sequencer.Choice {
	o.f.t.Helper()
	o.choice, _ = o.own(record.OriginChoice{Grant: o.grant, Slot: o.g.Slot, Choice: 1, Fragment: []record.NormalRef{o.fragment}, Prepared: &prepared})
	o.accepted = o.accept(2, o.choice)
	return sequencer.Choice{Grant: o.grant, Choice: o.choice, Acceptance: o.accepted, Sources: o.sources(o.choice)}
}

// Attack 5. A's own ordinary slot is open at a B that is lost. Is it necessary to refuse
// the others, and does it end?
//
// It ends in each state of the slot if B's ordinary role has the grant, and what was
// refused meanwhile can come again as the same operation. If B's order was made again it
// never ends under this authority (the next test).
func TestLook4d1TheOthersBesideAsOpenSlot(t *testing.T) {
	for _, at := range []string{"prepared", "chosen", "selected", "published and not said"} {
		t.Run(at, func(t *testing.T) {
			p := newPair(t)
			p.word()
			p.writes(2)
			p.write(launchA)
			p.step(sequencer.Granted)
			o := p.origin(launchA)
			o.stage()
			var choice sequencer.Choice
			var proof sequencer.Protected
			var prepared record.NormalRef
			if at == "prepared" {
				var err error
				if prepared, err = o.tryAccept(1, o.grant); err != nil {
					t.Fatal(err)
				}
			} else {
				choice = o.choose(true)
			}
			if at == "selected" || at == "published and not said" {
				if err := p.machine.Choose(t.Context(), choice); err != nil {
					t.Fatal(err)
				}
				proof = o.protect()
			}
			if at == "published and not said" {
				p.net.fail = true
				if err := p.machine.Protect(t.Context(), proof); err == nil {
					t.Fatal("no error")
				}
				p.net.fail = false
			}
			p.loseB(true)
			if !errors.Is(p.machine.Stuck(), sequencer.ErrLost) {
				t.Fatal("not stuck")
			}
			first := p.count + 1
			for range 3 {
				p.write(launchO1)
				p.step(sequencer.Denied)
			}
			p.step(sequencer.Waiting)
			if err := p.machine.SubmitBarrier(sequencer.BarrierRequest{Operation: uid(120), Origin: p.stream(launchO1.Node), Launch: launchO1, Scope: sequencer.FileSync}); !errors.Is(err, sequencer.ErrLost) {
				t.Fatalf("a barrier: %v", err)
			}
			if at == "published and not said" {
				// The slot is protected and in the view. Only PUBLISHED is missing, and A
				// still tells everybody that the holder may never end.
				t.Logf("the slot is protected, and writes of others are refused until PUBLISHED goes out: %v", p.machine.Stuck())
			}
			switch at {
			case "prepared":
				choice = o.chooseAfter(prepared)
				fallthrough
			case "chosen":
				if err := p.machine.Choose(t.Context(), choice); err != nil {
					t.Fatal(err)
				}
				proof = o.protect()
			}
			if err := p.machine.Protect(t.Context(), proof); err != nil {
				t.Fatal(err)
			}
			if err := p.machine.Stuck(); err != nil {
				t.Fatalf("the slot ended: %v", err)
			}
			p.count = first - 1 // the three that were refused, again
			p.writes(3)
			if got := p.own(); got != fsapi.Unavailable {
				t.Fatal(got)
			}
			if replies := p.replies(); len(replies) != 4 {
				t.Fatalf("replies %v", replies)
			}
			p.submitBarrier(launchO1, 9)
			p.settleStrict()
		})
	}
}

// Attack 5. The grant went out, and B was lost before it had the grant: the session
// ended, and by item 2 A sends the certificates and the grant again. B's ordinary role is
// well and would take the slot, but A forgot the row when it heard of the loss, so B gets
// no certificate and refuses. The slot then never ends, and the trim no longer keeps
// what it would need.
func TestLook4d1AGrantThatMustGoAgainToALostB(t *testing.T) {
	for _, owed := range []int{0, 2} {
		p := newPair(t)
		p.word()
		p.writes(owed)
		p.write(launchA)
		p.step(sequencer.Granted)
		before := len(p.machine.Unseen())
		p.loseB(true)
		o := p.origin(launchA)
		o.stage()
		prepared, err := o.tryAccept(1, o.grant)
		if err != nil {
			t.Errorf("B lacks %d certificates, A sends %d of %d again, and the trim stops at %v: %v", owed, len(p.machine.Unseen()), before, p.stop, err)
			continue
		}
		if err := p.machine.Choose(t.Context(), o.chooseAfter(prepared)); err != nil {
			t.Fatal(err)
		}
		if err := p.machine.Protect(t.Context(), o.protect()); err != nil {
			t.Fatal(err)
		}
	}
}

// The other half of attack 5: with an order made again nothing closes the slot, neither
// B's old word nor a DECLINE of A as origin, which needs M as well.
func TestLook4d1AnOpenSlotAtABMadeAgain(t *testing.T) {
	p := newPair(t)
	p.word()
	p.write(launchA)
	p.step(sequencer.Granted)
	o := p.origin(launchA)
	o.stage()
	p.makeB()
	p.says(p.told[0])
	if _, err := o.tryAccept(1, o.grant); err == nil {
		t.Fatal("the B made again took the grant")
	}
	p.now = p.now.Add(100 * sequencer.HolderWait)
	p.overdue(false) // nothing answers the slot itself
	for range 3 {
		p.write(launchO1)
		p.step(sequencer.Denied)
		p.step(sequencer.Waiting)
	}
	if !errors.Is(p.machine.Stuck(), sequencer.ErrLost) || len(p.chain()) != 1 {
		t.Fatal("not stuck")
	}
}
