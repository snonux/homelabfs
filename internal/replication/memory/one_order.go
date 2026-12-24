package memory

import (
	"errors"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// OneOrder is what the two memory roles of one node, the ordinary one (Recipient) and
// the one of the phase engine (origintxn.Memory), know together about A's one order:
// the last slot that either of them saw protected and the one that is open now
// (docs/spec/Transactions/05-one-order.md, item 6). Each reservation of either role goes
// through Admit. Used only with runs enabled; a Recipient without one checks as before.
type OneOrder struct {
	self, sequencer     record.Launch
	authority, baseline record.Hash
	head                func() *record.SelectedRef // M is A: the last slot of A's Machine
	descent             bool                       // false: phasesAlone

	mu   sync.Mutex
	last *record.SelectedRef // the last slot that this node saw protected, or was proved
	open *reserved
	lost bool
}

type reserved struct {
	grant record.NormalRef
	slot  record.OrderedSlot
}

// NewOneOrder returns the order of self's two memory roles under authority. If self is
// A, head gives the last slot of its Machine (sequencer.Machine.Last); it is called
// where A's steps run, under the stream lock. If self is B, head is nil: B gets A's
// certificates.
func NewOneOrder(self record.Launch, authority record.NormalAuthority, baseline record.Hash, head func() *record.SelectedRef) (*OneOrder, error) {
	hash, err := record.NormalAuthorityHash(authority)
	if err != nil {
		return nil, err
	}
	if self != authority.Sequencer && self != authority.OwnerPartner {
		return nil, ErrRole
	}
	if baseline == (record.Hash{}) || (self == authority.Sequencer) != (head != nil) {
		return nil, errors.New("memory: one order needs a baseline, and A's head exactly on A")
	}
	return &OneOrder{self: self, sequencer: authority.Sequencer, authority: hash, baseline: baseline, head: head, descent: true}, nil
}

// PhasesAlone returns the order of a phase engine that gives out its own serials: it
// refuses a second grant of a serial, a grant beside an open one and a fork of the last
// slot, and does not know what went to the other M, so it ignores certificates. It goes
// with those serials (4d).
func PhasesAlone(self record.Launch, authority record.NormalAuthority) *OneOrder {
	hash, _ := record.NormalAuthorityHash(authority) // an invalid one matches no slot
	return &OneOrder{self: self, sequencer: authority.Sequencer, authority: hash}
}

// Lose makes the order refuse every new slot of either role: this M does not know what an
// earlier one of the same launch retained.
func (o *OneOrder) Lose() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.lost = true
}

// Binds reports whether o was made for this launch, authority and baseline.
func (o *OneOrder) Binds(self record.Launch, authority, baseline record.Hash) bool {
	return o.descent && o.self == self && o.authority == authority && o.baseline == baseline
}

// Empty reports that no slot was admitted yet.
func (o *OneOrder) Empty() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.last == nil && o.open == nil
}

// Reservation is one grant that a memory role is asked to retain, ordinary or phase.
// Certificates are A's, oldest first and without a gap: of each slot after the last one
// that this M knows, up to the predecessor. It skips older ones at the front. A itself
// needs none.
type Reservation struct {
	Grant        record.NormalRef
	Slot         record.OrderedSlot
	Predecessor  *record.SelectedRef
	Baseline     record.Hash
	Cuts         []record.NormalCut
	Certificates [][]byte
}

// Admit reserves the slot of r, or refuses: ErrConflict for a serial that either role
// has seen, ErrOrder for a slot beside an open one or one whose predecessor is not proved
// to descend from the last slot. undo takes a reservation back that M then could not
// retain. The caller asks once for each grant, and never again for one that it holds.
func (o *OneOrder) Admit(r Reservation) (undo func(), err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.lost {
		return nil, ErrLost
	}
	if r.Slot.Authority != o.authority || r.Slot.Sequencer != o.sequencer {
		return nil, ErrAuthority
	}
	if o.open != nil && o.open.slot != r.Slot {
		return nil, fmt.Errorf("%w: slot %d is open", ErrOrder, o.open.slot.Serial)
	}
	if o.open != nil || o.last != nil && r.Slot.Serial <= o.last.Slot.Serial {
		return nil, fmt.Errorf("%w: serial %d was given out before", ErrConflict, r.Slot.Serial)
	}
	if first := r.Slot.Serial == 1; first != (r.Predecessor == nil) || !first && r.Predecessor.Slot.Serial+1 != r.Slot.Serial {
		return nil, fmt.Errorf("%w: not the serial after the predecessor", ErrOrder)
	}
	for _, cut := range r.Cuts {
		if r.Predecessor == nil || cut.Selected != *r.Predecessor {
			return nil, fmt.Errorf("%w: a cut that is not the predecessor", ErrOrder)
		}
	}
	if o.descent {
		err = o.descends(r)
	} else {
		err = o.noFork(r)
	}
	if err != nil {
		return nil, err
	}
	before := o.last
	o.last, o.open = r.Predecessor, &reserved{grant: r.Grant, slot: r.Slot}
	return func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.open != nil && o.open.grant == r.Grant {
			o.last, o.open = before, nil
		}
	}, nil
}

