package origintxn

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Origin is O of the phase rule: it makes each phase grant of its own
// operations durable in its journal before M may accept its choice, and
// fixes the result after A's selection. A grant of an operation it does not
// own is DECLINEd, which has no semantic effect.
type Origin struct {
	streams *Streams
	log     Log
	own     map[record.UUID]bool
	slots   map[record.NormalRef]*originSlot
	early   map[record.NormalRef]decoded
	replies map[record.RequestID]Reply
	out     []Message
	sealed  map[record.Hash]bool
	below   map[record.Hash]uint64 // of an authority: the slots before it are forgotten (Forget)
	// broken is the first error of an append: the journal may have a hole there, so
	// nothing is written or sent any more.
	broken error
	// NoSync sends the choice and the result without syncing them
	// (NegativeSync of OriginTransactions.tla). Negative tests only.
	NoSync bool
	// Decline makes O decline its next grants (a restart that forgot the
	// operation); each DECLINE consumes one.
	Decline int
}

type originSlot struct {
	grant            grant
	fragment, choice decoded // set once written; a repeat syncs them again, and never writes others
	written          uint8   // the value of choice
	value            uint8   // the same once it is synced: only then it is sent
	result           decoded // as choice
	selection        []byte  // the one that result names
	fixed            bool    // result is synced
}

// NewOrigin returns the origin of streams' launch over its journal.
func NewOrigin(streams *Streams, log Log) *Origin {
	return &Origin{streams: streams, log: log, own: map[record.UUID]bool{}, slots: map[record.NormalRef]*originSlot{}, early: map[record.NormalRef]decoded{}, replies: map[record.RequestID]Reply{}, sealed: map[record.Hash]bool{}, below: map[record.Hash]uint64{}}
}

// Own records that this origin submitted operation: only its own
// operations get a COMMIT choice.
func (o *Origin) Own(operation record.UUID) { o.own[operation] = true }

// Seal ends this origin's part in one authority: it refuses every grant and
// every step of an open slot there, so its journal can be surveyed. The
// promise needs no record, because a restarted origin has a new launch and
// refuses the grants of the old one.
func (o *Origin) Seal(authority record.Hash) { o.sealed[authority] = true }

// Reply returns the last reply A sent this origin for a request, since the last Forget.
func (o *Origin) Reply(id record.RequestID) (Reply, bool) {
	r, ok := o.replies[id]
	return r, ok
}

// Outbox drains the messages O emitted.
func (o *Origin) Outbox() []Message {
	out := o.out
	o.out = nil
	return out
}

// Handle advances one of O's slots. Repeated messages resend what O synced.
func (o *Origin) Handle(msg Message) error {
	if msg.To != o.streams.self {
		return ErrRole
	}
	if o.broken != nil && msg.Kind != MsgReply {
		return o.broken
	}
	switch msg.Kind {
	case MsgGrant:
		return o.granted(msg)
	case MsgPrepared:
		return o.prepared(msg)
	case MsgSelection:
		return o.selected(msg)
	case MsgReply:
		if msg.Reply == nil {
			return ErrBinding
		}
		o.replies[msg.Reply.ID.Request] = *msg.Reply
		return nil
	}
	return fmt.Errorf("%w: origin got message kind %d", ErrRole, msg.Kind)
}

func (o *Origin) granted(msg Message) error {
	if len(msg.Frames) != 1 {
		return ErrBinding
	}
	g, err := decodeGrant(msg.Frames[0])
	if err != nil {
		return err
	}
	if g.header.OriginLaunch != o.streams.self {
		return ErrRole
	}
	if o.sealed[g.header.Slot.Authority] {
		return ErrSealed
	}
	s := o.slots[g.ref]
	if s == nil && o.forgotten(g.header.Slot) {
		return ErrUnknown
	}
	if s == nil {
		s = &originSlot{grant: g}
		o.slots[g.ref] = s
	}
	if s.value != 0 {
		return o.sendChoice(s)
	}
	if s.written != 0 {
		return o.syncChoice(s)
	}
	if !o.own[g.rec.Operation] || o.Decline > 0 {
		if o.Decline > 0 {
			o.Decline--
		}
		return o.choose(s, 2, nil)
	}
	if p, ok := o.early[g.ref]; ok {
		delete(o.early, g.ref)
		return o.choose(s, 1, &p.ref)
	}
	return nil
}

