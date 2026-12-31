package sequencer

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// BarrierScope names the syscall a BARRIER serves. Every scope is served by
// the conservative closure-wide cut (Durability.md: "A conservative initial
// implementation can use a per-volume sync barrier"), so the scope does not
// change what is captured; it is kept for the reply and later refinement.
type BarrierScope uint8

const (
	FileSync      BarrierScope = iota + 1 // fsync(file), O_SYNC
	DataSync                              // fdatasync(file), O_DSYNC
	DirectorySync                         // fsync(directory)
	VolumeSync                            // conservative volume barrier
)

// BarrierRequest is one BARRIER submission O -> A. The carrier decodes
// record.BarrierRequest and authenticates its sender as Launch.
// Operation shares the identity space of
// mutating requests.
type BarrierRequest struct {
	Operation record.UUID
	Origin    record.OriginStream
	Launch    record.Launch
	Scope     BarrierScope
}

// Retained is M's attestation that it owns a copy of O's barrier frame.
// normal3 has no MemoryAcceptance phase for a barrier (an acceptance names a
// grant), so this is a session fact the caller authenticated, not a frame.
type Retained struct {
	Barrier        record.NormalRef
	Recipient      record.Launch
	DurableThrough uint64
}

// BarrierProof is O's synced NormalBarrier frame, O's durable assertion and
// M's retention for the outstanding barrier.
type BarrierProof struct {
	Operation record.UUID
	Frame     []byte
	Durable   record.Durable
	Retained  Retained
}

// BarrierDone answers BARRIER. Barrier and Cuts name the attested frame and
// the captured all-origin cut. Empty means nothing was selected before the
// barrier, so it was satisfied without a frame. A nonzero Code refuses it:
// no frame, not Empty, and O must surface it to fsync as an error
// (origin.HandleBarrierDone with the code).
type BarrierDone struct {
	Operation record.UUID
	Barrier   record.NormalRef
	Cuts      []record.NormalCut
	Empty     bool
	Code      fsapi.Errno
}

// BarrierNetwork carries barrier messages. A Network that does not also
// implement it leaves barriers unsupported. A send error changes no state.
type BarrierNetwork interface {
	Barrier(ctx context.Context, to record.Launch, operation record.UUID, b record.NormalBarrier) error
	BarrierDone(ctx context.Context, to record.Launch, d BarrierDone) error
}

// barrier is the outstanding BARRIER. It holds the closure's serial lease
// like a grant: no grant is issued until DONE was handed to the network.
type barrier struct {
	request  BarrierRequest
	lease    *admission.Lease
	body     record.NormalBarrier
	slot     record.OrderedSlot
	captured bool
	done     *BarrierDone
}

// SubmitBarrier queues a BARRIER in the same fair queue as grants. It is
// dispatched only when no slot is outstanding, so it orders after every
// earlier grant of every origin.
func (m *Machine) SubmitBarrier(r BarrierRequest) error {
	if m.abandoned {
		return ErrPoisoned // as in Submit
	}
	if _, ok := m.config.Network.(BarrierNetwork); !ok {
		return reject(fsapi.Unsupported, "network carries no barriers")
	}
	if !r.Operation.Valid() || r.Launch.Node != r.Origin.Origin || !r.Launch.Incarnation.Valid() {
		return reject(fsapi.Invalid, "barrier without operation or origin launch")
	}
	if !slices.Contains(m.config.Authority.Admitted, r.Launch.Node) {
		return reject(fsapi.Permission, "origin not admitted")
	}
	if m.runs.blocked() {
		return errPartner
	}
	if m.stuck() {
		return errLost
	}
	if m.inUse(r.Operation) {
		return reject(fsapi.Exists, "operation already submitted")
	}
	lease, err := m.config.Budget.Enqueue(admission.Request{Peer: hex.EncodeToString(r.Launch.Node[:]), Volume: hex.EncodeToString(r.Origin.Volume[:]),
		Closure: m.config.Closure, Class: admission.Live, Cost: m.config.Cost, Mutating: true})
	if err != nil {
		return fmt.Errorf("%s: admission: %w", errPrefix, err)
	}
	if m.barriers == nil {
		m.barriers = map[*admission.Lease]BarrierRequest{}
	}
	m.barriers[lease] = r
	return nil
}

// CancelBarrier withdraws a queued barrier of its own origin. An issued
// barrier is not withdrawn: like a grant it holds the closure until its
// evidence arrives, or until its origin gives it up (EndBarrier).
func (m *Machine) CancelBarrier(origin record.OriginStream, operation record.UUID) bool {
	for lease, r := range m.barriers {
		if r.Operation == operation && r.Origin == origin && lease.Release() == nil {
			delete(m.barriers, lease)
			return true
		}
	}
	return false
}

