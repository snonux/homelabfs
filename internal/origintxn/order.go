package origintxn

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// This file is the engine as one holder of an order that it does not own
// (docs/spec/Transactions/05-one-order.md). The serials, the predecessors, the turns
// and A's stream positions come from the Order. All calls go from the engine to the
// Order; the Order never calls back, so the caller calls Advance after each of
// its steps.

// Order gives out the closure's one order. sequencer.Machine implements it.
type Order interface {
	// SubmitRun asks for one turn. An error leaves nothing behind.
	SubmitRun(RunRequest) (Turn, error)
	// Head is the last protected slot, or nil.
	Head() *record.SelectedRef
	// Base is what a slot's serial is added to for its generation.
	Base() uint64
}

// RunRequest describes a run: works that hold the closure as one, in their
// order. Slots bounds its grants, reissues included, and Bytes what all their frames
// take in one stream of any role (room.go), none of them more than Largest. Session is the connection that all of it
// came on, or zero: such a run belongs to the closure. First is a successor's
// run: the first turn of a fresh Order, which waits for room and is refused only for
// want of B's word. Decided is one with a COMMIT decision that has no protected result:
// it is never refused. Transaction is false for setup records only, which change no image.
// Partner is a run with work of A's own at any place, whose M is B. Remote is one with work
// of another node, whose stream and whose room A does not see.
type RunRequest struct {
	Origin      record.Launch
	Volume      record.UUID
	Operations  []record.UUID
	Slots       int
	Bytes       int
	Largest     int
	Session     record.UUID
	First       bool
	Decided     bool
	Committed   []record.TxnID // the decided ones
	Transaction bool
	Partner     bool
	Remote      bool
}

// TurnState is what became of a submitted run.
type TurnState uint8

const (
	TurnQueued  TurnState = iota // another holder has the closure
	TurnHeld                     // the run has the closure, and room in A's streams
	TurnRefused                  // taken back before any grant
	TurnFailed                   // the Order is poisoned
)

// Encode builds the frame for one position of a stream.
type Encode func(sequence uint64) ([]byte, record.NormalRef, error)

// Placer writes the frame that encode builds for the next position of A's stream
// for volume. segment.ErrNoRoom says that nothing was written.
type Placer func(volume record.UUID, encode Encode) error

// Turn is one run's hold of the closure.
type Turn interface {
	State() TurnState
	// Err says why the State is TurnFailed.
	Err() error
	// Waits says why the Gate does not let a First run begin, which has the turn and keeps
	// asking, and nil once it is in.
	Waits(error)
	// Next is the slot of the next grant, and its predecessor.
	Next() (record.OrderedSlot, *record.SelectedRef)
	Grant(slot record.OrderedSlot, volume record.UUID, encode Encode) error
	Select(slot record.OrderedSlot, volume record.UUID, encode Encode) error
	// ToPartner says that B is the M of the open grant, which then goes to B behind the
	// certificates that B lacks (orderwire).
	ToPartner()
	// End gives the closure back: last is the run's last protected slot, nil if
	// it had none, and sources what its origins hold durably.
	End(last *record.SelectedRef, sources []record.SourceCoverage) error
	// Fail poisons the Order: the reservation stays held.
	Fail(error)
}

// Gate is what a run needs beside its turn, before its first grant. Enter is
// asked on the turn, again after each Advance, until it says true. It keeps room for
// Slots slots in every stream of O and M that the run writes, in M's credits and in
// the view, and for a transaction each cache domain has confirmed that it holds no
// dirty data (it stopped and drained before the run was submitted). An error refuses
// the run, and nothing was claimed. Leave ends both, also for a run that is taken back
// while Enter still says false.
type Gate interface {
	Enter(RunRequest) (bool, error)
	Leave(RunRequest)
}

// run is one submitted RunRequest with its works.
type run struct {
	request RunRequest
	works   []work
	turn    Turn
	asked   bool // the gate, which did not refuse
	entered bool
	last    *record.SelectedRef
	sources map[record.OriginStream]record.SourceCoverage
}

// refusable is a work that has to undo something when it gets no turn.
type refusable interface{ refused(s *Sequencer) }

func checkOrder(cfg Config) error {
	if cfg.Order == nil || cfg.Gate == nil || cfg.Streams.place == nil {
		return fmt.Errorf("origintxn: the engine needs the closure's order, a gate, and streams that write through that order")
	}
	return nil
}

// Advance goes on after the Order moved: a turn came, was refused, or the Order
// is poisoned.
func (s *Sequencer) Advance() {
	if s.err == nil && s.active != nil && s.active.turn.State() == TurnFailed {
		s.fail(fmt.Errorf("%w: %w", errFailed, s.active.turn.Err()))
	}
	s.pump()
}

var errFailed = errors.New("origintxn: the closure's order goes no further")

