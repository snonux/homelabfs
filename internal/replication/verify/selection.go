package verify

import (
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Normal3 enum values (docs/spec/Normal-format.md; record.OriginChoice,
// record.MemoryAcceptance and record.SlotSelection).
const (
	phasePrepared uint8 = 1
	phaseChoice   uint8 = 2
	phaseResult   uint8 = 3

	outcomeNoEffect uint8 = 2
)

// facts are the decoded frames of the one slot a check verifies.
type facts struct {
	lookup    func(record.NormalRef) ([]byte, bool)
	loaded    map[record.NormalRef]record.NormalRecord
	grant     record.NormalGrant
	selection record.SlotSelection
	choice    record.OriginChoice
}

// selection verifies `valid grant + O durable COMMIT/fragment + M retained
// COMMIT_ACCEPT`, or NO_EFFECT from a durable DECLINE, for the exact stage.
// The caller has already checked that the predecessor is the trusted cut.
func (v *Verifier) selection(g logicalview.Stage, e logicalview.Evidence) (*facts, error) {
	f := &facts{lookup: v.lookup(g, e), loaded: map[record.NormalRef]record.NormalRecord{}}
	if e.Selected.Slot != g.Slot || e.Selected.Certificate.Creator != v.authority.Sequencer {
		return f, reject(fsapi.Invalid, "selected certificate not issued for this slot by the sequencer")
	}
	if err := f.decode(e.Selected.Certificate, &f.selection); err != nil {
		return f, err
	}
	s := f.selection
	if s.Slot != g.Slot || !samePredecessor(s.Predecessor, g.Previous) {
		return f, reject(fsapi.Invalid, "selection slot/predecessor differs from stage")
	}
	if err := f.decode(s.Grant, &f.grant); err != nil {
		return f, err
	}
	if err := v.checkGrant(g, s.Grant, f.grant); err != nil {
		return f, err
	}
	if err := v.checkChoice(g, e, f); err != nil {
		return f, err
	}
	if err := checkAcceptances(g, e.Acceptances, s.Acceptance); err != nil {
		return f, err
	}
	if err := v.checkSlot(g, e, f); err != nil {
		return f, err
	}
	if v.ends(g, e) != g.OriginLaunch {
		if err := v.checkEnd(g, e, f); err != nil {
			return f, err
		}
	}
	roots := append([]record.NormalRef{e.Selected.Certificate}, e.Acceptances...)
	if s.Choice.Creator != g.OriginLaunch {
		seal, err := v.checkSuccessor(g, f, s.Choice, s.Acceptance)
		if err != nil {
			return f, err
		}
		roots = append(roots, seal) // no frame of the slot names it
	}
	if g.Previous != nil {
		return f, nil
	}
	// Genesis: the typed closure is one slot, so the full graph check is bounded.
	if len(e.Result) != 0 {
		ref, _ := record.NormalReference(e.Result) // decoded by checkSlot
		roots = append(roots, ref)
	}
	return f, v.verifyGraph(f.lookup, roots, e.Selected)
}

// checkGrant binds the A-issued grant to every stage role.
func (v *Verifier) checkGrant(g logicalview.Stage, ref record.NormalRef, grant record.NormalGrant) error {
	if ref.Creator != v.authority.Sequencer || ref.Kind != record.NormalGrantKind {
		return reject(fsapi.Invalid, "grant not issued by the installed sequencer")
	}
	if grant.Slot != g.Slot || grant.Origin != g.Origin || grant.OriginLaunch != g.OriginLaunch || grant.Recipient != g.Recipient ||
		grant.Operation != g.Claim || !samePredecessor(grant.Predecessor, g.Previous) {
		return reject(fsapi.Invalid, "grant differs from staged slot, origin, recipient or claim")
	}
	return nil
}

// checkChoice requires O's own choice and its durable coverage on O. NO_EFFECT
// is accepted only from DECLINE, and DECLINE never yields effects. A DECLINE of
// a later launch passes here only for checkSuccessor; it never has a COMMIT.
func (v *Verifier) checkChoice(g logicalview.Stage, e logicalview.Evidence, f *facts) error {
	s := f.selection
	if err := f.decode(s.Choice, &f.choice); err != nil {
		return err
	}
	choice := f.choice
	if s.Choice.Creator != g.OriginLaunch && (s.Outcome != outcomeNoEffect || !v.finishes(g, s.Choice)) || s.Choice.Stream != g.Origin || choice.Grant != s.Grant || choice.Slot != g.Slot || choice.Choice != s.Outcome {
		return reject(fsapi.Invalid, "choice not made by the origin for this grant")
	}
	if e.NoEffect != (s.Outcome == outcomeNoEffect) {
		return reject(fsapi.Invalid, "NO_EFFECT requires a selected DECLINE and COMMIT forbids it")
	}
	if !originDurable(g, e.Sources, s.Choice, v.ends(g, e)) {
		return reject(fsapi.Unavailable, "origin choice is not durable on the origin")
	}
	return nil
}

// checkAcceptances rejects any acceptance not made by M, including the origin
// counting its own frames, and requires the selection's COMMIT_ACCEPT.
func checkAcceptances(g logicalview.Stage, refs []record.NormalRef, commitAccept record.NormalRef) error {
	found := false
	for _, ref := range refs {
		if ref.Creator != g.Recipient || ref.Creator.Node == g.Origin.Origin || ref.Kind != record.NormalAcceptanceKind {
			return reject(fsapi.Invalid, "acceptance not retained by the distinct memory recipient")
		}
		found = found || ref == commitAccept
	}
	if !found {
		return reject(fsapi.Unavailable, "missing COMMIT_ACCEPT from the memory recipient")
	}
	return nil
}

// publication rechecks selection, then requires the exact result durable on O
// with M's RESULT_ACCEPT. Mounted domains wait for gap G-08 (view barriers).
func (v *Verifier) publication(g logicalview.Stage, e logicalview.Evidence, domains []logicalview.Domain) error {
	if len(domains) != 0 || len(e.Acks) != 0 {
		return reject(fsapi.Unsupported, "cache-domain barriers are not implemented (G-08); only empty-domain publication")
	}
	if len(e.Result) == 0 {
		return reject(fsapi.Unavailable, "publication without protected result")
	}
	f, err := v.selection(g, e)
	if err != nil {
		return err
	}
	ref, err := record.NormalReference(e.Result)
	if err != nil {
		return reject(fsapi.Invalid, "result bytes do not decode")
	}
	var result record.NormalResult
	if err := f.decode(ref, &result); err != nil {
		return err
	}
	// Who declined in the place of an earlier launch writes the result too.
	choice := f.selection.Choice.Creator
	if ref.Creator != choice && (choice != g.OriginLaunch || !v.finishes(g, ref)) || ref.Stream != g.Origin || result.Selected != e.Selected || result.Grant != f.selection.Grant {
		return reject(fsapi.Invalid, "result not protected by the origin for this selection")
	}
	if !originDurable(g, e.Sources, ref, ref.Creator) {
		return reject(fsapi.Unavailable, "result is not durable on the origin")
	}
	for _, accepted := range e.Acceptances {
		var a record.MemoryAcceptance
		if f.decode(accepted, &a) == nil && a.Phase == phaseResult && a.Target == ref {
			return nil
		}
	}
	return reject(fsapi.Unavailable, "missing RESULT_ACCEPT from the memory recipient")
}

// originDurable requires coverage through ref held by the launch of O that
// wrote it, or by ends. That is the one which wrote the slot's result: if it is
// a successor it goes on in the same journal, so it speaks for all before it.
func originDurable(g logicalview.Stage, sources []record.SourceCoverage, ref record.NormalRef, ends record.Launch) bool {
	for _, s := range sources {
		if s.Stream == g.Origin && (s.Holder == ref.Creator || s.Holder == ends) && s.Last.Stream == s.Stream && s.Last.Sequence == s.Through && s.Through >= ref.Sequence {
			return true
		}
	}
	return false
}

func samePredecessor(a, b *record.SelectedRef) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// lookup prefers caller-owned bytes (result, stage dependencies) over the
// retained store; every frame is hash-checked when it is loaded.
func (v *Verifier) lookup(g logicalview.Stage, e logicalview.Evidence) func(record.NormalRef) ([]byte, bool) {
	owned := map[record.NormalRef][]byte{}
	if ref, err := record.NormalReference(e.Result); err == nil {
		owned[ref] = e.Result
	}
	for _, d := range g.Dependencies {
		owned[d.Ref] = d.Bytes
	}
	return func(ref record.NormalRef) ([]byte, bool) {
		if b, ok := owned[ref]; ok {
			return b, true
		}
		return v.frames.Frame(ref)
	}
}
