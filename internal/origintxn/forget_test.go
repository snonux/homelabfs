package origintxn

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// lastComplete is the cut of the COMPLETE before the last RESULT.
func (r *rig) lastComplete() record.SelectedRef {
	r.t.Helper()
	g, err := decodeGrant(r.seq.frames[r.seq.issued[len(r.seq.issued)-1]])
	if err != nil {
		r.t.Fatal(err)
	}
	return *g.header.Predecessor
}

func (r *rig) forget(below uint64) {
	r.t.Helper()
	had := func(ref record.NormalRef) bool { _, ok := r.seq.Frame(ref); return ok }
	named := map[record.NormalRef]bool{}
	for _, x := range r.seq.retired {
		if x.latest != nil && !x.closed {
			named[x.latest.ref] = had(x.latest.ref) // the next floor, or CLOSED, names it
		}
	}
	for _, e := range r.seq.ended {
		if e.serial < below {
			continue
		}
		for _, ref := range e.refs {
			deps, err := record.NormalFrameDependencies(r.seq.frames[ref])
			if err != nil {
				r.t.Fatal(err)
			}
			for _, dep := range deps {
				named[dep] = had(dep)
			}
		}
	}
	if err := r.seq.Forget(below); err != nil {
		r.t.Fatal(err)
	}
	for ref, before := range named {
		if before && !had(ref) {
			r.t.Fatalf("below slot %d a frame of kind %d went that a slot which stays names, or the next record", below, ref.Kind)
		}
	}
	for l := range r.org {
		r.org[l].Forget(r.seq.hash, below)
	}
	for l := range r.mem {
		r.mem[l].Forget(below)
	}
	for l, o := range r.org {
		if len(o.replies) != 0 {
			r.t.Fatalf("node %x keeps %d replies", l.Node[:1], len(o.replies))
		}
	}
}

// After each transaction all that is before its last slot is forgotten. The next one is still whole for the verifier, the
// sessions' floors and the close still name what they must, answers come again, and nothing grows.
func TestTheEngineGoesOnAboveWhatItForgot(t *testing.T) {
	r := newRig(t, 0)
	r.setup(r.la)
	origins := []record.Launch{r.la, r.lw, r.lc}
	var visible *record.SelectedRef
	for n := uint64(1); n <= 24; n++ {
		code := r.planner.code
		if n%5 == 0 {
			r.planner.code = 1 // rejected
		}
		rid := r.execute(origins[n%3], n, "b")
		r.run()
		r.clean()
		r.planner.code = code
		if n%5 != 0 {
			cut := r.lastComplete()
			if _, err := record.VerifyTxnCommitted(r.seq.hash, r.la, cut, visible, r.seq); err != nil {
				t.Fatalf("transaction %d: %v", n, err)
			}
			visible = &cut
		}
		last := *r.seq.Cut()
		if err := record.VerifyTxnUnseen(r.seq.hash, r.la, last, visible, r.seq); err != nil {
			t.Fatalf("behind transaction %d: %v", n, err)
		}
		visible = &last // what a verifier proved
		r.forget(last.Slot.Serial)
		if p, ok := r.seq.Progress(rid); !ok || p.Reply.Outcome == nil {
			t.Fatalf("the answer of %d is gone: %+v", n, p)
		}
		if n%8 == 0 {
			if err := r.seq.RetireSession(r.la, r.owned(), r.session, n-2); err != nil {
				t.Fatal(err)
			}
			r.run()
			r.clean()
			g, err := decodeGrant(r.seq.frames[r.seq.issued[len(r.seq.issued)-1]])
			if err != nil {
				t.Fatal(err)
			}
			floor := g.rec.Payload.(record.TxnFloor)
			if want := 6 + 2*min(int(n/8)-1, 1); len(floor.Terminal) != want {
				t.Fatalf("floor %d names %d results, not %d", n, len(floor.Terminal), want)
			}
		}
		slots := 0
		for _, m := range r.mem {
			slots += m.Slots()
		}
		for _, o := range r.org {
			slots += len(o.slots)
		}
		if len(r.seq.frames) > 90 || slots > 4 || len(r.seq.finished) > 12 || len(r.seq.accepted) > 12 {
			t.Fatalf("behind transaction %d: %d frames, %d slots at the others", n, len(r.seq.frames), slots)
		}
	}
	if err := r.seq.RetireSession(r.la, r.owned(), r.session, 24); err != nil {
		t.Fatal(err)
	}
	r.run()
	r.forget(r.seq.serial)
	if err := r.seq.CloseSession(r.la, r.owned(), r.session); err != nil {
		t.Fatal(err)
	}
	r.run()
	r.clean()
	if s := r.seq.Session(r.session); !s.Closed {
		t.Fatalf("%+v", s)
	}
}

