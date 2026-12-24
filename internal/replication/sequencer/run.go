package sequencer

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// This file makes the Machine the one order of ordinary and phase grants
// (docs/spec/Transactions/05-one-order.md, r15 slice 4a). Its third holder, beside
// a slot and a barrier, is a run of the phase engine (origintxn). Runs are
// disabled unless allowRuns was called, and only tests call it. The view and the
// verifier know a slot above the visible cut (4b), and M does (4c, memory.OneOrder); a
// checkpoint refuses.
//
// The Machine never calls the engine. A Step that gives a run its turn says so,
// and the caller then calls origintxn.Sequencer.Advance.

// framesPerSlot is what A writes for one phase slot at most: grant and
// certificate, and three frames more as M or as O.
const framesPerSlot = 5

// Reserver is a Ledger that can keep room for bytes of frames to come. The run's
// frames use it up; nobody else's may. segment.ErrNoRoom refuses, and then nothing is
// kept; ErrNeverFits says that no trim will help.
type Reserver interface {
	Reserve(bytes int) (release func(), err error)
}

// ErrNeverFits is a run that is larger than a whole stream of A. A successor whose first
// run is one cannot go on, and Step says so each time.
var ErrNeverFits = fmt.Errorf("%s: a run that no stream of A can hold: %w", errPrefix, fsapi.NoSpace)

// errPartner makes a run wait or be refused as one without room.
var errPartner = fmt.Errorf("%s: B has not said that it knows the rule for M: %w", errPrefix, fsapi.Busy)

// runs is the part of a Machine that exists only when runs are allowed.
type runs struct {
	ledgers map[record.UUID]Ledger // A's stream of each member volume
	base    uint64
	queued  map[*admission.Lease]*turn
	held    *turn
	head    *record.SelectedRef // the last protected slot, ordinary or phase
	given   bool                // a phase grant went out
	partner bool                // B said that it knows the rule for M (PartnerKnowsOrder)
	unseen  []certificate       // those that B has not got yet, oldest first
}

// certificate is A's selection of one slot.
type certificate struct {
	cut record.SelectedRef
	raw []byte
}

// turn is one run at the Machine. It implements origintxn.Turn.
type turn struct {
	m        *Machine
	lease    *admission.Lease
	request  origintxn.RunRequest
	refused  bool
	ready    bool // the closure and the room in A's streams are its own
	releases []func()
	last     *record.SelectedRef // of its last certificate, before that the head
	slot     record.OrderedSlot  // of its last grant
	open     bool                // that grant has no certificate yet
	toB      bool                // and its M is B
	granted  int
	written  map[record.UUID]int // bytes in A's stream of each volume
}

var (
	_ origintxn.Order = (*Machine)(nil)
	_ origintxn.Turn  = (*turn)(nil)
)

// allowRuns enables runs on a fresh Machine. ledgers are A's streams of the
// closure's other volumes. base is 0 for the first authority; for a successor it is
// the old base plus the highest serial that the old chain resolved, of any kind.
func (m *Machine) allowRuns(ctx context.Context, ledgers map[record.UUID]Ledger, base uint64) error {
	if m.runs != nil || m.gave || m.poisoned || m.slot != nil || m.barrier != nil || len(m.queued) != 0 || len(m.barriers) != 0 {
		return reject(fsapi.Stale, "runs allowed on a machine that already has history")
	}
	o, err := m.config.View.Begin(ctx)
	if err != nil {
		return err
	}
	cut, err := o.Cut()
	if err := errors.Join(err, o.Close()); err != nil {
		return err
	}
	if cut != nil {
		return reject(fsapi.Stale, "runs allowed over a view that already shows a slot")
	}
	all := map[record.UUID]Ledger{}
	for _, v := range m.config.Authority.Volumes {
		l := ledgers[v.Volume]
		if v.Volume == m.config.Stream.Volume {
			l = m.config.Ledger
		}
		if l == nil {
			return reject(fsapi.Invalid, "a member volume without a stream of A")
		}
		if _, ok := l.(Reserver); !ok {
			return reject(fsapi.Unsupported, "a stream of A that cannot keep room for a run")
		}
		all[v.Volume] = l
	}
	m.runs = &runs{ledgers: all, base: base, queued: map[*admission.Lease]*turn{}}
	return nil
}

