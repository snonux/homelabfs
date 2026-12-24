package sequencer

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// This file is A's side of B's word and of the certificates that B lacks
// (docs/spec/Transactions/06-one-order-joining.md, r15 slice 4d-1). It acts only with
// runs allowed.

const (
	// maxUnseen is how many slots B may owe an answer for. From there on no run begins, and
	// no grant goes out whose M is B.
	maxUnseen = 256
	// partSlots is how many older certificates A reads back at once.
	partSlots = 128
	// maxReadBack bounds what A reads back at once for an order that B made again.
	maxReadBack = 4096
	// HolderWait is how long a write waits for room or for a proof, and a successor's first
	// run for B's word, before AnswerOverdue answers.
	HolderWait = 5 * time.Second
)

// CertificateReader reads a certificate back that A itself wrote. Any error counts as a
// certificate that is lost.
type CertificateReader interface {
	Certificate(ref record.NormalRef) ([]byte, error)
}

// RunInputs is what the Machine needs for runs and cannot have itself.
type RunInputs struct {
	// Ledgers are A's streams of the closure's other volumes.
	Ledgers map[record.UUID]Ledger
	// Base is 0 for the first authority; for a successor it is the old base plus the
	// highest serial that the old chain resolved, of any kind.
	Base uint64
	// Certificates reads A's streams.
	Certificates CertificateReader
	// Stop tells the trim of A's streams what must stay: for each volume the first position
	// of a certificate that B lacks. An empty map lets everything go. It is called under
	// the lock of the Machine's caller, whenever that changes.
	Stop func(map[record.UUID]uint64)
	Now  func() time.Time
}

var (
	// errPartner is why a run gets no turn before B's word.
	errPartner = fmt.Errorf("%s: WAITING(order-word): B has not said that it knows the rule for M: %w", errPrefix, fsapi.Unavailable)
	errSilent  = fmt.Errorf("%s: B owes an answer for too many slots: %w", errPrefix, fsapi.Busy)
	// Each of these is for the life of the authority.
	errGivenUp = fmt.Errorf("%s: runs are off: B did not answer before A's stream ran out of room: %w", errPrefix, fsapi.Unavailable)
	errTaken   = fmt.Errorf("%s: runs are off: the successor's first run was taken back without B's word: %w", errPrefix, fsapi.Unavailable)
	errLost    = fmt.Errorf("%s: runs are off: WAITING(order-lost): B made its order again and A cannot give it what it lacks: %w", errPrefix, fsapi.Unavailable)
)

// row is the certificates of the slots that B lacks, as far as A knows.
type row struct {
	known *record.SelectedRef    // the last slot that B knows
	end   *record.SelectedRef    // the last protected slot
	parts []record.SelectedRef   // of each partSlots certificates that are not in tail, the last; oldest first
	tail  []certificate          // the newest, all of them if there are no parts
	first map[record.UUID]uint64 // what the trim must leave
}

func serial(at *record.SelectedRef) uint64 {
	if at == nil {
		return 0
	}
	return at.Slot.Serial
}

func (r *row) length() uint64 { return serial(r.end) - serial(r.known) }

func (r *row) forget() { r.parts, r.tail, r.first = nil, nil, nil }

func (r *row) add(c certificate) {
	r.tail = append(r.tail, c)
	r.keep(c.cut)
}

// keep notes a certificate that the trim must leave.
func (r *row) keep(cut record.SelectedRef) {
	at := cut.Certificate
	if first, ok := r.first[at.Stream.Volume]; !ok || at.Sequence < first {
		if r.first == nil {
			r.first = map[record.UUID]uint64{}
		}
		r.first[at.Stream.Volume] = at.Sequence
	}
}

// spill leaves the newest certificates in RAM. Not in the middle of a run, whose next
// grant may need all of them.
func (r *row) spill() {
	for len(r.tail) >= maxUnseen {
		r.parts = append(r.parts, r.tail[partSlots-1].cut)
		r.tail = slices.Clone(r.tail[partSlots:])
	}
}