// owned is a fresh operation of the origin A.
func (r *rig) owned() record.UUID {
	op := r.op()
	r.org[r.la].Own(op)
	return op
}

// Whatever comes once more of a slot that is forgotten changes nothing: no second choice, no acceptance, no message.
func TestAMessageForAForgottenSlotDoesNothing(t *testing.T) {
	for _, decline := range []bool{false, true} {
		r := newRig(t, 0)
		var seen []Message
		r.hold = func(m Message) bool { seen = append(seen, m); return false }
		r.setup(r.la)
		r.execute(r.lw, 1, "b")
		if decline {
			r.org[r.lw].Decline = 2
		}
		r.run()
		r.execute(r.la, 2, "b")
		r.run()
		r.clean()
		r.forget(r.seq.serial)
		before, frames := map[record.Launch]int{}, len(r.seq.frames)
		for l, log := range r.logs {
			before[l] = len(log.durable) + len(log.volatile)
		}
		r.hold = nil
		for _, m := range seen {
			if m.Kind == MsgDomain || m.Kind == MsgReply || m.Grant == r.seq.issued[len(r.seq.issued)-1] {
				continue
			}
			r.failed = nil
			r.deliver(m)
			for _, err := range r.failed {
				if !errors.Is(err, ErrUnknown) || m.Memory || m.Kind == MsgChoice || m.Kind == MsgResult {
					t.Fatalf("message kind %d: %v", m.Kind, err)
				}
			}
			r.drain()
			if len(r.queue) != 0 {
				t.Fatalf("message kind %d is answered with kind %d", m.Kind, r.queue[0].Kind)
			}
		}
		for l, log := range r.logs {
			if n := len(log.durable) + len(log.volatile); n != before[l] || len(r.org[l].early) != 0 {
				t.Fatalf("node %x wrote %d frames more, and %d wait", l.Node[:1], n-before[l], len(r.org[l].early))
			}
		}
		if len(r.seq.frames) != frames {
			t.Fatal("A keeps something of them")
		}
	}
}

// Nothing goes at a place inside a transaction, nor above the open slot.
func TestNothingIsForgottenInsideATransaction(t *testing.T) {
	r := newRig(t, 0)
	r.setup(r.la)
	r.autoAck = false
	r.execute(r.la, 1, "b")
	r.run()
	r.clean()
	frames, serial := len(r.seq.frames), r.seq.serial
	for below := serial; below > serial-8; below-- {
		if err := r.seq.Forget(below); err == nil || len(r.seq.frames) != frames {
			t.Fatalf("below %d of %d: %v, %d of %d frames", below, serial, err, len(r.seq.frames), frames)
		}
	}
	r.hold = func(m Message) bool { return m.Kind == MsgChoice }
	for _, d := range r.domains {
		if err := r.seq.AckDomain(r.request1(), d.ID, record.Hash{1}); err != nil {
			t.Fatal(err)
		}
	}
	r.run()
	if err := r.seq.Forget(r.seq.serial + 1); err == nil || r.seq.cur == nil {
		t.Fatal("the open slot is no obstacle")
	}
	// A memory keeps a slot whose result it has not accepted.
	r.mem[r.lb].Forget(r.seq.serial + 1)
	if n := r.mem[r.lb].Slots(); n != 1 {
		t.Fatalf("B holds %d slots", n)
	}
	r.release()
	r.run()
	r.clean()

	// The open slot of a floor is no part of a transaction, and still it is not over.
	r.hold = func(m Message) bool { return m.Kind == MsgResult }
	if err := r.seq.RetireSession(r.la, r.owned(), r.session, 1); err != nil {
		t.Fatal(err)
	}
	r.run()
	frames = len(r.seq.frames)
	if err := r.seq.Forget(r.seq.serial + 1); err == nil || r.seq.cur == nil || len(r.seq.frames) != frames {
		t.Fatalf("the open floor: %v, %d of %d frames", err, len(r.seq.frames), frames)
	}
	r.release()
	r.run()
	r.clean()
}

func (r *rig) request1() record.RequestID { return record.RequestID{Session: r.session, Number: 1} }