// any reports a queued or holding run.
func (r *runs) any() bool { return r != nil && (r.held != nil || len(r.queued) != 0) }

// granted reports a run that has the closure and was granted something. One without a
// grant left nothing behind, like a request that waits for room.
func (r *runs) granted() bool { return r != nil && r.held != nil && r.held.granted > 0 }

// gave reports that a phase grant went out: the visible cut alone no longer says
// what this Machine did.
func (r *runs) gave() bool { return r != nil && r.given }

func (r *runs) inUse(operation record.UUID) bool {
	if r == nil {
		return false
	}
	if r.held != nil && slices.Contains(r.held.request.Operations, operation) {
		return true
	}
	for _, t := range r.queued {
		if slices.Contains(t.request.Operations, operation) {
			return true
		}
	}
	return false
}

// Spent reports that this Machine gave out a slot, a run's included, or that it
// may have. Its authority then has no second Machine: that one would start at
// serial 1 again. Only a new authority goes on.
func (m *Machine) Spent() bool { return m.gave || m.poisoned }

// GaveRun reports that a phase grant went out. The visible cut alone then no longer
// says what this Machine did, and a checkpoint, a snapshot cut and an export, which
// cannot carry phase slots yet, must refuse.
func (m *Machine) GaveRun() bool { return m.runs.gave() }

// Head implements origintxn.Order.
func (m *Machine) Head() *record.SelectedRef {
	if m.runs == nil {
		return nil
	}
	return m.runs.head
}

// Base implements origintxn.Order.
func (m *Machine) Base() uint64 {
	if m.runs == nil {
		return 0
	}
	return m.runs.base
}

// previous is the predecessor of the next slot. Without runs it is the cut that
// the request was planned on.
func (m *Machine) previous(cut *record.SelectedRef) *record.SelectedRef {
	if m.runs == nil {
		return cut
	}
	return m.runs.head
}

// planStands reports whether the view still shows the cut that the request was planned
// on. A request may wait between its plan and its candidate, and only the cut below the
// phase slots ties the plan to an image. It cannot be planned again: its identity is
// reserved.
func (m *Machine) planStands(ctx context.Context) (bool, error) {
	o, err := m.config.View.Begin(ctx)
	if err != nil {
		return false, err
	}
	cut, err := o.Cut()
	if err := errors.Join(err, o.Close()); err != nil {
		return false, err
	}
	planned := m.slot.plan.Cut
	return cut == nil && planned == nil || cut != nil && planned != nil && *cut == *planned, nil
}

// advanceHead records a published ordinary slot.
func (m *Machine) advanceHead(selected record.SelectedRef) {
	if m.runs != nil {
		head := selected // so that a write allocates nothing more without runs
		m.runs.head = &head
		m.runs.protected(m.slot.stage.Recipient == m.config.Authority.OwnerPartner, certificate{selected, m.slot.selRaw})
	}
}

// protected keeps the certificate of one slot for B, or forgets all if B was its M. It
// is one small frame for each slot in between; PartnerLearned ends a long row of them.
func (r *runs) protected(toB bool, c certificate) {
	if toB {
		r.unseen = nil
		return
	}
	r.unseen = append(r.unseen, c)
}

// Last is the last slot of the order, also in the middle of a run: the predecessor of
// the slot that is open now. It is the head of A's memory.OneOrder.
func (m *Machine) Last() *record.SelectedRef {
	switch {
	case m.runs == nil:
		return nil
	case m.runs.held != nil && m.runs.held.ready:
		return m.runs.held.last
	}
	return m.runs.head
}

// PartnerKnowsOrder records B's word that it checks A's grants by memory.OneOrder in
// both of its roles; a B whose roles do not share one must not give it. Before it no run gets its turn: a B without the rule refuses only
// after the grant is installed, and such a slot stays open for ever. The word holds for
// the life of B's launch.
func (m *Machine) PartnerKnowsOrder(b record.Launch) error {
	if m.runs == nil || b != m.config.Authority.OwnerPartner {
		return reject(fsapi.Permission, "not the word of the installed partner")
	}
	m.runs.partner = true
	return nil
}