// inUse reports whether operation is queued or outstanding as a request or
// barrier.
func (m *Machine) inUse(operation record.UUID) bool {
	if m.find(operation) != nil || m.slot != nil && m.slot.request.Wire.Operation == operation || m.barrier != nil && m.barrier.request.Operation == operation || m.runs.inUse(operation) {
		return true
	}
	for _, r := range m.barriers {
		if r.Operation == operation {
			return true
		}
	}
	return false
}

// issueBarrier captures the visible selected cut, or after a run the head above
// it (run.go), which with no slot outstanding is the queue cut, and the recorded
// durable coverage of the origin streams that produced it (see cover), then sends
// the NormalBarrier body to O. A failed capture keeps the dispatched barrier
// uncaptured for the next Step.
func (m *Machine) issueBarrier(ctx context.Context) (Event, error) {
	b := m.barrier
	r := b.request
	o, err := m.config.View.Begin(ctx)
	if err != nil {
		return Event{}, fmt.Errorf("%s: barrier cut: %w", errPrefix, err)
	}
	cut, err := o.Cut()
	if closeErr := o.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return Event{}, fmt.Errorf("%s: barrier cut: %w", errPrefix, err)
	}
	if cut = m.previous(cut); cut == nil {
		return m.finishBarrier(ctx, BarrierDone{Operation: r.Operation, Empty: true})
	}
	body := record.NormalBarrier{Authority: m.config.Authority, Origin: r.Origin, Recipient: m.recipient(r.Launch.Node), Sources: m.coverage()}
	for _, v := range m.config.Authority.Volumes {
		body.Cuts = append(body.Cuts, record.NormalCut{Volume: v.Volume, Selected: *cut})
	}
	// Probe-encode as O will: a body O cannot write is refused at once.
	if _, err := record.EncodeNormal(record.NormalRecord{Stream: r.Origin, Sequence: 1, Operation: r.Operation, Creator: r.Launch, Payload: body}); err != nil {
		return m.finishBarrier(ctx, BarrierDone{Operation: r.Operation, Code: fsapi.Invalid})
	}
	b.body, b.slot, b.captured = body, cut.Slot, true
	event := Event{Kind: BarrierIssued, Operation: r.Operation, Slot: cut.Slot}
	if err := m.config.Network.(BarrierNetwork).Barrier(ctx, r.Launch, r.Operation, body); err != nil {
		return event, fmt.Errorf("%s: send barrier: %w", errPrefix, err)
	}
	return event, nil
}

// finishBarrier answers a barrier that needs no frame.
func (m *Machine) finishBarrier(ctx context.Context, d BarrierDone) (Event, error) {
	m.barrier.done, m.barrier.captured = &d, true
	event := Event{Kind: BarrierCompleted, Operation: d.Operation, Code: d.Code}
	return event, m.announceBarrier(ctx)
}

// CompleteBarrier attests the outstanding barrier: O's frame must be exactly
// the captured body in O's own stream, durable on O, and retained by the
// grant-designated distinct M. A then retains the frame, sends DONE and only
// then reopens the closure. Failed evidence keeps the barrier outstanding.
func (m *Machine) CompleteBarrier(ctx context.Context, p BarrierProof) error {
	b := m.barrier
	if b == nil || b.request.Operation != p.Operation {
		return reject(fsapi.Stale, "no such outstanding barrier")
	}
	if b.done != nil {
		if b.done.Barrier.Kind != 0 && bytes.Equal(p.Frame, m.barrierFrame(b.done.Barrier)) {
			return m.announceBarrier(ctx)
		}
		return reject(fsapi.Stale, "barrier already attested")
	}
	ref, err := m.checkBarrierFrame(b, p.Frame)
	if err != nil {
		return err
	}
	d, r := p.Durable, p.Retained
	if d.Stream != b.request.Origin || d.Last.Stream != d.Stream || d.Last.Sequence != d.Through || d.Through < ref.Sequence || d.Through == ref.Sequence && d.Last != ref {
		return reject(fsapi.Unavailable, "barrier not durable on its origin")
	}
	if r.Barrier != ref || r.Recipient != b.body.Recipient || r.DurableThrough < ref.Sequence {
		return reject(fsapi.Unavailable, "barrier not retained by its memory recipient")
	}
	if err := m.config.Frames.Retain(ref, p.Frame); err != nil {
		return fmt.Errorf("%s: retain barrier: %w", errPrefix, err)
	}
	m.cover([]record.SourceCoverage{{Stream: d.Stream, Holder: b.request.Launch, Through: d.Through, Last: d.Last}})
	b.done = &BarrierDone{Operation: p.Operation, Barrier: ref, Cuts: slices.Clone(b.body.Cuts)}
	return m.announceBarrier(ctx)
}

// CheckBarrierFrame verifies the outstanding cut before M retains bytes.
// CompleteBarrier checks again with the durable assertion and M's receipt.
func (m *Machine) CheckBarrierFrame(operation record.UUID, raw []byte) error {
	b := m.barrier
	if b == nil || !b.captured || b.done != nil || b.request.Operation != operation {
		return reject(fsapi.Stale, "no such captured barrier")
	}
	_, err := m.checkBarrierFrame(b, raw)
	return err
}