// fail latches the first internal failure, for the Order too.
func (s *Sequencer) fail(err error) {
	if s.err == nil {
		s.err = err
	}
	if s.active != nil {
		s.active.turn.Fail(err)
	}
}

// Together makes one run of everything that queue submits: works that need
// their order, as a session and the affinity copies that it brings. An error
// means that none of it was submitted.
func (s *Sequencer) Together(queue func() error) error { return s.together(false, queue) }

func (s *Sequencer) together(first bool, queue func() error) error {
	if s.group != nil {
		return queue()
	}
	r := &run{request: RunRequest{First: first}}
	s.group = r
	err := queue()
	s.group = nil
	if err != nil {
		r.refuse(s)
		return err
	}
	if len(r.works) == 0 {
		return nil
	}
	return s.submitRun(r)
}

// submit queues one work for a turn, alone or in the open group.
func (s *Sequencer) submit(w work) error {
	if s.group != nil {
		s.group.works = append(s.group.works, w)
		return nil
	}
	return s.submitRun(&run{works: []work{w}})
}

func (s *Sequencer) submitRun(r *run) error {
	if s.err != nil {
		r.refuse(s)
		return s.err
	}
	for _, w := range r.works {
		s.describe(&r.request, w)
	}
	turn, err := s.cfg.Order.SubmitRun(r.request)
	if err != nil {
		r.refuse(s)
		return err
	}
	r.turn = turn
	s.runs = append(s.runs, r)
	s.pump()
	return nil
}

// describe adds a work to its run's request. The first one gives the budget's
// key.
func (s *Sequencer) describe(r *RunRequest, w work) {
	origin, volume := s.cfg.Authority.Sequencer, s.members()[0]
	var operation, session record.UUID
	switch w := w.(type) {
	case *txn:
		origin, volume, operation = w.req.Origin, w.id.Request.Session.Anchor, w.req.Operation
		session = w.req.Session
		r.Slots += s.phaseLimit()
		slot := s.slotBytes(w.content())
		r.Bytes, r.Largest = r.Bytes+s.phaseLimit()*slot, max(r.Largest, slot)
		r.Transaction = true
		r.from(w.req.Origin, s.cfg.Authority.Sequencer)
		if w.adopted != nil && w.adopted.commit {
			r.Decided, r.Committed = true, append(r.Committed, w.id)
		}
	case *single:
		origin, volume, operation = w.ordinary.Origin, w.ordinary.Volume, w.ordinary.Operation
		r.from(w.ordinary.Origin, s.cfg.Authority.Sequencer)
		r.Slots += maxReissue
		slot := s.slotBytes(setupContent + w.content)
		r.Bytes, r.Largest = r.Bytes+maxReissue*slot, max(r.Largest, slot)
	case *barrier:
		operation = w.b.Operation
	}
	if len(r.Operations) == 0 {
		r.Origin, r.Volume, r.Session = origin, volume, session
	}
	if r.Session != session {
		r.Session = record.UUID{}
	}
	r.Operations = append(r.Operations, operation)
}

func (r *RunRequest) from(origin, sequencer record.Launch) {
	r.Partner, r.Remote = r.Partner || origin == sequencer, r.Remote || origin != sequencer
}

// phaseLimit bounds the slots of one transaction, reissues included.
func (s *Sequencer) phaseLimit() int { return maxReissue + 16*len(s.cfg.Authority.Volumes) }

// refuse undoes a run that got no turn. Nothing of it was claimed.
func (r *run) refuse(s *Sequencer) {
	for _, w := range r.works {
		if u, ok := w.(refusable); ok {
			u.refused(s)
		}
	}
	r.works = nil
}

func (t *txn) refused(s *Sequencer) {
	delete(s.txns, t.id.Request)
	if planner, ok := s.cfg.Planner.(Adopter); ok && t.adopted != nil {
		planner.Abandon(t.id)
	}
	s.resuming = slices.DeleteFunc(s.resuming, func(x *txn) bool { return x == t })
	s.reply(t.req.Origin, Reply{ID: t.id, State: Unknown})
}

func (w *single) refused(*Sequencer) {
	if w.undo != nil {
		w.undo()
	}
	if w.ordinary.Done != nil {
		w.ordinary.Done(false, record.SelectedRef{})
	}
}

// take makes the next work of the run that has the Order's turn the holder.
func (s *Sequencer) take() bool {
	for s.err == nil {
		if s.active == nil && !s.activate() {
			return false
		}
		r := s.active
		if !r.entered && r.tooEarly(s) {
			r.refuse(s)
			s.leave()
			continue
		}
		if !r.entered {
			ok, err := s.cfg.Gate.Enter(r.request)
			r.asked = err == nil
			if err != nil && !r.request.First {
				r.refuse(s)
				s.leave()
				continue
			}
			if r.request.First {
				r.turn.Waits(err)
			}
			if err != nil || !ok {
				return false
			}
			r.entered = true
		}
		if len(r.works) > 0 {
			s.holder, r.works = r.works[0], r.works[1:]
			return true
		}
		s.leave()
	}
	return false
}