// taken drops what B says it has. A late answer names a slot that is no longer in the
// row, and drops nothing. An answer that names a slot inside a part drops
// nothing: the part goes to B again, and the next answer names its end.
func (r *row) taken(last record.SelectedRef) {
	if i := slices.Index(r.parts, last); i >= 0 {
		r.known, r.parts = &last, slices.Clone(r.parts[i+1:])
		return // first may name more than B lacks now, which is safe
	}
	i := slices.IndexFunc(r.tail, func(c certificate) bool { return c.cut == last })
	if i < 0 {
		return
	}
	r.known, r.parts, r.tail, r.first = &last, nil, slices.Clone(r.tail[i+1:]), nil
	for _, c := range r.tail {
		r.keep(c.cut)
	}
}

// stopTrim tells the trim what must stay, if that changed.
func (m *Machine) stopTrim(before map[record.UUID]uint64) {
	if now := m.runs.row.first; !maps.Equal(before, now) {
		m.runs.inputs.Stop(maps.Clone(now))
	}
}

// protected records one protected slot: its certificate waits for B, or B was its M and
// knows all.
func (m *Machine) protected(toB bool, c certificate) {
	r := &m.runs.row
	before := maps.Clone(r.first)
	r.end = &c.cut
	if toB {
		r.known = r.end
		r.forget()
	} else if m.runs.off == nil {
		r.add(c)
		if m.runs.held == nil {
			r.spill()
		}
	}
	m.stopTrim(before)
}

// turnOff ends the runs for this authority and lets the trim go on. The run that has the
// closure goes to its end.
func (m *Machine) turnOff(reason error) {
	before := m.runs.row.first
	m.runs.off = reason
	m.runs.row.forget()
	m.stopTrim(before)
}

// mayRun is nil if a run may begin.
func (r *runs) mayRun() error {
	switch {
	case r.off != nil:
		return r.off
	case !r.order.Valid():
		return errPartner
	case r.row.length() >= maxUnseen:
		return errSilent
	}
	return nil
}

// RunsBlocked says by name why no run may begin now, or nil.
func (m *Machine) RunsBlocked() error {
	if m.runs == nil {
		return nil
	}
	return m.runs.mayRun()
}

// refusesB reports that B would refuse the next slot if it were its M, after the grant is
// installed: that slot would stay open for ever.
func (r *runs) refusesB() bool {
	return r != nil && (errors.Is(r.off, errLost) || r.row.length() > 0 && r.mayRun() != nil)
}

// openAtB reports an open slot whose M is B.
func (m *Machine) openAtB() bool {
	if t := m.runs.held; t != nil && t.open && t.toB {
		return true
	}
	return m.slot != nil && m.slot.phase >= granted && m.slot.stage.Recipient == m.config.Authority.OwnerPartner
}

// PartnerSays records an OrderKnown of B: its word, that it checks A's grants by one order
// in both of its memory roles, and its answer to certificates. Before the word no run gets
// its turn. The word holds for the life of B's launch and of the order that it names.
func (m *Machine) PartnerSays(k origintxn.OrderKnown) error {
	r := m.runs
	switch {
	case r == nil || k.Launch != m.config.Authority.OwnerPartner || k.Authority != m.hash:
		return reject(fsapi.Permission, "not the word of the installed partner")
	case !k.Order.Valid() || serial(k.Last) > serial(m.Last()):
		return reject(fsapi.Invalid, "B knows a slot that A did not give out")
	case r.off != nil || k.Order == r.order && k.Last == nil: // nil: none, or a slot is open now
		return nil
	case k.Order == r.order:
		before := maps.Clone(r.row.first)
		r.row.taken(*k.Last)
		m.stopTrim(before)
		return nil
	}
	open := m.openAtB()
	again := r.order.Valid()
	r.order = k.Order
	switch {
	case open && again:
		m.turnOff(errLost) // B has no copy of it
	case open || k.Last == nil && r.row.known == nil || k.Last != nil && r.row.known != nil && *k.Last == *r.row.known:
	default:
		if err := m.restart(k.Last); err != nil {
			m.turnOff(fmt.Errorf("%w: %w", errLost, err))
		}
	}
	return nil
}

