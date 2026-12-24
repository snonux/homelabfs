package memory

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Release retires a RESULT-accepted obligation on verified equivalent durable
// coverage: an authenticated SourceCoverage of O's stream, held by an admitted
// node other than O, through at least the retained result frame.
//
// The verifier runs without the lock: it may read a disk, and M's steps for the
// other slots go on meanwhile. A holding never changes after its result, so what was
// verified is still true if the same holding is there afterwards.
func (r *Recipient) Release(grant record.NormalRef, c record.SourceCoverage) error {
	h, err := r.settled(grant)
	if err != nil {
		return err
	}
	if err := r.checkCoverage(h, c); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if now, err := r.lookup(grant); err != nil {
		return err // released or transferred meanwhile
	} else if now != h {
		return ErrState
	}
	evidence := fmt.Sprintf("coverage:%s:%d", hex.EncodeToString(c.Holder.Node[:]), c.Through)
	if err := r.retire(h, evidence); err != nil {
		return err
	}
	delete(r.held, grant)
	return nil
}

// settled returns the holding of grant once its result is accepted.
func (r *Recipient) settled(grant record.NormalRef) (*holding, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, err := r.lookup(grant)
	if err == nil && h.phase != ResultAccepted {
		err = ErrState
	}
	return h, err
}

// Settled names an obligation that has its result, and O's result frame.
type Settled struct {
	Grant  record.NormalRef
	Slot   record.OrderedSlot
	Result record.NormalRef
}

// Settled lists the obligations that Release may be asked for, by slot.
func (r *Recipient) Settled() []Settled {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Settled
	for ref, h := range r.held {
		if h.phase == ResultAccepted {
			out = append(out, Settled{Grant: ref, Slot: h.grant.Slot, Result: h.resultRef})
		}
	}
	slices.SortFunc(out, func(a, b Settled) int { return cmp.Compare(a.Slot.Serial, b.Slot.Serial) })
	return out
}

// checkCoverage needs a settled holding; r.mu is not held.
func (r *Recipient) checkCoverage(h *holding, c record.SourceCoverage) error {
	g := h.grant
	tail := c.Last.Stream == c.Stream && c.Last.Sequence == c.Through && (c.Through > h.resultRef.Sequence || c.Last == h.resultRef)
	if c.Stream != g.Origin || !tail || c.Through < h.resultRef.Sequence || c.Holder.Node == g.OriginLaunch.Node || !slices.Contains(r.cfg.Authority.Admitted, c.Holder.Node) {
		return fmt.Errorf("%w: coverage does not span the retained frames on another holder", ErrCoverage)
	}
	if r.cfg.Coverage == nil {
		return fmt.Errorf("%w: no coverage verifier configured", ErrCoverage)
	}
	frames := append([]record.NormalRef{h.fragmentRef, h.choiceRef, h.resultRef}, g.Dependencies...)
	if err := r.cfg.Coverage.VerifyCoverage(Coverage{Grant: h.grantRef, Slot: g.Slot, Source: c, Frames: frames}); err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	return nil
}

// Transfer retires an obligation in any phase after a protected handoff to
// another admitted node that is neither this M nor the origin. Later phases
// for the grant, and any other grant for an unresolved transferred slot, are
// then refused here with ErrTransferred. After a pending-slot handoff M
// becomes quiescent for the authority: it never learns that slot's selection,
// so it accepts no successor grant or barrier under this authority.
func (r *Recipient) Transfer(grant record.NormalRef, to record.Launch, evidence []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, err := r.lookup(grant)
	if err != nil {
		return err
	}
	if to.Node == r.cfg.Self.Node || to.Node == h.grant.OriginLaunch.Node || !slices.Contains(r.cfg.Authority.Admitted, to.Node) {
		return fmt.Errorf("%w: target is not a distinct admitted holder", ErrTransfer)
	}
	if r.cfg.Transfer == nil {
		return fmt.Errorf("%w: no transfer verifier configured", ErrTransfer)
	}
	t := Transfer{Grant: grant, Slot: h.grant.Slot, Phase: h.phase, From: r.cfg.Self, To: to, Evidence: slices.Clone(evidence)}
	for _, a := range h.accepted {
		t.Acceptances = append(t.Acceptances, a.Ref)
	}
	if err := r.cfg.Transfer.VerifyTransfer(t); err != nil {
		return fmt.Errorf("%w: %w", ErrTransfer, err)
	}
	if err := r.retire(h, "transfer:"+hex.EncodeToString(to.Node[:])+hex.EncodeToString(to.Incarnation[:])); err != nil {
		return err
	}
	delete(r.held, grant)
	r.transferred[grant] = to
	if r.pending == h {
		// The slot stays reserved for its handed-off grant: M never learns its
		// selection, so neither a rival grant nor a successor is accepted.
		slot := h.grant.Slot
		r.pending, r.handedOff = nil, &slot
	}
	return nil
}