// tooEarly reports a new transaction whose session lacks the affinity. It was queued behind
// the run that should have published it, and the Order refused that one. Nothing of the
// transaction was claimed, so it may come again; a claim could only be rejected for good.
func (r *run) tooEarly(s *Sequencer) bool {
	if len(r.works) == 0 {
		return false
	}
	t, ok := r.works[0].(*txn)
	return ok && t.adopted == nil && !s.affine(t)
}

// dropRefused answers for every run that the Order took back, also behind a run that
// is stuck, and for the active one if nothing of it was granted yet.
func (s *Sequencer) dropRefused() {
	if r := s.active; r != nil && r.turn.State() == TurnRefused {
		if s.holder != nil { // it found no room for its first grant
			r.works = append([]work{s.holder}, r.works...)
		}
		s.active, s.holder = nil, nil
		if r.asked {
			s.cfg.Gate.Leave(r.request)
		}
		r.refuse(s)
	}
	for _, r := range slices.Clone(s.runs) {
		if r.turn.State() == TurnRefused {
			s.runs = slices.DeleteFunc(s.runs, func(x *run) bool { return x == r })
			r.refuse(s)
		}
	}
}

// activate finds the run whose turn it is.
func (s *Sequencer) activate() bool {
	for _, r := range slices.Clone(s.runs) {
		state := r.turn.State()
		if state == TurnQueued {
			continue
		}
		if state == TurnFailed {
			s.fail(fmt.Errorf("%w: %w", errFailed, r.turn.Err()))
			return false
		}
		if state == TurnHeld {
			s.runs = slices.DeleteFunc(s.runs, func(x *run) bool { return x == r })
			s.active = r
			return true
		}
	}
	return false
}

// leave ends the active run's turn.
func (s *Sequencer) leave() {
	r := s.active
	sources := make([]record.SourceCoverage, 0, len(r.sources))
	for _, c := range r.sources {
		sources = append(sources, c)
	}
	if err := r.turn.End(r.last, sources); err != nil {
		s.fail(fmt.Errorf("origintxn: end of a run: %w", err))
		return
	}
	s.active = nil
	if r.asked {
		s.cfg.Gate.Leave(r.request)
	}
}

// slot is the place of the active run's next grant in the closure's order.
func (s *Sequencer) slot() (record.OrderedSlot, *record.SelectedRef) { return s.active.turn.Next() }

// placeGrant and placeSelection are how the engine's own frames are written: by the
// turn, which checks their slot.
func (s *Sequencer) placeGrant(slot record.OrderedSlot) Placer {
	return func(volume record.UUID, encode Encode) error { return s.active.turn.Grant(slot, volume, encode) }
}

func (s *Sequencer) placeSelection(slot record.OrderedSlot) Placer {
	return func(volume record.UUID, encode Encode) error { return s.active.turn.Select(slot, volume, encode) }
}

// resolved records a protected slot for the end of the run.
func (s *Sequencer) resolved(o record.Launch, selected record.SelectedRef, result record.NormalRef) {
	r := s.active
	r.last = &selected
	if r.sources == nil {
		r.sources = map[record.OriginStream]record.SourceCoverage{}
	}
	if old, ok := r.sources[result.Stream]; !ok || cmp.Less(old.Through, result.Sequence) {
		r.sources[result.Stream] = record.SourceCoverage{Stream: result.Stream, Holder: o, Through: result.Sequence, Last: result}
	}
}

// visibility is the generation of a transaction whose view barrier has slot.
func (s *Sequencer) visibility(slot record.OrderedSlot) uint64 {
	return s.cfg.Order.Base() + slot.Serial
}

// waits reports a frame that found no room: nothing was written,
// so the same step is tried again after the next Advance.
func (s *Sequencer) waits(err error) bool {
	return errors.Is(err, segment.ErrNoRoom)
}

// orderedClose refuses a close behind a floor that is still under way: as two runs
// they could change places.
func (s *Sequencer) orderedClose(id fsapi.SessionID) error {
	if r := s.retired[id]; s.group == nil && r != nil && r.pending > 0 {
		return ErrSessionState
	}
	return nil
}

// orderedAffinity refuses copies that would have no slot before them.
func (s *Sequencer) orderedAffinity() error {
	if s.cfg.Order.Head() == nil && (s.group == nil || len(s.group.works) == 0) {
		return fmt.Errorf("origintxn: affinity before the first slot; submit it together with its session")
	}
	return nil
}