// checkBarrierFrame requires raw to be the captured body as written by O.
// Re-encoding O's header with the captured body must give the same bytes.
func (m *Machine) checkBarrierFrame(b *barrier, raw []byte) (record.NormalRef, error) {
	ref, err := record.NormalReference(raw)
	if err != nil {
		return ref, reject(fsapi.Invalid, "barrier frame does not decode")
	}
	rec, err := record.DecodeNormal(raw)
	if err != nil || rec.Creator != b.request.Launch || rec.Stream != b.request.Origin || rec.Operation != b.request.Operation {
		return ref, reject(fsapi.Invalid, "barrier frame not written by its origin")
	}
	rec.Payload = b.body
	want, err := record.EncodeNormal(rec)
	if err != nil || !bytes.Equal(want, raw) {
		return ref, reject(fsapi.Invalid, "barrier frame differs from the captured cut")
	}
	return ref, nil
}

func (m *Machine) barrierFrame(ref record.NormalRef) []byte {
	raw, _ := m.config.Frames.Frame(ref)
	return raw
}

// announceBarrier sends DONE and then releases the closure's serial lease.
func (m *Machine) announceBarrier(ctx context.Context) error {
	b := m.barrier
	if err := m.config.Network.(BarrierNetwork).BarrierDone(ctx, b.request.Launch, *b.done); err != nil {
		return fmt.Errorf("%s: send barrier done: %w", errPrefix, err)
	}
	if err := b.lease.Release(); err != nil {
		return fmt.Errorf("%s: release barrier lease: %w", errPrefix, err)
	}
	m.barrier = nil
	return nil
}

// resendBarrier repeats the outstanding barrier body or its DONE.
func (m *Machine) resendBarrier(ctx context.Context) error {
	b := m.barrier
	if b.done != nil {
		return m.announceBarrier(ctx)
	}
	if !b.captured {
		return nil
	}
	return m.config.Network.(BarrierNetwork).Barrier(ctx, b.request.Launch, b.request.Operation, b.body)
}

// stepBarrier dispatches a queued barrier or reports the outstanding one as
// the closure's hold. It returns false when no barrier is involved.
func (m *Machine) stepBarrier(ctx context.Context, lease *admission.Lease) (Event, bool, error) {
	if lease != nil {
		r, ok := m.barriers[lease]
		if !ok {
			return Event{}, false, nil
		}
		delete(m.barriers, lease)
		m.barrier = &barrier{request: r, lease: lease}
	}
	b := m.barrier
	if b == nil {
		return Event{}, false, nil
	}
	if !b.captured {
		e, err := m.issueBarrier(ctx)
		return e, true, err
	}
	return Event{Kind: Waiting, Operation: b.request.Operation, Slot: b.slot}, true, nil
}

// cover records verified durable coverage of the origin streams behind the
// published cut, keeping the longest prefix per stream. Every barrier lists
// them, so it covers all origins, not only the caller's stream.
//
// Coverage comes only from slots this Machine published (Protect) and
// barriers it attested. That is complete when the Machine starts at genesis,
// as every pre-zq3 Machine does. A Machine started over existing selected
// history has no coverage for it: its barriers then list only later streams,
// or are refused INVALID when nothing is recorded (Sources needs one entry).
// Restart recovery (R19) seeds it from recovered history with SeedCoverage.
func (m *Machine) cover(sources []record.SourceCoverage) {
	if m.covered == nil {
		m.covered = map[record.OriginStream]record.SourceCoverage{}
	}
	for _, s := range sources {
		if old, ok := m.covered[s.Stream]; !ok || s.Through > old.Through {
			s.Dependencies = slices.Clone(s.Dependencies)
			m.covered[s.Stream] = s
		}
	}
}

// coverage returns the recorded coverage in the codec's set order.
func (m *Machine) coverage() []record.SourceCoverage {
	out := make([]record.SourceCoverage, 0, len(m.covered))
	for _, s := range m.covered {
		s.Dependencies = slices.Clone(s.Dependencies)
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b record.SourceCoverage) int {
		return cmp.Or(compareStream(a.Stream, b.Stream), bytes.Compare(a.Holder.Node[:], b.Holder.Node[:]), bytes.Compare(a.Holder.Incarnation[:], b.Holder.Incarnation[:]))
	})
	return out
}

// compareStream orders streams field by field like their fixed-width wire
// encoding.
func compareStream(a, b record.OriginStream) int {
	return cmp.Or(bytes.Compare(a.Cluster[:], b.Cluster[:]), bytes.Compare(a.Volume[:], b.Volume[:]), bytes.Compare(a.Generation[:], b.Generation[:]),
		bytes.Compare(a.Configuration[:], b.Configuration[:]), cmp.Compare(a.Epoch, b.Epoch), bytes.Compare(a.Origin[:], b.Origin[:]), bytes.Compare(a.Journal[:], b.Journal[:]))
}
