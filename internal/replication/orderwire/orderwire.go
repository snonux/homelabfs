// Package orderwire is what A and B tell each other about their one order, and how the
// phase grants and their answers travel between nodes: item 2 of
// docs/spec/Transactions/06-one-order-joining.md (r15 slice 4d-2). It decides what is
// sent, and in which order; a Sender sends it. No daemon makes an End.
package orderwire

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

var (
	// ErrRole is a message that this node's role does not take.
	ErrRole = errors.New("orderwire: not for this node's role")
	// ErrNotOpened is a grant to B whose certificates nobody noted (Opened).
	ErrNotOpened = errors.New("orderwire: a grant to B without its certificates")
	// ErrNoCertificate: A would send B the result of a write of its own, and does not hold
	// its certificate of that slot, which goes before it.
	ErrNoCertificate = errors.New("orderwire: a result of A's own without its certificate")
)

// Sender sends to one peer on one session. The peer gets what one Sender sent in this
// order, or, from some point on, none of it.
type Sender interface {
	Control(ctx context.Context, payload any) error
	Data(ctx context.Context, frame []byte) error
}

// Machine is what A's end needs of the sequencer.Machine.
type Machine interface {
	PartnerSays(origintxn.OrderKnown) error
	Unseen() [][]byte
	RunHolds(slot record.OrderedSlot) bool
	Due() bool
	NextPart() ([][]byte, error)
}

// Config is one node's part under one authority.
type Config struct {
	Self      record.Launch
	Authority record.NormalAuthority
	Machine   Machine            // on A
	Partner   *origintxn.Partner // on B
	// Locked runs step under the one lock of this node's order: A's stream lock, or the
	// one of B's roles. A and B need it. No method is called with it held, except those
	// that say so.
	Locked func(ctx context.Context, step func() error) error
	// Right is B's right to be the memory, which a takeover stops: B takes it before each step, and
	// calls leave when what it answers is sent. An error stops the Partner for good. Nil: nobody
	// is asked. It may not wait.
	Right func() (leave func(), err error)
	// Deliver takes a message for a phase role of this node other than B's memory.
	Deliver func(context.Context, origintxn.Message) error
	// Said is called on A after each word of B, so also after each READY with B: a run may
	// begin now, A must send again the fragment that B did not answer, and what is Stuck
	// gets its answer. The messages of a phase slot go again by themselves (Ready). err is a
	// failure to read certificates back, which may pass. Nil: nobody asks.
	Said func(ctx context.Context, err error)
	// Frame gives A a frame that it retains. A needs it for a write of its own: its
	// certificate of the slot goes to B directly before the origin's result. Nil: nothing
	// goes before a result, and B's memory role refuses one whose certificate it lacks.
	Frame func(record.NormalRef) ([]byte, bool)
}

// End is one node's end.
type End struct {
	c     Config
	hash  record.Hash
	book  book
	order sync.Mutex // on B: held from taking what goes out until it is sent
	sent  []sent     // on A, under its lock: all that went to other nodes for the newest phase grant

	mu    sync.Mutex
	grant record.NormalRef // on A: the last grant whose M is B
	row   [][]byte         // what B lacked then
	asked *record.SelectedRef
	fresh bool // B gave no word on this session yet
}

// sent is a message of A, as it went or was to go.
type sent struct {
	kind   origintxn.Kind
	grant  record.NormalRef
	slot   record.OrderedSlot // of a grant
	to     record.Launch
	frames [][]byte
}

// New returns this node's end.
func New(c Config) (*End, error) {
	hash, err := record.NormalAuthorityHash(c.Authority)
	if err != nil {
		return nil, err
	}
	a, b := c.Self == c.Authority.Sequencer, c.Self == c.Authority.OwnerPartner
	if a != (c.Machine != nil) || b != (c.Partner != nil) || (a || b) != (c.Locked != nil) || c.Deliver == nil || c.Right != nil && !b {
		return nil, fmt.Errorf("%w: A needs its Machine, B its Partner, both a lock", ErrRole)
	}
	if b && (c.Partner.Known().Authority != hash || c.Partner.Known().Launch != c.Self) {
		return nil, fmt.Errorf("%w: a partner of another authority or launch", ErrRole)
	}
	return &End{c: c, hash: hash}, nil
}

