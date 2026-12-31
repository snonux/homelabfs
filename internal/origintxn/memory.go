package origintxn

import (
	"bytes"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// Memory is the distinct memory holder M of the phase rule: A for a remote
// origin, B for the owner origin. Everything it retains is RAM.
type Memory struct {
	streams   *Streams
	authority record.NormalAuthority
	held      map[record.NormalRef]*holding
	out       []Message
	lost      bool
	sealed    bool
	below     uint64           // the slots before it may be forgotten (Forget)
	stopped   bool             // a takeover stopped the right of this holder (Partner.Stop)
	order     *memory.OneOrder // nil until Share
	ended     func()           // Lose or Seal; nil: nobody asks (Partner)
}

// holding is what M retains for one grant, and the acceptances it emitted.
type holding struct {
	grant                grant
	prepared             decoded
	fragment, choice     decoded
	choiceAccept         decoded
	result, resultAccept decoded
	selection            []byte
}

// NewMemory returns the memory holder of streams' launch under authority. It takes no
// grant before Share.
func NewMemory(streams *Streams, authority record.NormalAuthority) *Memory {
	return &Memory{streams: streams, authority: authority, held: map[record.NormalRef]*holding{}}
}

// Share gives this holder the order that it checks, which is the one of the node's ordinary
// memory role too. B learns A's certificates before each grant (OneOrder.Learn).
func (m *Memory) Share(o *memory.OneOrder, baseline record.Hash) error {
	hash, err := record.NormalAuthorityHash(m.authority)
	if err != nil {
		return err
	}
	if m.lost || m.sealed || m.order != nil || !o.Binds(m.streams.self, hash, baseline) {
		return ErrRole
	}
	m.order = o
	return nil
}

// Lose drops every retained frame. The loss is known: M refuses every later
// phase, so no new completion rests on the lost copies.
func (m *Memory) Lose() {
	m.held, m.lost = map[record.NormalRef]*holding{}, true
	m.end()
}

func (m *Memory) end() {
	if m.ended != nil {
		m.ended()
	}
}

// Seal ends this holder: it accepts nothing more, so A can select nothing
// more, and it returns every choice it accepted, each with its fragment and
// its result. That is an Equivalent for an origin of this authority, whose
// Holder is this launch. A holder that lost anything proves nothing, and neither
// does a launch that is no holder of the authority: a node that restarted builds
// one with empty RAM.
func (m *Memory) Seal() ([][]byte, error) {
	m.sealed = true
	m.end()
	if self := m.streams.self; m.lost || self != m.authority.Sequencer && self != m.authority.OwnerPartner {
		return nil, ErrLost
	}
	var out [][]byte
	for _, h := range m.held {
		if h.choiceAccept.raw == nil {
			continue
		}
		out = append(out, bytes.Clone(h.fragment.raw), bytes.Clone(h.choice.raw))
		if h.result.raw != nil {
			out = append(out, bytes.Clone(h.result.raw))
		}
	}
	return out, nil
}

// kept gives the length of each frame that Seal would give. ok is false where Seal gives ErrLost. It changes nothing.
func (m *Memory) kept(frame func(int)) (ok bool) {
	if self := m.streams.self; m.lost || self != m.authority.Sequencer && self != m.authority.OwnerPartner {
		return false
	}
	for _, h := range m.held {
		if h.choiceAccept.raw == nil {
			continue
		}
		frame(len(h.fragment.raw))
		frame(len(h.choice.raw))
		if h.result.raw != nil {
			frame(len(h.result.raw))
		}
	}
	return true
}

// Outbox drains the messages M emitted.
func (m *Memory) Outbox() []Message {
	out := m.out
	m.out = nil
	return out
}

// Handle retains one phase of a grant and emits its acceptance. A repeated
// identical message returns the original acceptance.
func (m *Memory) Handle(msg Message) error {
	if m.lost {
		return ErrLost
	}
	if m.sealed || m.stopped {
		return ErrSealed
	}
	if msg.To != m.streams.self || m.order == nil {
		return ErrRole
	}
	switch msg.Kind {
	case MsgGrant:
		return m.prepare(msg)
	case MsgChoice:
		return m.choose(msg)
	case MsgResult:
		return m.finish(msg)
	}
	return fmt.Errorf("%w: memory got message kind %d", ErrRole, msg.Kind)
}

// accept encodes one MemoryAcceptance for the held grant in M's own stream.
func (m *Memory) accept(h *holding, phase uint8, target record.NormalRef, through uint64) (decoded, error) {
	g := h.grant.header
	raw, ref, err := m.streams.encode(g.Origin.Volume, h.grant.rec.Operation, record.MemoryAcceptance{Grant: h.grant.ref, Slot: g.Slot, Origin: g.Origin,
		Recipient: g.Recipient, Phase: phase, Target: target, DurableThrough: through, Dependencies: []record.NormalRef{target}})
	return decoded{raw: raw, ref: ref}, err
}

// prepare is P2: retain the candidate and emit PREPARED_ACCEPT to O.
func (m *Memory) prepare(msg Message) error {
	if len(msg.Frames) != 1 {
		return ErrBinding
	}
	g, err := decodeGrant(msg.Frames[0])
	if err != nil {
		return err
	}
	hash, err := record.NormalAuthorityHash(m.authority)
	if err != nil {
		return err
	}
	if g.header.Recipient != m.streams.self || g.header.Slot.Authority != hash || g.header.Slot.Sequencer != m.authority.Sequencer || g.header.OriginLaunch.Node == m.streams.self.Node {
		return ErrRole
	}
	h := m.held[g.ref]
	if h == nil && g.header.Slot.Serial < m.below {
		return nil // late
	}
	if h == nil {
		undo, err := m.order.Admit(memory.Reservation{Grant: g.ref, Slot: g.header.Slot, Predecessor: g.header.Predecessor, Baseline: g.header.Baseline})
		if err != nil {
			return err
		}
		h = &holding{grant: g}
		if h.prepared, err = m.accept(h, 1, g.ref, 0); err != nil {
			undo()
			return err
		}
		m.held[g.ref] = h
	}
	m.out = append(m.out, Message{Kind: MsgPrepared, From: m.streams.self, To: g.header.OriginLaunch, Grant: g.ref, Frames: [][]byte{h.prepared.raw}})
	return nil
}

// choose is P4: retain O's fragment and durable choice, emit CHOICE_ACCEPT.
func (m *Memory) choose(msg Message) error {
	h := m.held[msg.Grant]
	if h == nil && m.late(msg) {
		return nil
	}
	if h == nil {
		return ErrUnknown
	}
	if len(msg.Frames) != 2 {
		return ErrBinding
	}
	if h.choiceAccept.raw == nil {
		if err := m.retainChoice(h, msg); err != nil {
			return err
		}
	} else if !bytes.Equal(h.choice.raw, msg.Frames[1]) {
		return fmt.Errorf("%w: a second choice for one grant", ErrBinding)
	}
	frames := [][]byte{h.prepared.raw, h.fragment.raw, h.choice.raw, h.choiceAccept.raw}
	m.out = append(m.out, Message{Kind: MsgChoiceAccept, From: m.streams.self, To: h.grant.header.Slot.Sequencer, Grant: msg.Grant, Frames: frames})
	return nil
}

func (m *Memory) retainChoice(h *holding, msg Message) error {
	g := h.grant
	fragment, f, err := decodeAs[record.OriginFragment](msg.Frames[0], g.header.OriginLaunch)
	if err != nil {
		return err
	}
	choice, c, err := decodeAs[record.OriginChoice](msg.Frames[1], g.header.OriginLaunch)
	if err != nil {
		return err
	}
	bound := bytes.Equal(f.GrantBytes, g.raw) && fragment.rec.Stream == g.header.Origin && choice.rec.Stream == g.header.Origin && c.Grant == g.ref && c.Slot == g.header.Slot
	bound = bound && slices.Contains(c.Fragment, fragment.ref) && choice.ref.Sequence > fragment.ref.Sequence && choice.rec.Operation == g.rec.Operation
	prepared := c.Choice == 1 && c.Prepared != nil && *c.Prepared == h.prepared.ref || c.Choice == 2 && c.Prepared == nil
	if !bound || !prepared || msg.Through < choice.ref.Sequence {
		return fmt.Errorf("%w: choice", ErrBinding)
	}
	accept, err := m.accept(h, 2, choice.ref, choice.ref.Sequence)
	if err != nil {
		return err
	}
	h.fragment, h.choice, h.choiceAccept = fragment, choice, accept
	return nil
}

// finish is P7: retain O's result and A's selection, emit RESULT_ACCEPT.
func (m *Memory) finish(msg Message) error {
	h := m.held[msg.Grant]
	if h == nil && m.late(msg) {
		return nil
	}
	if h == nil || h.choiceAccept.raw == nil {
		return ErrUnknown
	}
	if len(msg.Frames) != 2 {
		return ErrBinding
	}
	if h.resultAccept.raw == nil {
		if err := m.retainResult(h, msg); err != nil {
			return err
		}
	} else if !bytes.Equal(h.result.raw, msg.Frames[0]) {
		return fmt.Errorf("%w: a second result for one grant", ErrBinding)
	}
	m.out = append(m.out, Message{Kind: MsgResultAccept, From: m.streams.self, To: h.grant.header.Slot.Sequencer, Grant: msg.Grant, Frames: [][]byte{h.result.raw, h.resultAccept.raw}})
	return nil
}

func (m *Memory) retainResult(h *holding, msg Message) error {
	g := h.grant
	result, r, err := decodeAs[record.NormalResult](msg.Frames[0], g.header.OriginLaunch)
	if err != nil {
		return err
	}
	selection, s, err := decodeAs[record.SlotSelection](msg.Frames[1], g.header.Slot.Sequencer)
	if err != nil {
		return err
	}
	p, q := s.Predecessor, g.header.Predecessor
	bound := s.Grant == g.ref && s.Slot == g.header.Slot && (p == nil && q == nil || p != nil && q != nil && *p == *q) && s.Choice == h.choice.ref && s.Acceptance == h.choiceAccept.ref
	bound = bound && r.Grant == g.ref && r.Selected == (record.SelectedRef{Slot: g.header.Slot, Certificate: selection.ref}) && result.rec.Stream == g.header.Origin
	if !bound || msg.Through < result.ref.Sequence {
		return fmt.Errorf("%w: result", ErrBinding)
	}
	accept, err := m.accept(h, 3, result.ref, result.ref.Sequence)
	if err != nil {
		return err
	}
	h.result, h.selection, h.resultAccept = result, selection.raw, accept
	m.order.Protected(g.ref, selection.ref)
	return nil
}
