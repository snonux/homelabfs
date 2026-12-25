package orderwire

import (
	"bytes"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// A message of the phase engine carries frames of several creators as evidence. A frame
// goes over the wire only from its creator, as a live DATA of its own, and once. The book
// keeps the frames of the newest slots, those sent and those received, and puts a message
// together again when its last frame comes.
//
// A phase choice or result needs no DURABLE: an origin sends it only after the sync (P3
// and P6 of the phase rule), so the frame itself says that the stream is durable through
// it. A DURABLE travels on another connection and could overtake it.

// maxSlots bounds the slots in the book. A closure has one open at a time.
const maxSlots = 4

type book struct {
	mu    sync.Mutex
	slots map[record.NormalRef]*slot
}

type slot struct {
	header                                        record.TxnSlot
	prepared, fragment, choice, selection, result []byte
}

// Phase reports a frame that belongs to a phase grant, or is one.
func Phase(frame []byte) bool {
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return false
	}
	grant, _, err := named(r, frame)
	return err == nil && grant.Kind != record.NormalGrantKind && grant != record.NormalRef{}
}

// named is the grant that r is or speaks of, and its serial; the zero one if there is none.
func named(r record.NormalRecord, frame []byte) (record.NormalRef, uint64, error) {
	switch p := r.Payload.(type) {
	case record.OriginFragment:
		grant, err := record.DecodeNormal(p.GrantBytes)
		if err != nil {
			return record.NormalRef{}, 0, err
		}
		h, _ := record.PhaseGrant(grant.Payload) // none for an ordinary grant
		ref, err := record.NormalReference(p.GrantBytes)
		return ref, h.Slot.Serial, err
	case record.OriginChoice:
		return p.Grant, p.Slot.Serial, nil
	case record.MemoryAcceptance:
		return p.Grant, p.Slot.Serial, nil
	case record.SlotSelection:
		return p.Grant, p.Slot.Serial, nil
	case record.NormalResult:
		return p.Grant, p.Selected.Slot.Serial, nil
	}
	if h, ok := record.PhaseGrant(r.Payload); ok {
		ref, err := record.NormalReference(frame)
		return ref, h.Slot.Serial, err
	}
	return record.NormalRef{}, 0, nil
}

// creates refuses a frame of a slot from a peer that is not the party that creates it. The
// Authorizer knows the peers' roles, but not who has which part in this slot.
func creates(r record.NormalRecord, h record.TxnSlot, from record.Launch) error {
	party := h.Slot.Sequencer // its grant and selection
	switch r.Payload.(type) {
	case record.OriginFragment, record.OriginChoice, record.NormalResult:
		party = h.OriginLaunch
	case record.MemoryAcceptance:
		party = h.Recipient
	}
	if from != party || r.Creator != from {
		return fmt.Errorf("%w: a %T of slot %d from another node", ErrRole, r.Payload, h.Slot.Serial)
	}
	return nil
}

// open returns the slot of a grant, a new one if it is not in the book.
func (b *book) open(grant record.NormalRef, header record.TxnSlot) {
	if b.slots[grant] != nil {
		return
	}
	if b.slots == nil {
		b.slots = map[record.NormalRef]*slot{}
	}
	b.slots[grant] = &slot{header: header}
	if len(b.slots) <= maxSlots {
		return
	}
	oldest := grant
	for ref, s := range b.slots {
		if s.header.Slot.Serial < b.slots[oldest].header.Slot.Serial {
			oldest = ref
		}
	}
	delete(b.slots, oldest)
}

func (b *book) newest() (serial uint64) {
	for _, s := range b.slots {
		serial = max(serial, s.header.Slot.Serial)
	}
	return serial
}

func (b *book) find(grant record.NormalRef) (*slot, error) {
	if s := b.slots[grant]; s != nil {
		return s, nil
	}
	return nil, fmt.Errorf("orderwire: a frame of slot %s:%d without its grant: %w", grant.Stream.Volume, grant.Sequence, origintxn.ErrUnknown)
}