// IsSequencer reports whether l is A.
func (e *End) IsSequencer(l record.Launch) bool { return l == e.c.Authority.Sequencer }

// Ready begins a session with peer: B gives its word, and A forgets what it asked before.
// A sends the peer all its messages of the open phase slot again, in their order. The
// newest one alone would not do: a peer that never got the grant cannot take what follows
// it. Each role answers a repeat with its first answer, so that brings back what the other
// side sent and lost as well. To B they go behind its first word, which says what B has.
func (e *End) Ready(ctx context.Context, peer record.Launch, s Sender) error {
	e.mu.Lock()
	if peer == e.c.Authority.OwnerPartner {
		e.asked, e.fresh = nil, true
	}
	e.mu.Unlock()
	if e.c.Machine != nil && peer != e.c.Authority.OwnerPartner {
		return e.c.Locked(ctx, func() error { return e.repeat(ctx, peer, s) })
	}
	if e.c.Partner == nil || peer != e.c.Authority.Sequencer {
		return nil
	}
	return e.Say(ctx, s)
}

// repeat runs under A's lock, as Send does. A slot whose run ended needs nothing any more,
// and beside a later ordinary slot nothing of it may go.
func (e *End) repeat(ctx context.Context, peer record.Launch, s Sender) error {
	if len(e.sent) == 0 || !e.c.Machine.RunHolds(e.sent[0].slot) {
		return nil
	}
	if first := e.sent[0]; peer == e.c.Authority.OwnerPartner && first.to == peer {
		e.Opened(first.grant) // the word may have made the row shorter
	}
	for _, m := range e.sent {
		if m.to != peer {
			continue
		}
		if err := e.all(ctx, m, s); err != nil {
			return err
		}
	}
	return nil
}

// keep notes m for repeat. A new grant ends the slot before it; a late answer about an
// older slot, or one that is there already, changes nothing.
func (e *End) keep(m sent) {
	same := func(x sent) bool { return x.kind == m.kind && x.grant == m.grant && x.to == m.to }
	switch {
	case slices.ContainsFunc(e.sent, same):
	case len(e.sent) > 0 && e.sent[0].grant == m.grant:
		e.sent = append(e.sent, m)
	case m.kind == origintxn.MsgGrant:
		e.sent = []sent{m}
	}
}

func (e *End) all(ctx context.Context, m sent, s Sender) error {
	for _, f := range m.frames {
		if err := e.Data(ctx, m.to, f, s); err != nil {
			return err
		}
	}
	return nil
}

// Control takes an OrderKnown or OrderCertificates of from. An error is one of the
// protocol, and ends the session.
func (e *End) Control(ctx context.Context, from record.Launch, payload any, s Sender) error {
	switch p := payload.(type) {
	case record.OrderKnown:
		if e.c.Machine != nil && from == e.c.Authority.OwnerPartner {
			return e.heard(ctx, from, p, s)
		}
	case record.OrderCertificates:
		if e.c.Partner != nil && from == e.c.Authority.Sequencer {
			return e.learn(ctx, p, s)
		}
	}
	return fmt.Errorf("%w: %T", ErrRole, payload)
}

// enter takes B's right until leave is called. false: a takeover stopped it, and B is lost now.
func (e *End) enter(ctx context.Context) (leave func(), ok bool) {
	if e.c.Right == nil {
		return func() {}, true
	}
	leave, err := e.c.Right()
	if err != nil {
		_ = e.c.Locked(ctx, func() error { e.c.Partner.Stop(); return nil })
		return func() {}, false
	}
	return leave, true
}

// learn takes A's certificates and answers. What B knows already may come again, also
// beside an open slot; a B that is lost says so.
func (e *End) learn(ctx context.Context, p record.OrderCertificates, s Sender) error {
	leave, ok := e.enter(ctx)
	defer leave()
	if !ok {
		return e.Say(ctx, s)
	}
	err := e.c.Locked(ctx, func() error { return e.c.Partner.Learn(p.Certificates) })
	if err != nil && !e.lost(ctx) {
		return err
	}
	return e.Say(ctx, s)
}