// unemit releases a lease accepted for a receipt that was never emitted:
// no peer can hold that acceptance, so no retention obligation exists.
func (r *Recipient) unemit(lease *admission.Lease, key string) error {
	evidence := "unemitted:" + key
	r.gate.permit(key, evidence)
	defer r.gate.revoke(key)
	return lease.ReleaseAccepted(evidence)
}

// retire releases every accepted lease through the gate. On failure the
// unreleased leases stay with the holding, which remains retained.
func (r *Recipient) retire(h *holding, evidence string) error {
	for len(h.leases) > 0 {
		lease := h.leases[0]
		key := obligation(h.grantRef, Phase(len(h.accepted)-len(h.leases)+1))
		r.gate.permit(key, evidence)
		err := lease.ReleaseAccepted(evidence)
		r.gate.revoke(key)
		if err != nil {
			return err
		}
		h.leases = h.leases[1:]
	}
	return nil
}

// gate is the admission Policy of M's private Memory budget. It authorizes
// only a release the Recipient itself permitted after verifying coverage or
// transfer, or for a receipt it never emitted, so no other caller of the lease
// can release an obligation.
type gate struct {
	mu      sync.Mutex
	permits map[string]string
}

var errNotPermitted = errors.New("memory: release not permitted by verified coverage or transfer")

func (g *gate) Authorize(a admission.Authorization) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if a.Action != admission.ReleaseResources || g.permits[a.Source.Obligation] != a.Evidence || a.Evidence == "" {
		return errNotPermitted
	}
	return nil
}

func (g *gate) permit(key, evidence string) {
	g.mu.Lock()
	g.permits[key] = evidence
	g.mu.Unlock()
}

func (g *gate) revoke(key string) {
	g.mu.Lock()
	delete(g.permits, key)
	g.mu.Unlock()
}

// PlacementAcceptanceKind is the normal3 record kind of PlacementAcceptance
// (Normal-format.md, "Placement kinds 20-23"). Its codec is not implemented
// yet; an AcceptanceSource decodes the frame.
const PlacementAcceptanceKind uint16 = 21

// PlacementAcceptance roles (kind 21 Role).
const (
	RoleSequencer uint8 = 1 // A'
	RolePartner   uint8 = 2 // B'
)

// PlacementObligation is one kind-20 manifest obligation: a MemoryAcceptance
// (kind 5) that moves from its current holder From to its new holder To.
type PlacementObligation struct {
	Acceptance record.NormalRef
	From, To   record.Launch
}

// OwnedAcceptance is the decoded kind-21 PlacementAcceptance frame a new
// holder appended once it verified everything it owns. Frame is the exact
// frame's ref; its SHA256 is the hash of the evidence bytes.
type OwnedAcceptance struct {
	Frame    record.NormalRef
	Attempt  record.UUID
	Manifest record.Hash
	Role     uint8
	Accepted []record.NormalRef
}

// AcceptanceSource decodes the exact kind-21 frame bytes old A fetched from
// the new holder, and reports that holder's authenticated durable frontier
// (its NormalFrontier Durable) for a stream. A reply or socket send is never
// a durable frontier.
type AcceptanceSource interface {
	Owned(evidence []byte) (OwnedAcceptance, error)
	Durable(holder record.Launch, stream record.OriginStream) (uint64, error)
}

