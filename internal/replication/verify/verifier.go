// Package verify implements the logicalview.Verifier evidence checks for the
// Candidate, Selection and Publication phases of the all-origin commit
// handshake (docs/spec/Replication-protocol.md "Commit and publication
// handshake"; docs/spec/Logical-views.md).
//
// Selection requires `valid grant + O durable COMMIT/fragment + M retained
// COMMIT_ACCEPT` with O and M distinct, where M=A for a remote origin and M=B
// when O=A. NO_EFFECT is accepted only from a durable DECLINE. Publication
// additionally requires the protected result and its RESULT_ACCEPT, and is
// limited to the empty cache-domain inventory until gap G-08 is decided.
//
// # Trusted cut
//
// Every check is bounded by one slot. The verifier never walks the selection
// chain back to serial 1: it trusts the last verified SelectedRef (the trusted
// cut) and requires the stage's predecessor to be exactly that cut, or it
// refuses with fsapi.Stale. Older frames need not be retained. The trusted
// cut comes from Config.Trusted or Trust, which the caller seeds from the
// logical view's Selected frontier (logicalview.Store.Frontiers), or from the
// verifier itself: a Selection it accepts makes that cut, and the predecessor
// it was built on, the allowed predecessors. A retry on the old predecessor
// (a candidate the logical view failed to install) must present the identical
// selected certificate; a different certificate for that slot is STALE. The
// assumption is the logical
// view's own invariant: it only stages on a selected cut whose evidence was
// already verified. A wrong seed is therefore a caller bug that this package
// cannot detect.
//
// record.VerifyNormalGraph cannot stop at a cut: every SelectedRef in a frame
// must resolve inside the graph, so a slot after serial 1 drags in the whole
// chain. For serial 1 (no predecessor) the verifier runs VerifyNormalGraph on
// the slot's typed closure. For every slot it also checks the one-slot
// sub-graph itself (exact bytes, operation and history binding, fragment,
// prepared, acceptance, selection and result links, and one hop of
// dependencies: every ref named by grant or acceptance Dependencies must
// resolve to hash-checked bytes, and the grant's must be pinned by
// Stage.Dependencies) and the cut edge: grant
// and selection predecessors and every grant cut must equal the trusted cut.
// Cross-slot uniqueness (one grant per slot, operation and claim) stays with
// the sequencer and the logical view's permanent identity ledger.
//
// # Transactions
//
// Config.Transactions adds the TransactionPublished phase (off by default). A
// transaction's slots are one unbroken run from its claim to its COMPLETE, so
// that check too is bounded: record.VerifyTxnCommitted proves the run, and this
// package compares its redo with the view's operations and its barrier with the
// cache-domain inventory. The trusted cut then moves to COMPLETE's cut.
//
// # A slot that a successor finished
//
// Config.Journals admits a slot whose DECLINE or result is of a later launch of
// the origin's node, with A's LifetimeSeal as proof (successor.go). Off by default.
//
// The verifier does not authenticate sessions, prove physical sync, or prove
// current RAM retention: source coverage and acceptance references are taken
// as the caller's already authenticated assertions. Nothing outside tests sets
// Config.Transactions yet.
package verify

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Frames returns retained exact creator bytes for a reference. A missing frame
// is unknown evidence, never proof of absence.
type Frames interface {
	Frame(record.NormalRef) ([]byte, bool)
}

// FrameMap is an in-memory Frames store.
type FrameMap map[record.NormalRef][]byte

// Frame implements Frames.
func (m FrameMap) Frame(ref record.NormalRef) ([]byte, bool) {
	b, ok := m[ref]
	return b, ok
}

// Config binds a verifier to one installed authority and its retained frames.
// Delegate, when set, handles every phase this package does not implement;
// otherwise those phases fail closed with fsapi.Unsupported. Trusted is the
// last verified selected cut (nil: none yet, so only serial 1 is accepted).
type Config struct {
	Authority record.NormalAuthority
	Frames    Frames
	Delegate  logicalview.Verifier
	Trusted   *record.SelectedRef
	// Transactions, when set, checks TransactionPublished here. Nil leaves that
	// phase to Delegate like every other unknown one.
	Transactions *Transactions
	// Journals, when set, lets a later launch of the origin's node finish a slot,
	// if they have A's proof of the succession (checkSuccessor). Nil, as at A's
	// sequencer: only the launch that the grant names writes choice and result.
	Journals Journals
}

