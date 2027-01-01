package sequencer

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// This file makes the Machine the one order of ordinary and phase grants
// (docs/spec/Transactions/05-one-order.md, r15 slice 4a). Its third holder, beside
// a slot and a barrier, is a run of the phase engine (origintxn). Runs are
// disabled unless allowRuns was called, which only NewWithRuns does. The view and the
// verifier know a slot above the visible cut (4b), and M does (4c, memory.OneOrder); a
// checkpoint refuses.
//
// The Machine never calls the engine. A Step that gives a run its turn says so,
// and the caller then calls origintxn.Sequencer.Advance.

// FramesPerSlot is what A writes for one phase slot at most: grant and
// certificate, and three frames more as M or as O.
const FramesPerSlot = 5

// Reserver is a Ledger that can keep room for the frames of a run. The run's frames use
// it up; nobody else's may. segment.ErrNoRoom refuses, and then nothing is kept;
// segment.ErrNeverFits says that no trim will help. *segment.OriginSource has it, and all
// that writes to one passes it on.
type Reserver interface {
	KeepRun(segment.RunRoom) (release func(), err error)
}

// ErrNeverFits is a run that is larger than a whole stream of A. A successor whose first
// run is one cannot go on, and Step says so each time.
var ErrNeverFits = fmt.Errorf("%s: a run that no stream of A can hold: %w", errPrefix, fsapi.NoSpace)

// runs is the part of a Machine that exists only when runs are allowed.
type runs struct {
	ledgers map[record.UUID]Ledger // A's stream of each member volume
	base    uint64
	queued  map[*admission.Lease]*turn
	held    *turn
	head    *record.SelectedRef // the last protected slot, ordinary or phase
	given   bool                // a phase grant went out
	wrote   int64               // bytes of all phase frames, in all streams
	phases  []phaseStart        // of the slots that B may have, in their order
	let     int64               // of wrote, what B let go (PartnerForgot)
	row     row                 // what B lacks of it
	order   record.UUID         // of B's word (PartnerSays); zero: none yet
	off     error               // no run and no write of A's begins under this authority any more

	inputs   RunInputs
	waiting  record.UUID // the operation at the head that waits, and since when
	since    time.Time
	taken    bool // the successor's first run was taken back: no run begins, writes do
	noRoom   bool // a run found none, and B did not answer since
	refusing bool // one was overdue, and nothing was granted since
}

// certificate is A's selection of one slot.
type certificate struct {
	cut record.SelectedRef
	raw []byte
}

// turn is one run at the Machine. It implements origintxn.Turn.
type turn struct {
	m        *Machine
	holder   func() context.Context // of the stream lock (HeldBy)
	lease    *admission.Lease
	request  origintxn.RunRequest
	refused  bool
	ready    bool // the closure and the room in A's streams are its own
	releases []func()
	last     *record.SelectedRef // of its last certificate, before that the head
	slot     record.OrderedSlot  // of its last grant
	open     bool                // that grant has no certificate yet
	toB      bool                // and its M is B
	usedB    bool                // some grant's was
	granted  int
	written  map[record.UUID]int // bytes in A's stream of each volume
}

var (
	_ origintxn.Order = (*Machine)(nil)
	_ origintxn.Turn  = (*turn)(nil)
)

// allowRuns enables runs on a fresh Machine.
func (m *Machine) allowRuns(ctx context.Context, in RunInputs) error {
	if in.Certificates == nil || in.Stop == nil || in.Now == nil {
		return reject(fsapi.Invalid, "runs without a reader of A's streams, a stop for their trim or a clock")
	}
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
		l := in.Ledgers[v.Volume]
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
	m.runs = &runs{ledgers: all, base: in.Base, inputs: in, queued: map[*admission.Lease]*turn{}}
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
// says what this Machine did, and a checkpoint and a snapshot cut, which cannot carry
// phase slots yet, must refuse. ExportTransfer can (transfer_mixed.go).
func (m *Machine) GaveRun() bool { return m.runs.gave() }

// phaseStart is one phase slot, and what all phase frames before it have.
type phaseStart struct {
	serial uint64
	wrote  int64
}

// PartnerForgot says that B holds no phase slot before the one with serial below any more.
func (m *Machine) PartnerForgot(below uint64) {
	r := m.runs
	if r == nil {
		return
	}
	n := slices.IndexFunc(r.phases, func(p phaseStart) bool { return p.serial >= below })
	if n < 0 {
		n = len(r.phases)
		r.let = r.wrote
	} else {
		r.let = r.phases[n].wrote
	}
	r.phases = slices.Delete(r.phases, 0, n)
}

// RunBytes is what all phase frames have that A wrote under this authority, but for the slots that
// B let go. For work of A's own B retains at most these: the fragment with its grant, the choice,
// the certificate and the result.
func (m *Machine) RunBytes() int64 {
	if m.runs == nil {
		return 0
	}
	return m.runs.wrote - m.runs.let
}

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
		m.protected(m.slot.stage.Recipient == m.config.Authority.OwnerPartner, certificate{selected, m.slot.selRaw})
	}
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

