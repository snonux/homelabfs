package origintxn

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// Alone is an Order, a Gate and the memory roles' orders of an engine that runs without a
// sequencer.Machine: in the tests and in the simulator, which no program imports. It
// gives runs their turn in the order of their submission and always has room. Beside a
// Machine it would be a second giver of serials, so no other program file may name it
// (TestNoProductionPathAllowsRuns).
type Alone struct {
	authority record.NormalAuthority
	hash      record.Hash
	base      uint64
	next      map[record.UUID]uint64 // last position of A's stream of each volume
	turns     []*aloneTurn           // not ended yet
	last      *record.SelectedRef    // of the last certificate
	head      *record.SelectedRef    // the last protected slot
	unseen    [][]byte               // certificates since the last grant to B
	partner   *memory.OneOrder
	err       error
}

// NewAlone returns the order of a fresh chain under authority, whose generations go on
// from base.
func NewAlone(authority record.NormalAuthority, base uint64) (*Alone, error) {
	hash, err := record.NormalAuthorityHash(authority)
	if err != nil {
		return nil, err
	}
	return &Alone{authority: authority, hash: hash, base: base, next: map[record.UUID]uint64{}}, nil
}

// Share gives a memory role its order. B's learns A's certificates here, without a wire.
func (o *Alone) Share(m *Memory, baseline record.Hash) error {
	self, head := m.streams.self, (func() *record.SelectedRef)(nil)
	if self == o.authority.Sequencer {
		head = func() *record.SelectedRef { return o.last }
	}
	order, err := memory.NewOneOrder(self, o.authority, baseline, head)
	if err != nil {
		return err
	}
	if err := m.Share(order, baseline); err != nil {
		return err
	}
	if head == nil {
		o.partner = order
	}
	return nil
}

// Place is the Placer of A's streams. It keeps the positions only.
func (o *Alone) Place(volume record.UUID, encode Encode) error {
	if _, _, err := encode(o.next[volume] + 1); err != nil {
		return err
	}
	o.next[volume]++
	return nil
}

// SubmitRun implements Order.
func (o *Alone) SubmitRun(RunRequest) (Turn, error) {
	t := &aloneTurn{o: o}
	o.turns = append(o.turns, t)
	return t, nil
}

// Head implements Order.
func (o *Alone) Head() *record.SelectedRef { return o.head }

// Base implements Order.
func (o *Alone) Base() uint64 { return o.base }

// Enter implements Gate.
func (o *Alone) Enter(RunRequest) (bool, error) { return true, nil }

// Leave implements Gate.
func (o *Alone) Leave(RunRequest) {}

type aloneTurn struct{ o *Alone }

func (t *aloneTurn) State() TurnState {
	switch {
	case t.o.err != nil:
		return TurnFailed
	case len(t.o.turns) > 0 && t.o.turns[0] == t:
		return TurnHeld
	}
	return TurnQueued
}

func (t *aloneTurn) Err() error { return t.o.err }

func (t *aloneTurn) Waits(error) {}

func (t *aloneTurn) Next() (record.OrderedSlot, *record.SelectedRef) {
	serial := uint64(1)
	if t.o.last != nil {
		serial = t.o.last.Slot.Serial + 1
	}
	return record.OrderedSlot{Authority: t.o.hash, Sequencer: t.o.authority.Sequencer, Serial: serial}, t.o.last
}

func (t *aloneTurn) Grant(slot record.OrderedSlot, volume record.UUID, encode Encode) error {
	if next, _ := t.Next(); t.State() != TurnHeld || slot != next {
		return fmt.Errorf("origintxn: slot %d is not the next one", slot.Serial)
	}
	return t.o.Place(volume, encode)
}

func (t *aloneTurn) Select(slot record.OrderedSlot, volume record.UUID, encode Encode) error {
	return t.o.Place(volume, func(n uint64) ([]byte, record.NormalRef, error) {
		raw, ref, err := encode(n)
		if err == nil {
			t.o.last, t.o.unseen = &record.SelectedRef{Slot: slot, Certificate: ref}, append(t.o.unseen, raw)
		}
		return raw, ref, err
	})
}

// ToPartner gives B what it lacks. A B that refuses it refuses the grant too, by name.
func (t *aloneTurn) ToPartner() {
	if t.o.partner != nil && t.o.partner.Learn(t.o.unseen) == nil {
		t.o.unseen = nil
	}
}

func (t *aloneTurn) End(last *record.SelectedRef, _ []record.SourceCoverage) error {
	if last != nil {
		t.o.head = last
	}
	t.o.turns = t.o.turns[1:]
	return nil
}

func (t *aloneTurn) Fail(err error) { t.o.err = err }