// Verifier checks Candidate, Selection and Publication evidence. Its only
// mutable state is the trusted cut; checks are serialized, and it is safe for
// concurrent use if Frames is.
type Verifier struct {
	authority record.NormalAuthority
	hash      record.Hash
	frames    Frames
	delegate  logicalview.Verifier
	txns      *Transactions
	journals  Journals

	mu sync.Mutex
	// trusted is the predecessor a stage may name (nil: genesis). selected,
	// when set, is the cut this verifier accepted on trusted; it is also an
	// allowed predecessor, and the only certificate a retry at its slot may use.
	trusted, selected *record.SelectedRef
	// proved is the last pair for which descends found no effect between, or nil.
	proved *descent

	adopted atomic.Pointer[record.Adoption]
}

// Adopt lets the successor of a restarted origin end the slot that a names. The caller
// has A's seal for it on disk.
func (v *Verifier) Adopt(a *record.Adoption) { v.adopted.Store(a) }

var (
	_ logicalview.Verifier  = (*Verifier)(nil)
	_ logicalview.Descender = (*Verifier)(nil)
)

// New validates the installed authority encoding and returns a verifier.
func New(c Config) (*Verifier, error) {
	if c.Frames == nil {
		return nil, reject(fsapi.Invalid, "missing retained frame store")
	}
	hash, err := record.NormalAuthorityHash(c.Authority)
	if err != nil {
		return nil, fmt.Errorf("replication verify: installed authority: %w", err)
	}
	v := &Verifier{authority: c.Authority, hash: hash, frames: c.Frames, delegate: c.Delegate, journals: c.Journals}
	if c.Transactions != nil {
		if c.Transactions.Frames == nil {
			return nil, reject(fsapi.Invalid, "missing transaction chain")
		}
		txns := *c.Transactions
		v.txns = &txns
	}
	if c.Trusted != nil {
		if err := v.Trust(*c.Trusted); err != nil {
			return nil, err
		}
	}
	return v, nil
}

// Trust replaces the trusted cut, for example with the logical view's Selected
// frontier after Restore. The cut must belong to the installed authority.
func (v *Verifier) Trust(cut record.SelectedRef) error {
	if cut.Slot.Authority != v.hash || cut.Slot.Sequencer != v.authority.Sequencer || cut.Slot.Serial == 0 ||
		cut.Certificate.Kind != record.NormalSelectionKind || cut.Certificate.Creator != v.authority.Sequencer {
		return reject(fsapi.Invalid, "trusted cut not selected under the installed authority")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.trusted, v.selected, v.proved = &cut, nil, nil
	return nil
}

// admit checks the cut edge against the trusted state; v.mu is held. A stage
// on the trusted cut whose slot this verifier already selected may only
// present that same certificate (certificate is nil for Candidate).
func (v *Verifier) admit(g logicalview.Stage, certificate *record.SelectedRef) error {
	if v.selected != nil && samePredecessor(v.selected, g.Previous) || v.provedAbove(g.Previous) {
		return nil
	}
	if !samePredecessor(v.trusted, g.Previous) {
		return reject(fsapi.Stale, "predecessor is not the trusted selected cut")
	}
	if certificate != nil && v.selected != nil && v.selected.Slot == g.Slot && *v.selected != *certificate {
		return reject(fsapi.Stale, "slot already selected with another certificate")
	}
	return nil
}

// advance records an accepted selection; v.mu is held. Its predecessor stays
// allowed so a candidate the logical view failed to install can be retried.
func (v *Verifier) advance(previous *record.SelectedRef, selected record.SelectedRef) {
	if previous != nil {
		p := *previous
		previous = &p
	}
	v.trusted, v.selected = previous, &selected
}

// Check implements logicalview.Verifier.
func (v *Verifier) Check(ctx context.Context, c logicalview.Check) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch c.Phase {
	case logicalview.Candidate, logicalview.Selection, logicalview.Publication:
	default:
		if c.Phase == logicalview.TransactionPublished && v.txns != nil {
			return v.transaction(ctx, c)
		}
		if v.delegate != nil {
			return v.delegate.Check(ctx, c)
		}
		return reject(fsapi.Unsupported, "phase not implemented by evidence verifier")
	}
	if hash, err := record.NormalAuthorityHash(c.Authority); err != nil || hash != v.hash {
		return reject(fsapi.Stale, "check authority differs from installed authority")
	}
	if err := v.candidate(c.Stage); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if c.Phase == logicalview.Candidate {
		if err := v.admit(c.Stage, nil); err != nil {
			return err
		}
		if c.Evidence.Digest == (record.Hash{}) {
			return reject(fsapi.Invalid, "candidate without digest")
		}
		return nil
	}
	if err := v.admit(c.Stage, &c.Evidence.Selected); err != nil {
		return err
	}
	var err error
	switch c.Phase {
	case logicalview.Selection:
		_, err = v.selection(c.Stage, c.Evidence)
	default:
		err = v.publication(c.Stage, c.Evidence, c.Domains)
	}
	if err == nil {
		v.advance(c.Stage.Previous, c.Evidence.Selected)
	}
	return err
}