// Unseen returns the certificates of the slots that B does not know, oldest first: they
// go to B with the fragment of an ordinary slot of A's, or ahead of it
// (memory.OneOrder.Learn, then PartnerLearned).
func (m *Machine) Unseen() [][]byte {
	if m.runs == nil {
		return nil
	}
	raws := make([][]byte, 0, len(m.runs.unseen))
	for _, c := range m.runs.unseen {
		raws = append(raws, c.raw)
	}
	return raws
}

// PartnerLearned records B's answer to Learn: the last slot whose certificate it took
// (memory.OneOrder.Taken). An answer that comes twice or late names one that is no longer
// in the row, and changes nothing.
func (m *Machine) PartnerLearned(last record.SelectedRef) error {
	if m.runs == nil {
		return reject(fsapi.Unsupported, "runs are disabled")
	}
	i := slices.IndexFunc(m.runs.unseen, func(c certificate) bool { return c.cut == last })
	m.runs.unseen = slices.Clone(m.runs.unseen[i+1:])
	return nil
}

// SubmitRun implements origintxn.Order: it queues a run in the same fair queue as
// requests and barriers. A First run gets the closure at once, and is refused
// unless nothing came before it.
func (m *Machine) SubmitRun(r origintxn.RunRequest) (origintxn.Turn, error) {
	switch {
	case m.runs == nil:
		return nil, reject(fsapi.Unsupported, "runs are disabled")
	case m.poisoned:
		return nil, ErrPoisoned
	case len(r.Operations) == 0 || r.Slots < 0 || r.Bytes < 0 || !r.Origin.Incarnation.Valid() || m.runs.ledgers[r.Volume] == nil:
		return nil, reject(fsapi.Invalid, "malformed run")
	case !slices.Contains(m.config.Authority.Admitted, r.Origin.Node):
		return nil, reject(fsapi.Permission, "origin not admitted")
	case r.First && (m.Spent() || !m.Quiescent()):
		return nil, reject(fsapi.Stale, "a successor's run that is not the first turn")
	}
	for i, operation := range r.Operations {
		if !operation.Valid() {
			return nil, reject(fsapi.Invalid, "run without operation")
		}
		if m.inUse(operation) || slices.Contains(r.Operations[:i], operation) {
			return nil, reject(fsapi.Exists, "operation already submitted")
		}
	}
	lease, err := m.config.Budget.Enqueue(admission.Request{Peer: hex.EncodeToString(r.Origin.Node[:]), Volume: hex.EncodeToString(r.Volume[:]),
		Closure: m.config.Closure, Class: admission.Live, Cost: m.config.Cost, Mutating: true})
	if err != nil {
		return nil, fmt.Errorf("%s: admission: %w", errPrefix, err)
	}
	r.Operations = slices.Clone(r.Operations)
	if r.Bytes == 0 { // it does not say: count each frame as the largest
		r.Bytes = r.Slots * framesPerSlot * record.MaxFrame
	}
	t := &turn{m: m, lease: lease, request: r, written: map[record.UUID]int{}}
	if !r.First {
		m.runs.queued[lease] = t
		return t, nil
	}
	if next, ok := m.config.Budget.Next(); !ok || next != lease {
		return nil, errors.Join(reject(fsapi.Busy, "the closure is not free for its first run"), lease.Release())
	}
	m.runs.held = t
	return t, nil
}

