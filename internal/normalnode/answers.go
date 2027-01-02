package normalnode

// The answers table of A (task 9d5, slice 6c1; docs/design/Core-client-retirement.md).
// For each published slot it keeps what the slot still has to answer when its
// request, grant, frames and claim are gone from memory: the cut for a reader that
// names it, and PUBLISHED and RESULT_ACCEPT for an origin that missed them. An entry
// has no payload. None is dropped without the word of every origin, as several mutations of one origin can be in
// doubt at once, so no later message shows that an earlier answer arrived; with that word see dropBelow. The memory
// role releases a slot only over its complete entry (client_release.go), and the view
// retires its claim only over one (client_retire.go). After that the frame store forgets the slot too, and what comes
// again is refused, or answered from here if it is the result.

import (
	"context"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// writer is a stream and the launch that writes it. The entries share them.
type writer struct {
	stream  record.OriginStream
	creator record.Launch
}

// position is a place in a writer's stream.
type position struct {
	writer   *writer
	sequence uint64
}

// frameAt is a record.NormalRef that shares its writer.
type frameAt struct {
	position
	hash record.Hash
	kind uint16
}

func (f frameAt) ref() record.NormalRef {
	return record.NormalRef{Stream: f.writer.stream, Sequence: f.sequence, Creator: f.writer.creator, Kind: f.kind, SHA256: f.hash}
}

// answer is one published slot. Until the view published it, and without the client
// path for ever, it has the cut alone (complete is false). Complete, it never changes.
type answer struct {
	slot        *record.OrderedSlot // shared, without the serial
	serial      uint64
	certificate frameAt

	// transaction: the cut is that of a COMMITTED COMPLETE (PublishedLog.Note). It never
	// becomes complete, and no PUBLISHED is ever made of it.
	transaction bool

	complete                bool
	grant, result, accepted frameAt
	// What the bytes of the acceptance need beside the references.
	operation record.UUID
	observed  record.Time
	through   uint64
}

func (a *answer) cut() record.SelectedRef {
	slot := *a.slot
	slot.Serial = a.serial
	return record.SelectedRef{Slot: slot, Certificate: a.certificate.ref()}
}

// published is the PUBLISHED that the Machine sent: it publishes one generation for
// each slot, so the generation is base (Machine.Base) plus the serial and the visible
// cut the selected one.
func (a *answer) published(base uint64) record.Published {
	return record.Published{Grant: a.grant.ref(), Selected: a.cut(), Result: a.result.ref(), Visible: a.cut(), Generation: base + a.serial}
}

// acceptance is A's RESULT_ACCEPT, encoded again. Only the exact first frame ends the
// origin's call, so any other bytes are an error and are not sent. It needs no disk:
// with a read of A's journal one bad sector would keep the origin out for ever.
func (a *answer) acceptance() ([]byte, error) {
	target, to := a.result.ref(), a.accepted.writer
	frame, err := record.EncodeNormal(record.NormalRecord{Stream: to.stream, Sequence: a.accepted.sequence, Operation: a.operation, Creator: to.creator, Observed: a.observed,
		Payload: record.MemoryAcceptance{Grant: a.grant.ref(), Slot: a.cut().Slot, Origin: target.Stream, Recipient: to.creator, Phase: resultPhase,
			Target: target, DurableThrough: a.through, Dependencies: []record.NormalRef{target}}})
	if err != nil {
		return nil, fmt.Errorf("normalnode: the acceptance of slot %d: %w", a.serial, err)
	}
	if ref, err := record.NormalReference(frame); err != nil || ref != a.accepted.ref() {
		return nil, fmt.Errorf("normalnode: the acceptance of slot %d is not the one that A sent (%v): %w", a.serial, err, fsapi.IO)
	}
	return frame, nil
}

// resultPhase is record.MemoryAcceptance's phase of a result.
const resultPhase = 3

// answers is the table. The zero value is empty.
type answers struct {
	mu      sync.Mutex
	serials map[uint64]*answer
	results map[position]*answer // the complete ones, by the origin's result
	newest  uint64
	writers map[writer]*writer
	slots   map[record.OrderedSlot]*record.OrderedSlot

	floor    uint64             // nothing before this slot is here any more, or ever again (dropBelow)
	gone     map[*writer]uint64 // the last result of each writer that went with it
	ordinary bool               // an ordinary write went with it
}

// at shares the writer of ref. The caller holds mu.
func (t *answers) at(ref record.NormalRef) frameAt {
	w := writer{ref.Stream, ref.Creator}
	shared := t.writers[w]
	if shared == nil {
		if t.writers == nil {
			t.writers = map[writer]*writer{}
		}
		shared = &w
		t.writers[w] = shared
	}
	return frameAt{position{shared, ref.Sequence}, ref.SHA256, ref.Kind}
}

// record adds the visible cut at its serial before it is announced or made
// visible. It reports whether this call added it; a conflicting certificate
// at a recorded serial is refused.
func (t *answers) record(visible record.SelectedRef) (bool, error) {
	serial := visible.Slot.Serial
	t.mu.Lock()
	defer t.mu.Unlock()
	if serial < t.floor {
		return false, fmt.Errorf("normalnode: PUBLISHED at serial %d, which every origin said it has: %w", serial, fsapi.Invalid)
	}
	if old := t.serials[serial]; old != nil {
		if old.cut() != visible {
			return false, fmt.Errorf("normalnode: conflicting PUBLISHED at serial %d: %w", serial, fsapi.Invalid)
		}
		return false, nil
	}
	if t.serials == nil {
		t.serials, t.results, t.slots = map[uint64]*answer{}, map[position]*answer{}, map[record.OrderedSlot]*record.OrderedSlot{}
	}
	slot := visible.Slot
	slot.Serial = 0
	if t.slots[slot] == nil {
		t.slots[slot] = &slot
	}
	t.serials[serial] = &answer{slot: t.slots[slot], serial: serial, certificate: t.at(visible.Certificate)}
	t.newest = max(t.newest, serial)
	return true, nil
}

// noteTransaction is record for the cut of a transaction's COMMITTED COMPLETE.
func (t *answers) noteTransaction(cut record.SelectedRef) (bool, error) {
	added, err := t.record(cut)
	if err != nil || !added {
		return added, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.serials[cut.Slot.Serial].transaction = true
	return true, nil
}

// wrote reports that the log has the cut of an ordinary write. A cut of a transaction is
// none: what a transaction did, a recovery proves from the disks (run_recovery.go), so a
// view that showed nothing else is not one whose data a second view would start empty over
// (errGone).
func (t *answers) wrote() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, a := range t.serials {
		if !a.transaction {
			return true
		}
	}
	return t.ordinary
}

// ofTransaction reports that the cut at serial is that of a transaction.
func (t *answers) ofTransaction(serial uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	a := t.serials[serial]
	return a != nil && a.transaction
}

// forget removes a cut that record added and that never became visible.
func (t *answers) forget(visible record.SelectedRef) {
	t.mu.Lock()
	defer t.mu.Unlock()
	serial := visible.Slot.Serial
	if a := t.serials[serial]; a == nil || a.complete || a.cut() != visible {
		return
	}
	delete(t.serials, serial)
	if serial == t.newest {
		t.newest = 0
		for s := range t.serials {
			t.newest = max(t.newest, s)
		}
	}
}

// PublishedAt returns the visible cut A published at serial.
func (t *answers) PublishedAt(serial uint64) (record.SelectedRef, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if a := t.serials[serial]; a != nil {
		return a.cut(), true
	}
	return record.SelectedRef{}, false
}

// Newest returns the cut A published at the highest recorded serial. Serial and cut
// are read under one lock: a failed publication may be forgotten in between.
func (t *answers) Newest() (record.SelectedRef, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if a := t.serials[t.newest]; a != nil {
		return a.cut(), true
	}
	return record.SelectedRef{}, false
}

// finish completes the entry of a slot that the view has just published. accepted is
// the frame of A's acceptance of the result. An entry that would not give these exact
// bytes again stays incomplete: the memory role, which must then keep the slot, answers
// with the first frame, and repeat takes PUBLISHED from the cut (PublishedLog.again).
func (t *answers) finish(e logicalview.Evidence, accepted []byte) error {
	result, err := record.NormalReference(e.Result)
	if err != nil {
		return err
	}
	return t.finishAt(e.Selected.Slot.Serial, result, accepted)
}

// finishAt is finish for the slot serial and the origin's result, by its reference.
func (t *answers) finishAt(serial uint64, result record.NormalRef, accepted []byte) error {
	r, err := record.DecodeNormal(accepted)
	if err != nil {
		return err
	}
	ref, err := record.NormalReference(accepted)
	if err != nil {
		return err
	}
	p, ok := r.Payload.(record.MemoryAcceptance)
	if !ok || p.Target != result {
		return fmt.Errorf("normalnode: not the acceptance of the published result: %w", fsapi.Invalid)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	old := t.serials[serial]
	if old == nil || old.complete {
		return nil
	}
	a := *old
	a.complete, a.operation, a.observed, a.through = true, r.Operation, r.Observed, p.DurableThrough
	a.grant, a.result, a.accepted = t.at(p.Grant), t.at(p.Target), t.at(ref)
	if _, err := a.acceptance(); err != nil {
		return err
	}
	t.serials[a.serial], t.results[a.result.position] = &a, &a
	return nil
}

// complete returns the whole answer of serial, or nil.
func (t *answers) complete(serial uint64) *answer {
	t.mu.Lock()
	defer t.mu.Unlock()
	if a := t.serials[serial]; a != nil && a.complete {
		return a
	}
	return nil
}

// dropBelow forgets what it has of each slot before floor, but for the newest, and returns how many entries are left. The
// caller vouches for three things (CatchUp.dropAnswers): every origin, A's own too, said that it awaits no answer for a slot before floor;
// the view retired the claims there; and the memory role holds none of those slots.
func (t *answers) dropBelow(floor uint64) (left int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for serial, a := range t.serials {
		if serial >= floor || serial == t.newest {
			continue
		}
		delete(t.serials, serial)
		t.ordinary = t.ordinary || !a.transaction
		if !a.complete {
			continue
		}
		delete(t.results, a.result.position)
		if t.gone == nil {
			t.gone = map[*writer]uint64{}
		}
		t.gone[a.result.writer] = max(t.gone[a.result.writer], a.result.sequence)
	}
	t.floor = max(t.floor, floor)
	return len(t.serials)
}

// over reports whether slot is one that dropBelow took: each origin has its answer.
func (t *answers) over(slot record.OrderedSlot) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	serial := slot.Serial
	slot.Serial = 0
	return serial < t.floor && t.serials[serial] == nil && t.slots[slot] != nil
}

// PublishedBelow is dropBelow's floor: a reader that names a cut before it names one that the view is beyond.
func (t *answers) PublishedBelow() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.floor
}