// restart builds the row again from what a new order of B knows, out of A's streams.
func (m *Machine) restart(known *record.SelectedRef) error {
	r := &m.runs.row
	limit := m.runs.readBack
	n := int(min(serial(r.end)-min(serial(known), serial(r.end)), uint64(limit)+1))
	if n > limit {
		return fmt.Errorf("more than %d slots", limit)
	}
	if n == 0 && (known == nil) != (r.end == nil) || n == 0 && known != nil && *known != *r.end {
		return errors.New("B knows another last slot")
	}
	keep := n // in RAM
	if n >= maxUnseen {
		keep = partSlots + n%partSlots
	}
	next := row{known: known, end: r.end}
	left := n
	if err := m.back(r.end, known, n, func(c certificate) {
		if left > n-keep {
			next.tail = append(next.tail, c)
		} else if left%partSlots == 0 {
			next.parts = append(next.parts, c.cut)
		}
		next.keep(c.cut)
		left--
	}); err != nil {
		return err
	}
	slices.Reverse(next.tail)
	slices.Reverse(next.parts)
	before := r.first
	*r = next
	m.stopTrim(before)
	return nil
}

// back reads n certificates from the one of last down to the one after known.
func (m *Machine) back(last, known *record.SelectedRef, n int, see func(certificate)) error {
	at := last
	for range n {
		if at == nil {
			return errors.New("the certificates end too early")
		}
		raw, err := m.runs.inputs.Certificates.Certificate(at.Certificate)
		if err != nil {
			return fmt.Errorf("read the certificate of slot %d: %w", at.Slot.Serial, err)
		}
		rec, err := record.DecodeNormal(raw)
		if err != nil {
			return err
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			return err
		}
		s, ok := rec.Payload.(record.SlotSelection)
		if !ok || ref != at.Certificate || s.Slot != at.Slot {
			return fmt.Errorf("another frame in place of the certificate of slot %d", at.Slot.Serial)
		}
		see(certificate{*at, raw})
		at = s.Predecessor
	}
	if (at == nil) != (known == nil) || at != nil && *at != *known {
		return errors.New("the certificates do not lead to the last slot that B knows")
	}
	return nil
}

// Unseen returns the certificates in RAM that B lacks, oldest first. They are all that it
// lacks whenever a grant goes out whose M is B.
func (m *Machine) Unseen() [][]byte {
	if m.runs == nil {
		return nil
	}
	return raws(m.runs.row.tail)
}

func raws(tail []certificate) [][]byte {
	out := make([][]byte, 0, len(tail))
	for _, c := range tail {
		out = append(out, c.raw)
	}
	return out
}

// Due reports that A should send B the next part ahead of a grant: half of what stops the
// runs waits, or a write waits for room that the trim may not make. Never beside an open
// slot of B.
func (m *Machine) Due() bool {
	r := m.runs
	if r == nil || r.off != nil || !r.order.Valid() || r.row.length() == 0 || m.openAtB() {
		return false
	}
	return r.row.length() >= maxUnseen/2 || m.slot != nil && m.slot.full
}