// prepared is M's PREPARED_ACCEPT: with the grant it lets O commit (P3).
func (o *Origin) prepared(msg Message) error {
	if len(msg.Frames) != 1 {
		return ErrBinding
	}
	d, a, err := decodeAs[record.MemoryAcceptance](msg.Frames[0], msg.From)
	if err != nil {
		return err
	}
	if a.Phase != 1 || a.Grant != msg.Grant || a.Target != msg.Grant {
		return fmt.Errorf("%w: prepared acceptance", ErrBinding)
	}
	s := o.slots[msg.Grant]
	if s == nil && o.forgotten(a.Slot) {
		return ErrUnknown
	}
	if s == nil {
		o.early[msg.Grant] = d
		return nil
	}
	if o.sealed[s.grant.header.Slot.Authority] {
		return ErrSealed
	}
	if s.value != 0 {
		return o.sendChoice(s)
	}
	if a.Recipient != s.grant.header.Recipient || msg.From != s.grant.header.Recipient {
		return fmt.Errorf("%w: prepared acceptance from another holder", ErrBinding)
	}
	return o.choose(s, 1, &d.ref)
}

// write appends one frame of O's stream to the journal.
func (o *Origin) write(s *originSlot, payload any) (decoded, error) {
	raw, ref, err := o.streams.encode(s.grant.header.Origin.Volume, s.grant.rec.Operation, payload)
	if err != nil {
		return decoded{}, err
	}
	if o.broken = o.log.Append(raw); o.broken != nil {
		return decoded{}, o.broken
	}
	return decoded{raw: raw, ref: ref}, nil
}

func (o *Origin) sync() error {
	if o.NoSync {
		return nil
	}
	return o.log.Sync()
}

// choose is P3: the fragment that encloses the exact grant bytes, then the
// irrevocable choice, synced before M hears of it. A choice that was written stays the
// choice, also if its sync failed, for the journal may hold it all the same.
func (o *Origin) choose(s *originSlot, value uint8, prepared *record.NormalRef) error {
	if s.written != 0 {
		return o.syncChoice(s)
	}
	var err error
	if s.fragment, err = o.write(s, record.OriginFragment{GrantBytes: s.grant.raw}); err != nil {
		return err
	}
	h := s.grant.header
	if s.choice, err = o.write(s, record.OriginChoice{Grant: s.grant.ref, Slot: h.Slot, Choice: value, Prepared: prepared, Fragment: []record.NormalRef{s.fragment.ref}}); err != nil {
		return err
	}
	s.written = value
	return o.syncChoice(s)
}

func (o *Origin) syncChoice(s *originSlot) error {
	if err := o.sync(); err != nil {
		return err
	}
	s.value = s.written
	return o.sendChoice(s)
}

func (o *Origin) sendChoice(s *originSlot) error {
	o.out = append(o.out, Message{Kind: MsgChoice, From: o.streams.self, To: s.grant.header.Recipient, Grant: s.grant.ref,
		Frames: [][]byte{s.fragment.raw, s.choice.raw}, Through: s.choice.ref.Sequence})
	return nil
}

// selected is P6: bind A's selection to the grant's fixed result and sync.
func (o *Origin) selected(msg Message) error {
	s := o.slots[msg.Grant]
	if s == nil || s.value == 0 {
		return ErrUnknown
	}
	if len(msg.Frames) != 1 {
		return ErrBinding
	}
	h := s.grant.header
	if o.sealed[h.Slot.Authority] {
		return ErrSealed
	}
	d, sel, err := decodeAs[record.SlotSelection](msg.Frames[0], h.Slot.Sequencer)
	if err != nil {
		return err
	}
	if sel.Grant != s.grant.ref || sel.Slot != h.Slot || sel.Choice != s.choice.ref || sel.Outcome != s.value {
		return fmt.Errorf("%w: selection", ErrBinding)
	}
	if s.result.raw == nil {
		value := h.Result
		if s.value == 2 {
			value = h.NoEffectResult
		}
		if s.result, err = o.write(s, record.NormalResult{Grant: s.grant.ref, Selected: record.SelectedRef{Slot: h.Slot, Certificate: d.ref}, Value: value}); err != nil {
			return err
		}
		s.selection = d.raw
	}
	if !s.fixed {
		if err := o.sync(); err != nil {
			return err
		}
		s.fixed = true
	}
	o.out = append(o.out, Message{Kind: MsgResult, From: o.streams.self, To: h.Recipient, Grant: s.grant.ref, Frames: [][]byte{s.result.raw, s.selection}, Through: s.result.ref.Sequence})
	return nil
}