// has reports whether ref is a result whose origin said that it has the answer. It came late, and there is nothing to say.
// An origin has its slots one behind the other, so each result up to the last one that went is of such a slot, or still here.
func (t *answers) has(ref record.NormalRef) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	w := t.writers[writer{ref.Stream, ref.Creator}]
	return w != nil && ref.Kind == record.NormalResultKind && t.results[position{w, ref.Sequence}] == nil && ref.Sequence <= t.gone[w]
}

// resultAt returns the answer of the published slot whose result ref is, or nil. The
// same position with other bytes is a conflict.
func (t *answers) resultAt(ref record.NormalRef) (*answer, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	w := t.writers[writer{ref.Stream, ref.Creator}]
	if w == nil {
		return nil, nil
	}
	a := t.results[position{w, ref.Sequence}]
	if a != nil && a.result.ref() != ref {
		return nil, fmt.Errorf("normalnode: another frame at the position of the result of slot %d: %w", a.serial, fsapi.Invalid)
	}
	return a, nil
}

// repeated looks at an origin frame before anything of it is kept. It reports whether
// the frame is the result of a published slot, byte for byte: that one is not kept
// again, and its DURABLE gets the answers. Any other frame for a published slot is
// refused, unless A still holds it and answers from memory.
func (c *closure) repeated(ref record.NormalRef, frame []byte) (bool, error) {
	if a, err := c.published.resultAt(ref); a != nil || err != nil {
		return a != nil, err
	}
	if c.published.has(ref) {
		return true, nil
	}
	if _, held := c.frames.Frame(ref); held {
		return false, nil
	}
	slot, err := originSlot(frame)
	if err != nil {
		return false, err
	}
	if a := c.published.complete(slot.Serial); a != nil && a.cut().Slot == slot || c.published.over(slot) {
		return false, fmt.Errorf("normalnode: a new frame of kind %d for the published slot %d: %w", ref.Kind, slot.Serial, fsapi.Stale)
	}
	return false, nil
}

// originSlot returns the slot that an origin's fragment, choice or result names.
func originSlot(frame []byte) (record.OrderedSlot, error) {
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return record.OrderedSlot{}, err
	}
	if p, ok := r.Payload.(record.NormalResult); ok {
		return p.Selected.Slot, nil
	}
	slot, named, err := slotOf(r.Payload)
	if err == nil && !named {
		err = fmt.Errorf("normalnode: %T names no slot: %w", r.Payload, fsapi.Invalid)
	}
	return slot, err
}

// answerAgain sends PUBLISHED and RESULT_ACCEPT of a published slot once more, in
// the order of the first time. Without the exact acceptance it sends neither.
func (c *closure) answerAgain(ctx context.Context, to record.Launch, a *answer) error {
	accepted, err := a.acceptance()
	if err != nil {
		return err
	}
	leave, err := c.serial.hold(ctx, func(ctx context.Context) error {
		return c.published.next.Published(ctx, to, a.published(c.published.generations()))
	})
	defer leave()
	if err != nil {
		return err
	}
	return c.carrier.Data(ctx, to, accepted)
}