// RunHolds reports that slot is the last one granted to the run that holds the closure now.
// Before that run ends, no other holder's grant goes out. False for a run that cannot end,
// as its B is lost.
func (m *Machine) RunHolds(slot record.OrderedSlot) bool {
	return m.runs != nil && m.runs.held != nil && m.runs.held.granted > 0 && m.runs.held.slot == slot && !m.stuck()
}

// SubmitRun implements origintxn.Order: it queues a run in the same fair queue as
// requests and barriers. A First run gets the closure at once, and is refused
// unless nothing came before it.
func (m *Machine) SubmitRun(r origintxn.RunRequest) (origintxn.Turn, error) {
	return m.submitRun(r, context.Background)
}

func (m *Machine) submitRun(r origintxn.RunRequest, holder func() context.Context) (origintxn.Turn, error) {
	switch {
	case m.runs == nil:
		return nil, reject(fsapi.Unsupported, "runs are disabled")
	case m.poisoned:
		return nil, ErrPoisoned
	case m.runs.off != nil:
		return nil, m.runs.off
	case m.runs.taken:
		return nil, errTaken
	case m.runs.blocked():
		return nil, errPartner
	case len(r.Operations) == 0 || r.Slots < 0 || r.Bytes < 0 || r.Largest < 0 || r.Largest > r.Bytes || !r.Origin.Incarnation.Valid() || m.runs.ledgers[r.Volume] == nil:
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
		r.Bytes, r.Largest = r.Slots*FramesPerSlot*record.MaxFrame, record.MaxFrame
	}
	if r.Largest == 0 {
		r.Largest = r.Bytes
	}
	t := &turn{m: m, holder: holder, lease: lease, request: r, written: map[record.UUID]int{}}
	if !r.First {
		m.runs.queued[lease] = t
		return t, nil
	}
	if next, ok := m.config.Budget.Next(); !ok || next != lease {
		return nil, errors.Join(reject(fsapi.Busy, "the closure is not free for its first run"), lease.Release())
	}
	m.runs.held = t
	if r.Decided {
		m.unfinished.Store(&Unfinished{Partner: m.config.Authority.OwnerPartner, Since: m.runs.inputs.Now(), Transactions: r.Committed, Why: m.runs.mayRun()})
	}
	return t, nil
}

// stepRun gives a dispatched run its turn, or reports the one that holds the
// closure. It returns false when no run is involved.
func (m *Machine) stepRun(ctx context.Context, lease *admission.Lease) (Event, bool, error) {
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
		r.noRoom = r.noRoom || errors.Is(err, segment.ErrNoRoom)
		if t.request.First && errors.Is(err, ErrNeverFits) {
			m.waitsFor(err)
			return event, true, err
		}
		if t.request.First { // nobody may go before it
			m.waitsFor(err)
			m.waits(event.Operation)
			if r.blocked() {
				if e, denied, err := m.denyBehind(ctx); denied {
					return e, true, err
				}
			}
			return event, true, nil
		}
		event.Kind, event.Code = Denied, fsapi.Busy
		if errors.Is(err, ErrNeverFits) {
			event.Code = fsapi.NoSpace
		} else if errors.Is(err, fsapi.Unavailable) {
			event.Code = fsapi.Unavailable
		}
		return event, true, t.refuse()
	}
	t.ready, t.last, r.refusing = true, r.head, false
	m.waitsFor(nil)
	event.Kind = RunStarted
	return event, true, nil
}