// stepRun gives a dispatched run its turn, or reports the one that holds the
// closure. It returns false when no run is involved.
func (m *Machine) stepRun(lease *admission.Lease) (Event, bool, error) {
	r := m.runs
	if r == nil {
		return Event{}, false, nil
	}
	if lease != nil {
		t, ok := r.queued[lease]
		if !ok {
			return Event{}, false, nil
		}
		delete(r.queued, lease)
		r.held = t
	}
	t := r.held
	if t == nil {
		return Event{}, false, nil
	}
	event := Event{Kind: Waiting, Operation: t.request.Operations[0], Slot: t.slot}
	if t.ready {
		return event, true, nil
	}
	if err := t.reserve(); err != nil {
		if t.request.First && errors.Is(err, ErrNeverFits) {
			return event, true, err
		}
		if t.request.First {
			return event, true, nil // nobody may go before it
		}
		event.Kind, event.Code = Denied, fsapi.Busy
		if errors.Is(err, ErrNeverFits) {
			event.Code = fsapi.NoSpace
		}
		return event, true, t.refuse()
	}
	t.ready, t.last = true, r.head
	event.Kind = RunStarted
	return event, true, nil
}

// reserve keeps room for all the run's bytes in every stream of A.
func (t *turn) reserve() error {
	if t.request.Slots == 0 {
		return nil
	}
	if !t.m.runs.partner {
		return errPartner
	}
	for _, v := range t.m.config.Authority.Volumes {
		release, err := t.m.runs.ledgers[v.Volume].(Reserver).Reserve(t.request.Bytes)
		if err != nil {
			t.release()
			return err
		}
		t.releases = append(t.releases, release)
	}
	return nil
}

func (t *turn) release() {
	for _, f := range t.releases {
		f()
	}
	t.releases = nil
}

// refuse takes a run back that was granted nothing.
func (t *turn) refuse() error {
	r := t.m.runs
	if err := t.lease.Release(); err != nil {
		return fmt.Errorf("%s: release refused run: %w", errPrefix, err)
	}
	delete(r.queued, t.lease)
	if r.held == t {
		r.held = nil
	}
	t.release()
	t.refused, t.ready = true, false
	return nil
}

// State implements origintxn.Turn.
func (t *turn) State() origintxn.TurnState {
	switch {
	case t.refused: // also at a poisoned Machine: it had no effect
		return origintxn.TurnRefused
	case t.m.poisoned:
		return origintxn.TurnFailed
	case t.ready:
		return origintxn.TurnHeld
	}
	return origintxn.TurnQueued
}

// Next implements origintxn.Turn.
func (t *turn) Next() (record.OrderedSlot, *record.SelectedRef) {
	serial := uint64(1)
	if t.last != nil {
		serial = t.last.Slot.Serial + 1
	}
	return record.OrderedSlot{Authority: t.m.hash, Sequencer: t.m.config.Authority.Sequencer, Serial: serial}, t.last
}

// holds refuses a frame of a run that does not have the closure.
func (t *turn) holds() error {
	if t.m.poisoned {
		return ErrPoisoned
	}
	if t.m.runs.held != t || !t.ready {
		return reject(fsapi.Stale, "run without its turn")
	}
	return nil
}

// Grant implements origintxn.Turn. It installs one phase grant at the next serial.
func (t *turn) Grant(slot record.OrderedSlot, volume record.UUID, encode origintxn.Encode) error {
	if err := t.holds(); err != nil {
		return err
	}
	if next, _ := t.Next(); t.open || slot != next {
		return reject(fsapi.Invalid, "phase grant out of order")
	}
	if t.granted >= t.request.Slots {
		return reject(fsapi.Invalid, "phase grant beyond the run's room")
	}
	if _, err := t.m.place(volume, encode); err != nil {
		return err
	}
	t.m.gave, t.m.runs.given = true, true
	t.slot, t.open, t.toB = slot, true, false
	t.granted++
	return nil
}

// Select implements origintxn.Turn. It installs the certificate of the open grant.
func (t *turn) Select(slot record.OrderedSlot, volume record.UUID, encode origintxn.Encode) error {
	if err := t.holds(); err != nil {
		return err
	}
	if !t.open || slot != t.slot {
		return reject(fsapi.Invalid, "certificate without its grant")
	}
	var raw []byte
	ref, err := t.m.place(volume, func(n uint64) ([]byte, record.NormalRef, error) {
		frame, ref, err := encode(n)
		raw = frame
		return frame, ref, err
	})
	if err != nil {
		return err
	}
	t.last, t.open = &record.SelectedRef{Slot: slot, Certificate: ref}, false
	t.m.runs.protected(t.toB, certificate{*t.last, bytes.Clone(raw)}) // no grant follows before M has it
	return nil
}

