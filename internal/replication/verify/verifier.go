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
// The verifier checks exact creator bytes and their typed graph through
// record.VerifyNormalGraph. It does not authenticate sessions, prove physical
// sync, or prove current RAM retention: source coverage and acceptance
// references are taken as the caller's already authenticated assertions. It is
// not wired into fsservice or the daemon.
package verify

import (
	"context"
	"fmt"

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
// otherwise those phases fail closed with fsapi.Unsupported.
type Config struct {
	Authority record.NormalAuthority
	Frames    Frames
	Delegate  logicalview.Verifier
}

// Verifier checks Candidate, Selection and Publication evidence. It keeps no
// mutable state and is safe for concurrent use if Frames is.
type Verifier struct {
	authority record.NormalAuthority
	hash      record.Hash
	frames    Frames
	delegate  logicalview.Verifier
}

var _ logicalview.Verifier = (*Verifier)(nil)

// New validates the installed authority encoding and returns a verifier.
func New(c Config) (*Verifier, error) {
	if c.Frames == nil {
		return nil, reject(fsapi.Invalid, "missing retained frame store")
	}
	hash, err := record.NormalAuthorityHash(c.Authority)
	if err != nil {
		return nil, fmt.Errorf("replication verify: installed authority: %w", err)
	}
	return &Verifier{authority: c.Authority, hash: hash, frames: c.Frames, delegate: c.Delegate}, nil
}

// Check implements logicalview.Verifier.
func (v *Verifier) Check(ctx context.Context, c logicalview.Check) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch c.Phase {
	case logicalview.Candidate, logicalview.Selection, logicalview.Publication:
	default:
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
	switch c.Phase {
	case logicalview.Candidate:
		if c.Evidence.Digest == (record.Hash{}) {
			return reject(fsapi.Invalid, "candidate without digest")
		}
		return nil
	case logicalview.Selection:
		_, err := v.selection(c.Stage, c.Evidence)
		return err
	default:
		return v.publication(c.Stage, c.Evidence, c.Domains)
	}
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
