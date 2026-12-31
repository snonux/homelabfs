package origintxn

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// errNoSlot is a holder's build that needs no slot: the operation was
// denied when the reservation reached it.
var errNoSlot = errors.New("origintxn: no slot")

// maxReissue bounds how often one phase is issued again after NO_EFFECT.
const maxReissue = 8

// protected is one grant whose P1-P7 exchange is complete.
type protected struct {
	ref      record.NormalRef
	selected record.SelectedRef
	result   record.NormalRef
}

// slot is the one outstanding grant of the closure.
type slot struct {
	grant     grant
	selection decoded
	outcome   uint8
	done      func(p protected, committed bool) error
	refs      []record.NormalRef // its frames that A has
}

// stepState is what the reservation holder did when asked to advance.
type stepState uint8

const (
	stepIssued stepState = iota // a slot is outstanding
	stepWait                    // waiting for input from outside the chain
	stepDone                    // the reservation ends
)

// work is one holder of the closure reservation.
type work interface {
	step(s *Sequencer) (stepState, error)
}

// Sequencer is A: the closure's single order and its one reservation.
type Sequencer struct {
	cfg  Config
	hash record.Hash
	// authorityBytes is the encoded size of cfg.Authority (room.go).
	authorityBytes int
	serial         uint64 // of the last grant (Graph)
	prev           *record.SelectedRef
	frames         map[record.NormalRef][]byte
	issued         []record.NormalRef
	finished       map[record.NormalRef]bool
	accepted       map[record.NormalRef]record.NormalRef // grant to its RESULT_ACCEPT
	before         map[record.NormalRef]bool             // certificates of the slots before its own (Before)
	cur            *slot
	ended          []endedSlot // the slots that are over, in their order
	holder         work
	sessions       map[fsapi.SessionID]record.NormalRef
	affinity       map[record.UUID]record.NormalRef
	opening        map[fsapi.SessionID]bool // OPEN records under way
	copies         int                      // affinity records under way
	retired        map[fsapi.SessionID]*retirement
	txns           map[record.RequestID]*txn
	barriers       []*barrier
	generation     uint64
	out            []Message
	err            error
	// A successor's own: the chain it follows, the old frames its receipts
	// are read from, and the adopted transactions it has not finished.
	predecessors []record.Hash
	past         map[record.NormalRef][]byte
	resuming     []*txn
	// The runs that wait for a turn of the Order, the one that has it, and the one that
	// Together collects.
	runs   []*run
	active *run
	group  *run
}