// reserve keeps room for all the run's bytes in every stream of A.
func (t *turn) reserve() error {
	if t.request.Slots == 0 {
		return nil
	}
	if t.m.config.Issued.Stopped() {
		return ErrGrantsStopped
	}
	if err := t.m.runs.mayRun(); err != nil {
		return err
	}
	room := segment.RunRoom{Frames: t.request.Slots * FramesPerSlot, Bytes: int64(t.request.Bytes), Largest: int64(t.request.Largest)}
	for _, v := range t.m.config.Authority.Volumes {
		release, err := t.m.runs.ledgers[v.Volume].(Reserver).KeepRun(room)
		if err != nil {
			t.release()
			if errors.Is(err, segment.ErrNeverFits) {
				return fmt.Errorf("%w: volume %v: %w", ErrNeverFits, v.Volume, err)
			}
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

// abandon gives back the places in the budget and the room in the streams of every run (Machine.Abandon). One that waits is
// refused, as it had no effect. The one that has the turn fails: what it was granted may have been decided, and only the successor knows.
func (r *runs) abandon() error {
	if r == nil {
		return nil
	}
	var errs []error
	end := func(t *turn) bool {
		if err := t.lease.Release(); err != nil {
			errs = append(errs, fmt.Errorf("%s: release abandoned run: %w", errPrefix, err))
			return false
		}
		t.release()
		t.refused, t.ready = t != r.held, false
		return true
	}
	for lease, t := range r.queued {
		if end(t) {
			delete(r.queued, lease)
		}
	}
	if r.held != nil && end(r.held) {
		r.held = nil
	}
	return errors.Join(errs...)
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
	case t.m.poisoned, t.stuck():
		return origintxn.TurnFailed
	case t.ready:
		return origintxn.TurnHeld
	}
	return origintxn.TurnQueued
}

// stuck reports a turn that cannot go on, as its M is a B that is lost.
func (t *turn) stuck() bool { return t.m.runs.held == t && t.ready && t.needsB() && t.m.stuck() }

// Err implements origintxn.Turn.
func (t *turn) Err() error {
	if t.stuck() {
		return errLost
	}
	return ErrPoisoned
}

// Waits implements origintxn.Turn. A lost B comes first: with it the run does not begin,
// whatever the gate says.
func (t *turn) Waits(why error) {
	if t.stuck() {
		return
	}
	t.m.waitsFor(why)
	if u := t.m.unfinished.Load(); u != nil {
		next := *u
		next.AtGate = why != nil
		t.m.unfinished.Store(&next)
	}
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
	if t.stuck() {
		return errLost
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
	before := t.m.runs.wrote
	if err := t.m.counted(slot.Serial, func() error {
		_, err := t.m.place(t.holder(), volume, encode)
		return err
	}); err != nil {
		return err
	}
	t.m.gave, t.m.runs.given = true, true
	t.m.runs.phases = append(t.m.runs.phases, phaseStart{slot.Serial, before})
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
	ref, err := t.m.place(t.holder(), volume, func(n uint64) ([]byte, record.NormalRef, error) {
		frame, ref, err := encode(n)
		raw = frame
		return frame, ref, err
	})
	if err != nil {
		return err
	}
	t.last, t.open = &record.SelectedRef{Slot: slot, Certificate: ref}, false
	t.m.protected(t.toB, certificate{*t.last, bytes.Clone(raw)}) // no grant follows before M has it
	return nil
}

// ToPartner implements origintxn.Turn.
func (t *turn) ToPartner() { t.toB, t.usedB = t.open, t.usedB || t.open }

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
	if t.decided() {
		t.m.unfinished.Store(nil)
	}
	r.row.spill()
	t.m.cover(sources)
	return nil
}

// Fail implements origintxn.Turn. The run keeps the closure: what its last phase
// left behind is unknown. If only B is missing the Machine stays, to refuse by name what
// comes behind.
func (t *turn) Fail(error) {
	if !t.stuck() {
		t.m.poisoned = true
	}
}

// PlaceFrame is the origintxn.Placer of A's streams: A writes what it creates as M
// or as O of a phase slot through the same ledgers as its grants.
func (m *Machine) PlaceFrame(volume record.UUID, encode origintxn.Encode) error {
	_, err := m.place(context.Background(), volume, encode)
	return err
}

// place writes under the holder of the stream lock that ctx names. A holder's context is
// never cut short by a caller that goes away: a half-done append would poison.
func (m *Machine) place(ctx context.Context, volume record.UUID, encode origintxn.Encode) (record.NormalRef, error) {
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
		if len(raw) > t.request.Largest || t.written[volume]+len(raw) > t.request.Bytes {
			return ref, reject(fsapi.Invalid, "phase frame beyond the run's room")
		}
		t.written[volume] += len(raw)
		defer func() {
			if err != nil {
				t.written[volume] -= len(raw)
			}
		}()
	}
	if err = m.installIn(ctx, ledger, ref, raw); err == nil {
		m.runs.wrote += int64(len(raw))
	}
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

// KeepRun implements Reserver when the source does.
func (s *StreamAllocator) KeepRun(room segment.RunRoom) (func(), error) {
	if gated := s.gated.Load(); gated != nil {
		return nil, *gated
	}
	if r, ok := s.source.(Reserver); ok {
		return r.KeepRun(room)
	}
	return nil, fmt.Errorf("%s: a source that keeps no room for runs: %w", errPrefix, segment.ErrNeverFits)
}