// memoryRecipient returns M for an origin node: B when O=A, otherwise A.
func (v *Verifier) memoryRecipient(origin record.UUID) record.Launch {
	if origin == v.authority.Sequencer.Node {
		return v.authority.OwnerPartner
	}
	return v.authority.Sequencer
}

// candidate checks the stage's slot, origin and recipient roles against the
// installed authority, and that dependency bytes hash to their references.
func (v *Verifier) candidate(g logicalview.Stage) error {
	a := v.authority
	if g.Slot.Authority != v.hash || g.Slot.Sequencer != a.Sequencer || g.Slot.Serial == 0 {
		return reject(fsapi.Invalid, "slot not reserved by installed sequencer")
	}
	if !v.validPredecessor(g.Slot, g.Previous) {
		return reject(fsapi.Invalid, "predecessor does not immediately precede slot")
	}
	if !v.admittedOrigin(g.Origin) || g.OriginLaunch.Node != g.Origin.Origin || !g.OriginLaunch.Incarnation.Valid() {
		return reject(fsapi.Invalid, "origin stream or launch not admitted")
	}
	m := v.memoryRecipient(g.Origin.Origin)
	if g.Recipient != m || m.Node == g.Origin.Origin {
		return reject(fsapi.Invalid, "recipient is not the distinct memory recipient for this origin")
	}
	for _, d := range g.Dependencies {
		if ref, err := record.NormalReference(d.Bytes); err != nil || ref != d.Ref {
			return reject(fsapi.Invalid, "dependency bytes differ from reference")
		}
	}
	return nil
}

func (v *Verifier) validPredecessor(slot record.OrderedSlot, previous *record.SelectedRef) bool {
	if slot.Serial == 1 {
		return previous == nil
	}
	return previous != nil && previous.Slot.Authority == slot.Authority && previous.Slot.Sequencer == slot.Sequencer &&
		previous.Slot.Serial+1 == slot.Serial && previous.Certificate.Kind == record.NormalSelectionKind &&
		previous.Certificate.Creator == slot.Sequencer
}

func (v *Verifier) admittedOrigin(o record.OriginStream) bool {
	a := v.authority
	if o.Cluster != a.Cluster || !o.Journal.Valid() {
		return false
	}
	admitted := false
	for _, node := range a.Admitted {
		admitted = admitted || node == o.Origin
	}
	for _, volume := range a.Volumes {
		if volume.Volume == o.Volume {
			return admitted && volume.Generation == o.Generation && volume.Configuration == o.Configuration && volume.Epoch == o.Epoch
		}
	}
	return false
}

func reject(code fsapi.Errno, reason string) error {
	return fmt.Errorf("replication verify: %s: %w", reason, code)
}