// NextPart returns the oldest certificates that B lacks, at most maxUnseen, for
// origintxn.Partner.Learn. It reads them back if they are no longer in RAM; if it cannot,
// runs are off. Until B's answer it returns the same ones.
func (m *Machine) NextPart() ([][]byte, error) {
	if m.runs == nil {
		return nil, nil
	}
	r := &m.runs.row
	if len(r.parts) == 0 {
		return raws(r.tail[:min(len(r.tail), maxUnseen)]), nil
	}
	part := make([]certificate, 0, partSlots)
	if err := m.back(&r.parts[0], r.known, partSlots, func(c certificate) { part = append(part, c) }); err != nil {
		m.turnOff(fmt.Errorf("%w: %w", errLost, err))
		return nil, m.runs.off
	}
	slices.Reverse(part)
	return raws(part), nil
}

// waits notes since when the head of the closure waits.
func (m *Machine) waits(operation record.UUID) {
	if r := m.runs; r != nil && r.waiting != operation {
		r.waiting, r.since = operation, r.inputs.Now()
	}
}

// waitsForRoom is waits for a write that A's stream has no room for. If B owes an answer
// for so long, the trim goes first.
func (m *Machine) waitsForRoom(s *outstanding) {
	s.full = true
	m.waits(s.request.Wire.Operation)
	if m.runs != nil && m.runs.off == nil && m.runs.row.length() >= maxUnseen {
		m.turnOff(errGivenUp)
	}
}

// denyBehind answers one queued request behind a first run that nobody may go before.
func (m *Machine) denyBehind(ctx context.Context) (Event, bool, error) {
	for lease, r := range m.queued {
		if err := lease.Release(); err != nil {
			return Event{}, true, fmt.Errorf("%s: release denied lease: %w", errPrefix, err)
		}
		delete(m.queued, lease)
		e := Event{Kind: Denied, Operation: r.Wire.Operation, Code: fsapi.Unavailable}
		if err := m.config.Network.Reply(ctx, r.Launch, record.RequestReply{Operation: e.Operation, State: replyDenied, Code: uint16(e.Code)}); err != nil {
			return e, true, fmt.Errorf("%s: deny reply: %w", errPrefix, err)
		}
		return e, true, nil
	}
	return Event{}, false, nil
}

// blocked reports a first run that must finish a decided COMMIT and has no word of B: no
// write, no transaction and no barrier may go before it, and none waits for it.
func (r *runs) blocked() bool {
	return r != nil && r.held != nil && !r.held.ready && r.held.request.First && r.held.request.Decided && r.mayRun() != nil
}

// AnswerOverdue answers what waits longer than HolderWait at the head of the closure, and
// all that is queued behind it, and reports whether there was anything. A write that waits
// for room or for a proof gets BUSY, what is behind it UNAVAILABLE. A successor's first run
// without B's word is taken back, and runs are then off; one with a decided COMMIT stays,
// and so does one that waits for room. After an answer the next head that waits is
// overdue at once, until a grant goes out. The caller asks beside its Steps, also when
// nothing else happens.
func (m *Machine) AnswerOverdue(ctx context.Context) (bool, error) {
	r := m.runs
	if r == nil || m.poisoned {
		return false, nil
	}
	first := r.held != nil && !r.held.ready && r.held.request.First
	write := m.slot != nil && m.slot.phase == planned && m.slot.waited && !m.slot.staged
	if !first && !write || !r.refusing && (r.since.IsZero() || r.inputs.Now().Sub(r.since) < HolderWait) {
		return false, nil
	}
	taken := first && !r.held.request.Decided && errors.Is(r.mayRun(), errPartner)
	if first && !taken && len(m.queued) == 0 && len(r.queued) == 0 {
		return false, nil // it goes on waiting, and nobody is behind it
	}
	r.refusing = true
	var errs []error
	switch {
	case taken:
		m.turnOff(errTaken)
		return true, r.held.refuse() // the writes behind it go on
	case write:
		if m.slot.full && r.off == nil && r.row.length() > 0 {
			m.turnOff(errGivenUp)
		}
		_, err := m.deny(ctx, fsapi.Busy)
		errs = append(errs, err)
	}
	return true, errors.Join(append(errs, m.DenyQueued(ctx, fsapi.Unavailable))...)
}
