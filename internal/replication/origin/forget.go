package origin

import "git.buetow.org/homelabfs/internal/journal/record"

// What an origin gives up of its finished operations (task 9d5, slice 6c7;
// docs/design/Core-client-release.md, "O's memory"). Without it every operation stays, with its
// request, grant and grant frame, for as long as the origin lives.

// ForgetAnswered drops every operation that is over: Replied, or denied by A before any grant.
// Its caller says with it that nobody asks for an earlier operation again: Status and Outcome do
// not know it afterwards, and Submit would take its ID for a new one, which A then refuses.
//
// Whatever is in doubt stays, whoever stopped waiting for it, and so does a withdrawn operation:
// should its grant come all the same, only this origin can decline it. Of all that was
// forgotten the newest cut stays, by which Return judges M and late knows a late message.
func (o *Origin) ForgetAnswered() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.forgotten = o.newest()
	for id, op := range o.ops {
		if op.state != Replied && !op.refused {
			continue
		}
		delete(o.ops, id)
		if op.grantFrame != nil {
			delete(o.grants, op.grantRef)
		}
	}
}

// ForgetBarriers drops every barrier that A attested or refused, under the same word of its
// caller, and returns how many are left. A answers a barrier once, and then takes nothing
// more for it. One that is uncertain or blocked stays, since A may still hold its cut.
func (o *Origin) ForgetBarriers() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	for id, b := range o.barriers {
		if b.state == BarrierDone || b.state == BarrierRefused {
			delete(o.barriers, id)
		}
	}
	return len(o.barriers)
}

// late reports whether slot can only be one that is over, so that a message about it which
// matches no operation here has nothing left to say. A opens a slot only after the one before
// has ended, and a slot with a grant to this origin ends only by this origin's own durable
// choice. So nothing up to the newest slot that A published to it waits for it any more, unless
// its operation is still known, and that is for the caller to look at first.
//
// A slot of another authority or sequencer is never late, and without ForgetAnswered none is.
func (o *Origin) late(slot record.OrderedSlot) bool {
	f := o.forgotten
	return f != nil && slot.Authority == f.Slot.Authority && slot.Sequencer == f.Slot.Sequencer && slot.Serial <= f.Slot.Serial
}

// lateCut is late for a message that names the certificate of its slot. For the newest forgotten
// slot that is known, and another one contradicts it.
func (o *Origin) lateCut(cut record.SelectedRef) bool {
	return o.late(cut.Slot) && (cut.Slot.Serial < o.forgotten.Slot.Serial || cut == *o.forgotten)
}