// out returns the frames of m that its sender created, in the order in which they go.
func (b *book) out(m origintxn.Message) ([][]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	frames := map[origintxn.Kind]int{origintxn.MsgGrant: 1, origintxn.MsgPrepared: 1, origintxn.MsgChoice: 2, origintxn.MsgChoiceAccept: 4, origintxn.MsgSelection: 1, origintxn.MsgResult: 2, origintxn.MsgResultAccept: 2}[m.Kind]
	if frames == 0 || len(m.Frames) != frames {
		return nil, fmt.Errorf("%w: message kind %d with %d frames", ErrRole, m.Kind, len(m.Frames))
	}
	if m.Kind == origintxn.MsgGrant {
		r, err := record.DecodeNormal(m.Frames[0])
		if err != nil {
			return nil, err
		}
		h, ok := record.PhaseGrant(r.Payload)
		if !ok {
			return nil, ErrRole
		}
		b.open(m.Grant, h)
		return m.Frames, nil
	}
	s, err := b.find(m.Grant)
	if err != nil {
		return nil, err
	}
	switch m.Kind {
	case origintxn.MsgChoice:
		s.fragment, s.choice = m.Frames[0], m.Frames[1]
	case origintxn.MsgChoiceAccept: // fragment and choice are the other side's
		return [][]byte{m.Frames[0], m.Frames[3]}, nil
	case origintxn.MsgSelection:
		s.selection = m.Frames[0]
	case origintxn.MsgResult:
		s.result = m.Frames[0]
		if m.From != s.header.Slot.Sequencer { // the selection is the other side's
			return m.Frames[:1], nil
		}
		return [][]byte{m.Frames[1], m.Frames[0]}, nil // the selection first, for the result completes
	case origintxn.MsgResultAccept:
		return m.Frames[1:], nil
	}
	return m.Frames, nil
}

// in takes a frame for self and returns the message that it completes, or nil.
func (b *book) in(self, from record.Launch, frame []byte) (*origintxn.Message, error) {
	frame = bytes.Clone(frame) // it stays in the book
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return nil, err
	}
	grant, serial, err := named(r, frame)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	m := &origintxn.Message{From: from, To: self, Grant: grant}
	if h, ok := record.PhaseGrant(r.Payload); ok {
		if err := creates(r, h, from); err != nil {
			return nil, err
		}
		b.open(grant, h)
		m.Kind, m.Frames, m.Memory = origintxn.MsgGrant, [][]byte{frame}, h.Recipient == self
		return m, nil
	}
	s, err := b.find(grant)
	if err != nil {
		if b.newest() > serial {
			return nil, nil // a late repeat of a slot that ended
		}
		return nil, err
	}
	if err := creates(r, s.header, from); err != nil {
		return nil, err
	}
	switch p := r.Payload.(type) {
	case record.OriginFragment:
		s.fragment = frame
		return nil, nil
	case record.OriginChoice:
		s.choice = frame
		m.Kind, m.Frames, m.Through = origintxn.MsgChoice, [][]byte{s.fragment, s.choice}, r.Sequence
	case record.SlotSelection:
		s.selection = frame
		if s.header.OriginLaunch != self {
			return nil, nil // B, which gets the result behind it
		}
		m.Kind, m.Frames = origintxn.MsgSelection, [][]byte{frame}
	case record.NormalResult:
		s.result = frame
		m.Kind, m.Frames, m.Through = origintxn.MsgResult, [][]byte{s.result, s.selection}, r.Sequence
	case record.MemoryAcceptance:
		switch p.Phase {
		case 1:
			// It comes again before a CHOICE_ACCEPT. The origin sends its choice for each
			// one, so a repeat would go round for ever.
			if s.prepared != nil {
				return nil, nil
			}
			s.prepared = frame
			m.Kind, m.Frames = origintxn.MsgPrepared, [][]byte{frame}
		case 2:
			m.Kind, m.Frames = origintxn.MsgChoiceAccept, [][]byte{s.prepared, s.fragment, s.choice, frame}
		default:
			m.Kind, m.Frames = origintxn.MsgResultAccept, [][]byte{s.result, frame}
		}
	}
	for _, f := range m.Frames {
		if f == nil {
			return nil, fmt.Errorf("orderwire: message kind %d lacks a frame: %w", m.Kind, origintxn.ErrBinding)
		}
	}
	return m, nil
}