func (e *End) lost(ctx context.Context) (lost bool) {
	_ = e.c.Locked(ctx, func() error { lost = e.c.Partner.Known().Lost; return nil })
	return lost
}

// Say sends A what B's phase role has to say, and then B's word as it is now: also that it
// is taken back. So a word never overtakes an acceptance. Whoever is told by
// origintxn.Partners.New that B is lost has to call it, but not from there.
func (e *End) Say(ctx context.Context, s Sender) error { return e.flush(ctx, s, true) }

func (e *End) flush(ctx context.Context, s Sender, word bool) error {
	if e.c.Partner == nil {
		return ErrRole
	}
	e.order.Lock()
	defer e.order.Unlock()
	leave, _ := e.enter(ctx) // stopped: nothing is left to send but that B is lost
	defer leave()
	var out []origintxn.Message
	var k origintxn.OrderKnown
	if err := e.c.Locked(ctx, func() error {
		out, k = e.c.Partner.Phases().Outbox(), e.c.Partner.Known()
		return nil
	}); err != nil {
		return err
	}
	for _, m := range out {
		frames, err := e.book.out(m)
		if err != nil {
			return err
		}
		for _, f := range frames {
			if err := s.Data(ctx, f); err != nil {
				return err
			}
		}
	}
	if !word && !k.Lost {
		return nil
	}
	return s.Control(ctx, record.OrderKnown{Order: k.Order, Last: k.Last, Lost: k.Lost})
}

// heard hands B's word to the Machine. If it answers the last part, the next one follows.
func (e *End) heard(ctx context.Context, from record.Launch, p record.OrderKnown, s Sender) error {
	e.mu.Lock()
	fresh := e.fresh && !p.Lost
	e.fresh = false
	e.mu.Unlock()
	if err := e.c.Locked(ctx, func() error {
		if err := e.c.Machine.PartnerSays(origintxn.OrderKnown{Authority: e.hash, Launch: from, Order: p.Order, Last: p.Last, Lost: p.Lost}); err != nil || !fresh {
			return err
		}
		return e.repeat(ctx, from, s)
	}); err != nil {
		return err
	}
	e.mu.Lock()
	next := e.asked == nil || p.Last != nil && *p.Last == *e.asked // else B did not take it: no answer to an answer
	e.asked = nil
	e.mu.Unlock()
	var unread error
	if next {
		part, err := e.part(ctx)
		unread = err
		if err := e.certificates(ctx, part, s); err != nil {
			return err
		}
	}
	if e.c.Said != nil {
		e.c.Said(ctx, unread)
	}
	return nil
}

// Ahead sends B the next part of what it lacks if that is due and no answer is owed. The
// caller asks after its Steps. An error of the reader may pass; one of s ends the session.
func (e *End) Ahead(ctx context.Context, s Sender) error {
	if e.c.Machine == nil {
		return ErrRole
	}
	part, err := e.part(ctx)
	if err != nil {
		return err
	}
	return e.certificates(ctx, part, s)
}

// part is the next one that is due, and notes that it was asked.
func (e *End) part(ctx context.Context) (part [][]byte, err error) {
	err = e.c.Locked(ctx, func() error {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.asked != nil || !e.c.Machine.Due() {
			return nil
		}
		var err error
		if part, err = e.c.Machine.NextPart(); err != nil || len(part) == 0 {
			return err
		}
		last, _, err := record.CertificateCut(part[len(part)-1])
		e.asked = &last
		return err
	})
	return part, err
}