// descends proves the predecessor. mu is held.
func (o *OneOrder) descends(r Reservation) error {
	if r.Predecessor == nil && r.Baseline != o.baseline {
		return fmt.Errorf("%w: the first slot names another baseline", ErrOrder)
	}
	if o.head == nil {
		at, err := o.follow(r.Certificates)
		if err != nil {
			return err
		}
		if !sameCut(at, r.Predecessor) {
			return fmt.Errorf("%w: the certificates do not lead to the predecessor", ErrOrder)
		}
		return nil
	}
	if !sameCut(o.head(), r.Predecessor) {
		return fmt.Errorf("%w: the predecessor is not the Machine's last slot", ErrOrder)
	}
	return o.noFork(r)
}

// noFork refuses another certificate at the last slot itself. mu is held.
func (o *OneOrder) noFork(r Reservation) error {
	if o.descent && len(r.Certificates) != 0 {
		return fmt.Errorf("%w: certificates that nobody asked for", ErrOrder)
	}
	if o.last != nil && (r.Predecessor == nil || r.Predecessor.Slot.Serial == o.last.Slot.Serial && *r.Predecessor != *o.last) {
		return fmt.Errorf("%w: a fork of the last slot", ErrOrder)
	}
	return nil
}

// Learn takes certificates ahead of a grant, so that a long time without a slot for B
// ends in no long proof: as in a Reservation, all of them or none. What B knows already
// may come again, for A cannot know that an answer (Taken) was lost. Beside an open slot
// only that is taken: A cannot know either that the grant behind it came through.
func (o *OneOrder) Learn(certificates [][]byte) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.head != nil || !o.descent {
		return ErrRole
	}
	if o.lost {
		return ErrLost
	}
	at, err := o.follow(certificates)
	if err != nil {
		return err
	}
	if o.open != nil && !sameCut(at, o.last) {
		return fmt.Errorf("%w: slot %d is open", ErrOrder, o.open.slot.Serial)
	}
	o.last = at
	return nil
}

// Taken is B's answer to Learn: the last slot whose certificate it has, nil if none. It
// has no answer beside an open slot, whose reservation may still be taken back.
func (o *OneOrder) Taken() *record.SelectedRef {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.open != nil || o.last == nil {
		return nil
	}
	last := *o.last
	return &last
}

// follow goes from the last known slot along A's certificates, each naming the one
// before it, and returns where they end. Those at the front that are not above the last
// known slot are skipped, but the one at that very slot must be the same. mu is held.
func (o *OneOrder) follow(certificates [][]byte) (*record.SelectedRef, error) {
	at := o.last
	var before *record.SelectedRef // in the row
	for i, raw := range certificates {
		rec, ref, err := decode(raw)
		if err != nil {
			return nil, err
		}
		s, ok := rec.Payload.(record.SlotSelection)
		if !ok || s.Slot.Authority != o.authority || s.Slot.Sequencer != o.sequencer { // the codec ties the creator to the sequencer
			return nil, fmt.Errorf("%w: not a certificate of A", ErrInvalid)
		}
		cut := &record.SelectedRef{Slot: s.Slot, Certificate: ref}
		if i > 0 && !sameCut(s.Predecessor, before) { // the codec ties the serial to the predecessor's
			return nil, fmt.Errorf("%w: certificate %d does not follow the one before it", ErrOrder, s.Slot.Serial)
		}
		before = cut
		if o.last != nil && s.Slot.Serial <= o.last.Slot.Serial {
			if s.Slot.Serial == o.last.Slot.Serial && *cut != *o.last {
				return nil, fmt.Errorf("%w: another certificate for the last known slot %d", ErrOrder, s.Slot.Serial)
			}
			continue
		}
		if !sameCut(s.Predecessor, at) {
			return nil, fmt.Errorf("%w: certificate %d does not follow the last known slot", ErrOrder, s.Slot.Serial)
		}
		at = cut
	}
	return at, nil
}

// Protected closes the open slot: M retained its result and its certificate, whose
// predecessor the role compared with the grant's.
func (o *OneOrder) Protected(grant, certificate record.NormalRef) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.open != nil && o.open.grant == grant {
		o.last, o.open = &record.SelectedRef{Slot: o.open.slot, Certificate: certificate}, nil
	}
}

// barrier refuses a barrier beside an open slot of either role, or behind the last one.
// On A its cuts are the Machine's last slot.
func (o *OneOrder) barrier(cuts []record.NormalCut) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.open != nil {
		return ErrState
	}
	for _, c := range cuts {
		cut := c.Selected
		if o.last != nil && (cut.Slot.Serial < o.last.Slot.Serial || cut.Slot.Serial == o.last.Slot.Serial && cut != *o.last) {
			return fmt.Errorf("%w: a barrier behind the last slot", ErrOrder)
		}
		if o.head != nil && !sameCut(o.head(), &cut) {
			return fmt.Errorf("%w: a barrier that does not name the Machine's last slot", ErrOrder)
		}
	}
	return nil
}

func sameCut(a, b *record.SelectedRef) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