// NewSequencer returns A for one installed closure authority.
func NewSequencer(cfg Config) (*Sequencer, error) {
	hash, err := record.NormalAuthorityHash(cfg.Authority)
	if err != nil {
		return nil, err
	}
	if cfg.Streams == nil || cfg.Streams.self != cfg.Authority.Sequencer || cfg.Journals == nil || cfg.Planner == nil || len(cfg.Domains) == 0 {
		return nil, fmt.Errorf("origintxn: sequencer needs A's streams, journals, a planner and a barrier domain")
	}
	if err := checkOrder(cfg); err != nil {
		return nil, err
	}
	// The barrier's domain set is canonical: sorted by domain.
	cfg.Domains = slices.Clone(cfg.Domains)
	slices.SortFunc(cfg.Domains, func(a, b Domain) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	authority, err := record.EncodeNormalAuthority(cfg.Authority)
	if err != nil {
		return nil, err
	}
	return &Sequencer{cfg: cfg, hash: hash, authorityBytes: len(authority), frames: map[record.NormalRef][]byte{}, finished: map[record.NormalRef]bool{}, before: map[record.NormalRef]bool{},
		sessions: map[fsapi.SessionID]record.NormalRef{}, affinity: map[record.UUID]record.NormalRef{}, opening: map[fsapi.SessionID]bool{}, retired: map[fsapi.SessionID]*retirement{}, txns: map[record.RequestID]*txn{}}, nil
}

// Err is the first internal failure. A fails closed on it: the reservation
// stays held and nothing more is issued.
func (s *Sequencer) Err() error { return s.err }

// Generation is the closure's visibility generation.
func (s *Sequencer) Generation() uint64 { return s.generation }

// Issued lists every grant that A issued and has, in serial order.
func (s *Sequencer) Issued() []record.NormalRef { return slices.Clone(s.issued) }

// Outbox drains the messages A emitted.
func (s *Sequencer) Outbox() []Message {
	out := s.out
	s.out = nil
	return out
}

// Graph returns A's RAM copy of every frame of the chain as a recovery graph. After Forget it is not whole.
func (s *Sequencer) Graph() (record.NormalRecovery, map[record.NormalRef][]byte, error) {
	recovery, err := recoveryOf(s.cfg.Authority, s.serial, s.prev, s.frames)
	return recovery, s.frames, err
}

// Verify checks A's whole graph with record.VerifyTxnGraph.
func (s *Sequencer) Verify() error {
	recovery, frames, err := s.Graph()
	if err != nil {
		return err
	}
	return record.VerifyTxnGraph(recovery, frames)
}

func (s *Sequencer) members() []record.UUID {
	out := make([]record.UUID, 0, len(s.cfg.Authority.Volumes))
	for _, v := range s.cfg.Authority.Volumes {
		out = append(out, v.Volume)
	}
	return out
}

// recipient names M for an origin: B for the owner origin, else A.
func (s *Sequencer) recipient(o record.Launch) record.Launch {
	if s.cfg.Bug == BugSelf {
		return o
	}
	if o.Node == s.cfg.Authority.Sequencer.Node {
		return s.cfg.Authority.OwnerPartner
	}
	return s.cfg.Authority.Sequencer
}

// pump advances the reservation holder until a slot is outstanding, the
// holder waits, or nothing is queued. While a holder exists, no grant of any
// other operation is issued. First goes what the Order took back: whoever calls the engine
// need not have called Advance before.
func (s *Sequencer) pump() {
	s.dropRefused()
	for s.err == nil && s.cur == nil {
		if s.holder == nil && !s.take() {
			return
		}
		state, err := s.holder.step(s)
		if s.waits(err) {
			return
		}
		if err != nil {
			s.fail(err)
			return
		}
		if state != stepDone {
			return
		}
		s.holder = nil
	}
}

// header is the slot header of the next grant.
func (s *Sequencer) header(o record.Launch, volume record.UUID) record.TxnSlot {
	place, previous := s.slot()
	return record.TxnSlot{Authority: s.cfg.Authority, Slot: place, Predecessor: previous,
		Baseline: s.cfg.Baseline, Origin: s.cfg.Journals(o.Node, volume), OriginLaunch: o, Recipient: s.recipient(o), NoEffectResult: record.GrantResult{Code: 1}}
}

// issue is P1: A builds the grant in the next serial and sends it to M and O.
func (s *Sequencer) issue(o record.Launch, volume, operation record.UUID, build func(record.TxnSlot) (any, error), done func(protected, bool) error) error {
	h := s.header(o, volume)
	place := h.Slot
	payload, err := build(h)
	if err != nil {
		return err
	}
	if payload == nil {
		return errNoSlot
	}
	raw, _, err := s.cfg.Streams.encodeWith(s.placeGrant(place), volume, operation, payload)
	if err != nil {
		return err
	}
	g, err := decodeGrant(raw)
	if err != nil {
		return err
	}
	s.serial = place.Serial
	s.issued = append(s.issued, g.ref)
	if p := h.Predecessor; p != nil {
		s.before[p.Certificate] = true
	}
	s.cur = &slot{grant: g, done: done}
	s.retain(g.ref, raw)
	self := s.cfg.Authority.Sequencer
	if g.header.Recipient == s.cfg.Authority.OwnerPartner {
		s.active.turn.ToPartner()
	}
	s.out = append(s.out, Message{Kind: MsgGrant, From: self, To: g.header.Recipient, Grant: g.ref, Frames: [][]byte{raw}, Memory: true},
		Message{Kind: MsgGrant, From: self, To: o, Grant: g.ref, Frames: [][]byte{raw}})
	return nil
}

// Handle takes M's acceptances for the outstanding slot. A repeat of a
// finished slot's message is ignored; a message for a grant A never issued
// is refused.
func (s *Sequencer) Handle(msg Message) error {
	if s.finished[msg.Grant] {
		return nil
	}
	if s.cur == nil || msg.Grant != s.cur.grant.ref {
		return ErrUnknown
	}
	if msg.From != s.cur.grant.header.Recipient {
		return ErrRole
	}
	var err error
	switch msg.Kind {
	case MsgChoiceAccept:
		err = s.selectSlot(msg)
	case MsgResultAccept:
		err = s.protect(msg)
	default:
		err = fmt.Errorf("%w: sequencer got message kind %d", ErrRole, msg.Kind)
	}
	if err == nil {
		s.pump()
	}
	return err
}

// selectSlot is P5: A selects the slot from O's durable choice and M's
// CHOICE_ACCEPT.
func (s *Sequencer) selectSlot(msg Message) error {
	c := s.cur
	if c.selection.raw == nil {
		if len(msg.Frames) != 4 {
			return ErrBinding
		}
		outcome, choice, accept, err := s.checkChoice(c, msg.Frames)
		if err != nil {
			return err
		}
		h := c.grant.header
		raw, ref, err := s.cfg.Streams.encodeWith(s.placeSelection(h.Slot), h.Origin.Volume, c.grant.rec.Operation, record.SlotSelection{Grant: c.grant.ref, Slot: h.Slot, Predecessor: h.Predecessor,
			Outcome: outcome, Choice: choice, Acceptance: accept, Volumes: []record.UUID{h.Origin.Volume}})
		if err != nil {
			if !s.waits(err) {
				s.fail(err)
			}
			return err
		}
		c.selection, c.outcome = decoded{raw: raw, ref: ref}, outcome
		s.retain(ref, raw)
	}
	s.out = append(s.out, Message{Kind: MsgSelection, From: s.cfg.Authority.Sequencer, To: c.grant.header.OriginLaunch, Grant: c.grant.ref, Frames: [][]byte{c.selection.raw}})
	return nil
}

// checkChoice verifies the four frames of CHOICE_ACCEPT against the grant
// and retains them: M's prepared acceptance, O's fragment and choice, and
// M's choice acceptance.
func (s *Sequencer) checkChoice(c *slot, frames [][]byte) (uint8, record.NormalRef, record.NormalRef, error) {
	h, none := c.grant.header, record.NormalRef{}
	prepared, p, err := decodeAs[record.MemoryAcceptance](frames[0], h.Recipient)
	if err != nil {
		return 0, none, none, err
	}
	fragment, f, err := decodeAs[record.OriginFragment](frames[1], h.OriginLaunch)
	if err != nil {
		return 0, none, none, err
	}
	choice, ch, err := decodeAs[record.OriginChoice](frames[2], h.OriginLaunch)
	if err != nil {
		return 0, none, none, err
	}
	accept, a, err := decodeAs[record.MemoryAcceptance](frames[3], h.Recipient)
	if err != nil {
		return 0, none, none, err
	}
	bound := p.Phase == 1 && p.Grant == c.grant.ref && bytes.Equal(f.GrantBytes, c.grant.raw) && ch.Grant == c.grant.ref && ch.Slot == h.Slot && slices.Contains(ch.Fragment, fragment.ref)
	bound = bound && (ch.Choice == 2 || ch.Prepared != nil && *ch.Prepared == prepared.ref) && a.Phase == 2 && a.Grant == c.grant.ref && a.Target == choice.ref && a.DurableThrough >= choice.ref.Sequence
	if !bound {
		return 0, none, none, fmt.Errorf("%w: choice acceptance", ErrBinding)
	}
	for _, d := range []decoded{prepared, fragment, choice, accept} {
		s.retain(d.ref, d.raw)
	}
	return ch.Choice, choice.ref, accept.ref, nil
}

// protect is the end of P7: A verifies RESULT_ACCEPT; the slot is resolved
// and its selection becomes the chain's predecessor.
func (s *Sequencer) protect(msg Message) error {
	c := s.cur
	if c.selection.raw == nil {
		return ErrUnknown
	}
	if len(msg.Frames) != 2 {
		return ErrBinding
	}
	h := c.grant.header
	result, r, err := decodeAs[record.NormalResult](msg.Frames[0], h.OriginLaunch)
	if err != nil {
		return err
	}
	accept, a, err := decodeAs[record.MemoryAcceptance](msg.Frames[1], h.Recipient)
	if err != nil {
		return err
	}
	selected := record.SelectedRef{Slot: h.Slot, Certificate: c.selection.ref}
	if r.Grant != c.grant.ref || r.Selected != selected || a.Phase != 3 || a.Grant != c.grant.ref || a.Target != result.ref || a.DurableThrough < result.ref.Sequence {
		return fmt.Errorf("%w: result acceptance", ErrBinding)
	}
	s.retain(result.ref, result.raw)
	s.retain(accept.ref, accept.raw)
	s.ended = append(s.ended, endedSlot{serial: h.Slot.Serial, grant: c.grant.ref, refs: c.refs})
	s.accept(c.grant.ref, accept.ref)
	s.prev, s.cur, s.finished[c.grant.ref] = &selected, nil, true
	s.resolved(h.OriginLaunch, selected, result.ref)
	if err := c.done(protected{ref: c.grant.ref, selected: selected, result: result.ref}, c.outcome == 1); err != nil {
		s.fail(err)
	}
	return nil
}

// single is one single-slot holder: a setup phase or an ordinary operation.
type single struct {
	ordinary Ordinary
	reissue  bool
	tries    int
	finished bool
	after    func(protected)
	undo     func() // when the Order gives it no turn
	content  int    // bytes of its grant beyond setupContent (room.go)
}

func (w *single) step(s *Sequencer) (stepState, error) {
	if w.finished {
		return stepDone, nil
	}
	if w.tries++; w.tries > maxReissue {
		return stepWait, fmt.Errorf("origintxn: setup phase declined %d times", maxReissue)
	}
	o := w.ordinary
	err := s.issue(o.Origin, o.Volume, o.Operation, o.Build, func(p protected, committed bool) error {
		if !committed && w.reissue {
			return nil
		}
		w.finished = true
		if committed && w.after != nil {
			w.after(p)
		}
		if o.Done != nil {
			o.Done(committed, p.selected)
		}
		return nil
	})
	if errors.Is(err, errNoSlot) && !w.reissue {
		if o.Done != nil {
			o.Done(false, record.SelectedRef{})
		}
		return stepDone, nil
	}
	if s.waits(err) {
		w.tries--
	}
	return stepIssued, err
}

// SubmitOrdinary queues one ordinary single-slot operation of a chain that is Alone. It
// never interleaves with a transaction's phases. A Machine has its own path for
// them, so with any other Order it is denied without a slot.
func (s *Sequencer) SubmitOrdinary(o Ordinary) {
	w := &single{ordinary: o}
	if _, alone := s.cfg.Order.(*Alone); !alone {
		w.refused(s)
		return
	}
	_ = s.submit(w) // an error denied it already
}

// OpenSession protects the OPEN TxnSession of an anchored session, requested
// through origin o. Claims under the session need it.
func (s *Sequencer) OpenSession(o record.Launch, operation record.UUID, session fsapi.SessionID, credentials record.Credentials) error {
	if !slices.Contains(s.members(), session.Anchor) {
		return fmt.Errorf("origintxn: session anchor outside the closure")
	}
	build := func(h record.TxnSlot) (any, error) {
		return record.TxnSession{Header: h, Principal: session.Principal, Anchor: session.Anchor, Nonce: session.Nonce, State: record.TxnSessionOpen, Credentials: credentials}, nil
	}
	s.opening[session] = true
	return s.submit(&single{ordinary: Ordinary{Origin: o, Volume: session.Anchor, Operation: operation, Build: build}, reissue: true,
		after: func(p protected) { s.sessions[session] = p.ref; delete(s.opening, session) }, undo: func() { delete(s.opening, session) }})
}

// PublishAffinity protects manifest version 1 of the closure's fixed
// affinity on every member, one operation per member. The chain needs an
// earlier selected slot for the member cuts, so a session comes first.
func (s *Sequencer) PublishAffinity(o record.Launch, operations []record.UUID) error {
	members := s.members()
	if len(operations) != len(members) {
		return fmt.Errorf("origintxn: affinity needs one operation per member")
	}
	if err := s.orderedAffinity(); err != nil {
		return err
	}
	return s.Together(func() error { return s.queueAffinity(o, members, operations) })
}

func (s *Sequencer) queueAffinity(o record.Launch, members, operations []record.UUID) error {
	var cuts []record.NormalCut
	for i, volume := range members {
		build := func(h record.TxnSlot) (any, error) {
			if cuts == nil {
				if h.Predecessor == nil {
					return nil, fmt.Errorf("origintxn: affinity needs a selected predecessor for its cuts")
				}
				for _, m := range members {
					cuts = append(cuts, record.NormalCut{Volume: m, Selected: *h.Predecessor})
				}
			}
			return record.TxnAffinity{Header: h, Closure: s.cfg.Authority.Closure, ManifestVersion: 1, Members: members, Cuts: cuts, Predecessors: s.predecessors}, nil
		}
		s.copies++
		if err := s.submit(&single{ordinary: Ordinary{Origin: o, Volume: volume, Operation: operations[i], Build: build}, reissue: true,
			after: func(p protected) { s.affinity[volume] = p.ref; s.copies-- }, undo: func() { s.copies-- }}); err != nil {
			return err
		}
	}
	return nil
}

// barrier is an ordinary closure barrier holding the reservation.
type barrier struct {
	b        Barrier
	captured bool
	complete bool
}

func (w *barrier) step(s *Sequencer) (stepState, error) {
	if !w.captured {
		w.captured = true
		if w.b.Captured != nil {
			_, cut := s.slot()
			w.b.Captured(cut, s.generation)
		}
	}
	if !w.complete {
		return stepWait, nil
	}
	return stepDone, nil
}

// SubmitBarrier queues an ordinary closure barrier for the reservation. One that
// the Order refuses is never captured.
func (s *Sequencer) SubmitBarrier(b Barrier) {
	w := &barrier{b: b}
	s.barriers = append(s.barriers, w)
	if s.submit(w) != nil {
		s.barriers = slices.DeleteFunc(s.barriers, func(x *barrier) bool { return x == w })
	}
}

// Barriers lists the operations of the barriers not yet completed.
func (s *Sequencer) Barriers() []record.UUID {
	var out []record.UUID
	for _, w := range s.barriers {
		if !w.complete {
			out = append(out, w.b.Operation)
		}
	}
	return out
}

// CompleteBarrier ends a barrier; if it holds the reservation, that ends.
func (s *Sequencer) CompleteBarrier(operation record.UUID) {
	for _, w := range s.barriers {
		if w.b.Operation == operation {
			w.complete = true
		}
	}
	s.pump()
}