func (e *End) certificates(ctx context.Context, raws [][]byte, s Sender) error {
	parts, err := record.SplitCertificates(raws)
	if err != nil {
		return err
	}
	for _, p := range parts {
		if err := s.Control(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// Opened notes what B lacks for a grant whose M is B. A calls it with the lock held, where
// the grant is given out, before the grant or its fragment can leave. The row stays the
// same until that slot ends, for no other slot is given out beside it.
func (e *End) Opened(grant record.NormalRef) {
	row := e.c.Machine.Unseen()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.grant, e.row = grant, row
}

// Data sends to a frame of an ordinary or phase slot. Directly before the fragment of an
// ordinary grant whose M is B, or the phase grant itself, go the certificates that B
// lacked, each time that it is sent, for nobody knows what came through before.
func (e *End) Data(ctx context.Context, to record.Launch, frame []byte, s Sender) error {
	if e.c.Machine != nil && to == e.c.Authority.OwnerPartner {
		grant, opens, err := opening(to, frame)
		if err != nil {
			return err
		}
		if opens {
			e.mu.Lock()
			known, row := e.grant == grant, e.row
			e.mu.Unlock()
			if !known {
				return ErrNotOpened
			}
			if err := e.certificates(ctx, row, s); err != nil {
				return err
			}
		}
		if err := e.certificateOf(ctx, frame, s); err != nil {
			return err
		}
	}
	return s.Data(ctx, frame)
}

// certificateOf sends B, directly before the result of a write of A's own, A's certificate
// of that slot, each time that the result is sent: B needs it for RESULT_ACCEPT, and forgets
// what waited with a session. Any other frame gets nothing before it.
func (e *End) certificateOf(ctx context.Context, frame []byte, s Sender) error {
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return err
	}
	result, ok := r.Payload.(record.NormalResult)
	if !ok {
		return nil
	}
	if e.c.Frame == nil {
		return nil // as before part 2 of the own writes: B refuses a result whose certificate it lacks
	}
	certificate, held := e.c.Frame(result.Selected.Certificate)
	if !held {
		return fmt.Errorf("%w: A does not hold it", ErrNoCertificate)
	}
	return s.Data(ctx, certificate)
}

// opening returns the grant that frame opens at its memory m.
func opening(m record.Launch, frame []byte) (record.NormalRef, bool, error) {
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return record.NormalRef{}, false, err
	}
	if f, ok := r.Payload.(record.OriginFragment); ok {
		ref, err := record.NormalReference(f.GrantBytes)
		return ref, ref.Kind == record.NormalGrantKind, err
	}
	if h, ok := record.PhaseGrant(r.Payload); ok && h.Recipient == m {
		ref, err := record.NormalReference(frame)
		return ref, true, err
	}
	return record.NormalRef{}, false, nil
}

// Send sends a message of this node's phase engine or origin to m.To. The caller holds the
// lock, under which the message was made. What A sends goes again over the next session
// (Ready), also after an error. s is nil if there is no session now.
func (e *End) Send(ctx context.Context, m origintxn.Message, s Sender) error {
	frames, err := e.book.out(m)
	if err != nil {
		return err
	}
	if m.Kind == origintxn.MsgGrant && m.Memory && e.c.Machine != nil && m.To == e.c.Authority.OwnerPartner {
		e.Opened(m.Grant)
	}
	out := sent{kind: m.Kind, grant: m.Grant, to: m.To, frames: frames}
	if e.c.Machine != nil {
		if m.Kind == origintxn.MsgGrant {
			r, err := record.DecodeNormal(frames[0])
			if err != nil {
				return err
			}
			h, _ := record.PhaseGrant(r.Payload)
			out.slot = h.Slot
		}
		e.keep(out)
	}
	if s == nil {
		return nil
	}
	return e.all(ctx, out, s)
}

// Frame takes a frame about a phase grant (Phase) that from created, and hands on the
// message that it completes.
func (e *End) Frame(ctx context.Context, from record.Launch, frame []byte, s Sender) error {
	if e.c.Partner != nil {
		leave, ok := e.enter(ctx)
		defer leave()
		if !ok {
			return e.Say(ctx, s)
		}
	}
	m, err := e.book.in(e.c.Self, from, frame)
	if errors.Is(err, origintxn.ErrUnknown) && e.c.Partner != nil && e.lost(ctx) {
		return e.Say(ctx, s) // this B was made again and never saw the grant
	}
	if err != nil || m == nil {
		return err
	}
	if e.c.Partner == nil || !m.Memory && m.Kind != origintxn.MsgChoice && m.Kind != origintxn.MsgResult {
		return e.c.Deliver(ctx, *m)
	}
	err = e.c.Locked(ctx, func() error { return e.c.Partner.Phases().Handle(*m) })
	if err != nil && e.lost(ctx) {
		return e.Say(ctx, s) // A may not know it yet
	}
	return errors.Join(err, e.flush(ctx, s, false))
}