// PlacementVerifier is the SN16 protected-transfer verifier of a preferred-
// owner handoff (Preferred-owner.md, "Transfer messages"). It accepts a
// Transfer only after owned acceptance: the evidence is the exact kind-21
// frame of the target, created by the target in the manifest's role, bound
// to this attempt and manifest, listing exactly the manifest obligations
// whose To is the target, and durable at the target (its sequence at or below
// the target's Durable frontier for that stream). Every acceptance M holds
// for the grant must be a manifest obligation from M to the target.
//
// Fields are the facts of the verified kind-20 manifest; the caller (SN17)
// fills them after VerifyPlacementManifest-equivalent checks, which this type
// does not repeat.
type PlacementVerifier struct {
	Attempt            record.UUID
	Manifest           record.Hash // SHA-256 of the kind-20 payload
	Sequencer, Partner record.Launch
	Obligations        []PlacementObligation
	Source             AcceptanceSource
}

// VerifyTransfer implements TransferVerifier.
func (p *PlacementVerifier) VerifyTransfer(t Transfer) error {
	role, err := p.role(t.To)
	if err != nil {
		return err
	}
	owed := p.owedTo(t.To)
	if len(t.Acceptances) == 0 {
		return errors.New("no acceptance to transfer")
	}
	for _, a := range t.Acceptances {
		if !slices.ContainsFunc(p.Obligations, func(o PlacementObligation) bool { return o.Acceptance == a && o.From == t.From && o.To == t.To }) {
			return fmt.Errorf("acceptance %s:%d is not a manifest obligation from %x to %x", hex.EncodeToString(a.Stream.Origin[:]), a.Sequence, t.From.Node, t.To.Node)
		}
	}
	if p.Source == nil {
		return errors.New("no acceptance source configured")
	}
	o, err := p.Source.Owned(t.Evidence)
	if err != nil {
		return fmt.Errorf("owned acceptance: %w", err)
	}
	if err := p.checkOwned(o, t, role, owed); err != nil {
		return err
	}
	durable, err := p.Source.Durable(t.To, o.Frame.Stream)
	if err != nil {
		return fmt.Errorf("holder durable frontier: %w", err)
	}
	if o.Frame.Sequence > durable {
		return fmt.Errorf("owned acceptance at %d is above the holder's durable %d", o.Frame.Sequence, durable)
	}
	return nil
}

func (p *PlacementVerifier) role(to record.Launch) (uint8, error) {
	switch {
	case to == p.Sequencer && to != p.Partner:
		return RoleSequencer, nil
	case to == p.Partner && to != p.Sequencer:
		return RolePartner, nil
	}
	return 0, errors.New("target is neither the manifest's A' nor its B'")
}

// owedTo returns the manifest obligations whose new holder is to, sorted.
func (p *PlacementVerifier) owedTo(to record.Launch) []record.NormalRef {
	var out []record.NormalRef
	for _, o := range p.Obligations {
		if o.To == to {
			out = append(out, o.Acceptance)
		}
	}
	slices.SortFunc(out, compareRef)
	return out
}

func (p *PlacementVerifier) checkOwned(o OwnedAcceptance, t Transfer, role uint8, owed []record.NormalRef) error {
	if o.Frame.Kind != PlacementAcceptanceKind || o.Frame.Creator != t.To || o.Frame.Stream.Origin != t.To.Node || sha256.Sum256(t.Evidence) != o.Frame.SHA256 {
		return errors.New("evidence is not a kind-21 frame created by the target")
	}
	if o.Attempt != p.Attempt || o.Manifest != p.Manifest || o.Role != role {
		return errors.New("owned acceptance is bound to another attempt, manifest or role")
	}
	accepted := slices.Clone(o.Accepted)
	slices.SortFunc(accepted, compareRef)
	if !slices.Equal(accepted, owed) {
		return errors.New("owned acceptance does not list exactly the manifest obligations of its holder")
	}
	return nil
}

func compareRef(a, b record.NormalRef) int {
	return cmp.Or(bytes.Compare(a.SHA256[:], b.SHA256[:]), cmp.Compare(a.Sequence, b.Sequence), bytes.Compare(a.Stream.Origin[:], b.Stream.Origin[:]))
}
