package sequencer

import (
	"bytes"
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// TransferClaim is one issued, unresolved grant above the close cut K. It
// mirrors the kind-20 PlacementClaim (Normal-format.md, "Placement kinds
// 20-23"): Grant is the kind-3 frame, Choice the known durable kind-4 choice.
// A nil Choice means unknown, never DECLINE.
type TransferClaim struct {
	Operation record.UUID
	Origin    record.Launch
	Grant     record.NormalRef
	Choice    *record.NormalRef
}

// TransferResult is a slot at or below K whose stable result old A holds but
// whose PUBLISHED it has not handed out. A' answers a same-ID retry with it.
type TransferResult struct {
	Operation record.UUID
	Origin    record.Launch
	Grant     record.NormalRef
	Selected  record.SelectedRef
	Result    record.NormalRef
}

// Transfer is old A's exported RAM view at the close cut K (SN16; phase 3 of
// Preferred-owner.md "One resumable cooperative transition per closure"):
// the committed projection's cut, the issued frontier, the claim table of
// unresolved slots, the result table and the durable origin coverage behind
// K (the manifest's Holders). The projection's content travels as the E6
// transfer image, which the caller captures at Cut; its digest is the
// manifest's Projection. Claims and Results are sorted by Operation, Holders
// in the codec's set order.
type Transfer struct {
	Authority     record.Hash
	Source        record.Launch
	Cut           record.SelectedRef
	IssuedThrough uint64
	Claims        []TransferClaim
	Results       []TransferResult
	Holders       []record.SourceCoverage
	// Runs is set after a run (transfer_mixed.go). Nil, which every daemon has: an
	// ordinary chain, whose image is the E6 manifest.
	Runs *TransferRuns `json:",omitempty"`
}

// ExportTransfer exports A's frozen RAM view for a preferred-owner handoff.
// It changes nothing. The caller must have stopped admission at the named
// frontier first (the SN17 controller's close): the export refuses BUSY while
// any request is queued or dispatched but not yet issued, or any barrier is
// queued or dispatched, since none of those has a slot a claim could carry.
// A poisoned machine and a closure with no selected cut K (kind 20 needs one)
// are refused. After a run (run.go) the export is cut at the last slot of the one
// order, and its image is a mixed checkpoint (transfer_mixed.go). A machine with runs
// that gave out none behind an earlier authority is refused, UNSUPPORTED.
func (m *Machine) ExportTransfer(ctx context.Context) (Transfer, error) {
	if err := m.exportable(ctx); err != nil {
		return Transfer{}, err
	}
	t, err := m.exportCut(ctx)
	if err != nil {
		return Transfer{}, err
	}
	if s := m.slot; s != nil {
		if err := m.exportSlot(&t, s); err != nil {
			return Transfer{}, err
		}
	}
	return t, nil
}

// exportable refuses an export of a Machine that is not at rest, or whose chain no image
// of its own authority can tell.
func (m *Machine) exportable(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.poisoned {
		return ErrPoisoned
	}
	if len(m.queued) != 0 || len(m.barriers) != 0 || m.barrier != nil || m.runs.any() || m.slot != nil && m.slot.phase < granted {
		return reject(fsapi.Busy, "transfer export with queued or unissued work")
	}
	if m.earlierUntold() {
		return reject(fsapi.Unsupported, "transfer export without a run of its own: an earlier authority may have left transactions")
	}
	return nil
}

// exportCut is the export at K, without the outstanding slot: the head of the one order
// after a run, else the visible cut.
func (m *Machine) exportCut(ctx context.Context) (Transfer, error) {
	if m.runs.gave() {
		return m.exportRuns()
	}
	cut, err := m.visibleCut(ctx)
	if err != nil {
		return Transfer{}, err
	}
	return m.transferAt(cut), nil
}

// transferAt is the export at cut without the outstanding slot.
func (m *Machine) transferAt(cut record.SelectedRef) Transfer {
	return Transfer{Authority: m.hash, Source: m.config.Authority.Sequencer, Cut: cut, IssuedThrough: cut.Slot.Serial, Holders: m.coverage()}
}

// visibleCut reads K, the committed visible cut of the view.
func (m *Machine) visibleCut(ctx context.Context) (record.SelectedRef, error) {
	o, err := m.config.View.Begin(ctx)
	if err != nil {
		return record.SelectedRef{}, err
	}
	cut, err := o.Cut()
	if closeErr := o.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return record.SelectedRef{}, err
	}
	if cut == nil {
		return record.SelectedRef{}, reject(fsapi.Unsupported, "transfer export without a selected cut")
	}
	return *cut, nil
}

// exportSlot adds the outstanding slot: a granted or selected slot is the
// one issued grant above K, a finished slot is K with its stable result.
func (m *Machine) exportSlot(t *Transfer, s *outstanding) error {
	serial := s.stage.Slot.Serial
	if s.phase == finished {
		if s.evidence.Selected != t.Cut {
			return reject(fsapi.Invalid, "published slot is not the cut")
		}
		t.Results = []TransferResult{{Operation: s.request.Wire.Operation, Origin: s.request.Launch, Grant: s.grant, Selected: s.evidence.Selected, Result: s.published.Result}}
		return nil
	}
	if serial != t.Cut.Slot.Serial+1 {
		return reject(fsapi.Invalid, "outstanding slot is not the next serial after the visible cut")
	}
	c := TransferClaim{Operation: s.request.Wire.Operation, Origin: s.request.Launch, Grant: s.grant}
	if s.phase == selected {
		choice := s.choice.Choice
		c.Choice = &choice
	}
	t.IssuedThrough, t.Claims = serial, []TransferClaim{c}
	return nil
}

func compareOperation(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) }