// Unseen implements origintxn.Turn.
func (t *turn) Unseen() [][]byte {
	t.toB = t.open
	return t.m.Unseen()
}

// End implements origintxn.Turn. The run's last slot becomes the head, and what its
// origins hold joins the coverage that a barrier names.
func (t *turn) End(last *record.SelectedRef, sources []record.SourceCoverage) error {
	if err := t.holds(); err != nil {
		return err
	}
	if t.open || (last == nil) != (t.granted == 0) || last != nil && *last != *t.last {
		return reject(fsapi.Invalid, "run ended before its last slot was protected")
	}
	if err := t.lease.Release(); err != nil {
		return fmt.Errorf("%s: release run: %w", errPrefix, err)
	}
	t.release()
	r := t.m.runs
	r.held, r.head = nil, t.last
	t.m.cover(sources)
	return nil
}

// Fail implements origintxn.Turn. The run keeps the closure: what its last phase
// left behind is unknown.
func (t *turn) Fail(error) { t.m.poisoned = true }

// PlaceFrame is the origintxn.Placer of A's streams: A writes what it creates as M
// or as O of a phase slot through the same ledgers as its grants.
func (m *Machine) PlaceFrame(volume record.UUID, encode origintxn.Encode) error {
	_, err := m.place(volume, encode)
	return err
}

func (m *Machine) place(volume record.UUID, encode origintxn.Encode) (record.NormalRef, error) {
	if m.poisoned {
		return record.NormalRef{}, ErrPoisoned
	}
	if m.runs == nil || m.runs.ledgers[volume] == nil {
		return record.NormalRef{}, reject(fsapi.Unsupported, "no stream of A for a phase frame")
	}
	ledger := m.runs.ledgers[volume]
	raw, ref, err := encode(ledger.Next())
	if err != nil {
		return ref, err
	}
	if t := m.runs.held; t != nil {
		if t.written[volume]+len(raw) > t.request.Bytes {
			return ref, reject(fsapi.Invalid, "phase frame beyond the run's room")
		}
		t.written[volume] += len(raw)
		defer func() {
			if err != nil {
				t.written[volume] -= len(raw)
			}
		}()
	}
	// Not cut short by a caller that goes away: a half-done append would poison.
	err = m.installIn(context.Background(), ledger, ref, raw)
	return ref, err
}

// denyHeldRun takes back the run that has the closure while nothing of it was
// granted. A successor's first run stays: nobody may go before it, and it does not keep
// a checkpoint waiting (Between).
func (m *Machine) denyHeldRun() (bool, error) {
	if m.poisoned || m.runs == nil || m.runs.held == nil || m.runs.granted() || m.runs.held.request.First {
		return false, nil
	}
	return true, m.runs.held.refuse()
}

// withdrawRuns takes back what came on an ended session and was granted nothing.
func (m *Machine) withdrawRuns(session record.UUID) error {
	if m.runs == nil {
		return nil
	}
	var errs []error
	for _, t := range m.runs.queued {
		if t.request.Session == session {
			errs = append(errs, t.refuse())
		}
	}
	if t := m.runs.held; t != nil && t.request.Session == session {
		_, err := m.denyHeldRun()
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// denyRuns takes back every queued run. The one that has the closure stays.
func (m *Machine) denyRuns() error {
	if m.runs == nil {
		return nil
	}
	var errs []error
	for _, t := range m.runs.queued {
		errs = append(errs, t.refuse())
	}
	return errors.Join(errs...)
}

// Reserve implements Reserver when the source does.
func (s *StreamAllocator) Reserve(bytes int) (func(), error) {
	if gated := s.gated.Load(); gated != nil {
		return nil, *gated
	}
	if r, ok := s.source.(Reserver); ok {
		return r.Reserve(bytes)
	}
	return nil, fmt.Errorf("%s: a source that keeps no room for runs: %w", errPrefix, segment.ErrNoRoom)
}
