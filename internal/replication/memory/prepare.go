package memory

import (
	"bytes"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Prepare is GRANTED/STAGED as M receives it: O's complete OriginFragment
// frame (which encloses A's exact grant frame) and the creator bytes of every
// grant dependency. Each dependency must be named by the grant.
type Prepare struct {
	Fragment     []byte
	Dependencies [][]byte
}

// Prepare verifies authority, role, predecessor/slot reservation, intent/redo
// (by the normal3 codec) and complete dependencies, reserves credits, owns
// copies and returns PREPARED_ACCEPT. A repeated identical submission returns
// the original receipt; nothing is charged twice.
func (r *Recipient) Prepare(in Prepare) (Acceptance, error) {
	h, err := parseGrant(in.Fragment)
	if err != nil {
		return Acceptance{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.transferred[h.grantRef]; ok {
		return Acceptance{}, ErrTransferred
	}
	if old := r.held[h.grantRef]; old != nil {
		if !bytes.Equal(old.fragment, in.Fragment) {
			if !r.restage(old, h, in.Fragment) {
				return Acceptance{}, ErrConflict
			}
		}
		return Acceptance{old.accepted[0].Ref, bytes.Clone(old.accepted[0].Frame)}, nil
	}
	if !r.adopted.Stages(h.grant.Slot, h.grant.OriginLaunch, h.fragmentRef.Creator) {
		return Acceptance{}, fmt.Errorf("%w: fragment of another launch", ErrInvalid)
	}
	if err := r.checkAuthority(h); err != nil {
		return Acceptance{}, err
	}
	if err := r.checkOrder(h.grant); err != nil {
		return Acceptance{}, err
	}
	deps, size, err := ownDependencies(h.grant, in.Dependencies)
	if err != nil {
		return Acceptance{}, err
	}
	undo, err := r.admit(h)
	if err != nil {
		return Acceptance{}, err
	}
	owned := uint64(len(in.Fragment))
	a, lease, err := r.emit(h, PreparedAccepted, owned, size, record.MemoryAcceptance{Target: h.grantRef})
	if err != nil {
		undo()
		return Acceptance{}, err
	}
	h.fragment, h.dependencies = bytes.Clone(in.Fragment), deps
	out := h.record(PreparedAccepted, a, lease, owned+size)
	r.held[h.grantRef], r.pending = h, h
	return out, nil
}

// restage puts the successor's fragment in place of the one that the earlier launch had
// sent and lost, while nothing but PREPARED is accepted. That receipt names the grant
// alone, so it stays, and so does its charge: both fragments enclose the same bytes.
func (r *Recipient) restage(old, h *holding, raw []byte) bool {
	g := old.grant
	if old.phase != PreparedAccepted || r.adopted.Stages(g.Slot, g.OriginLaunch, old.fragmentRef.Creator) ||
		!r.adopted.Stages(g.Slot, g.OriginLaunch, h.fragmentRef.Creator) || len(raw) != len(old.fragment) {
		return false
	}
	old.fragment, old.fragmentRef = bytes.Clone(raw), h.fragmentRef
	return true
}

// parseGrant decodes O's fragment and the enclosed grant. The codec has
// already bound fragment node/stream/operation to the grant's origin and
// checked document intent against the selected redo and credentials. Whether the
// fragment's launch may stage the grant is up to the caller (Adoption.Stages).
func parseGrant(fragment []byte) (*holding, error) {
	rec, fragmentRef, err := decode(fragment)
	if err != nil {
		return nil, err
	}
	part, ok := rec.Payload.(record.OriginFragment)
	if !ok {
		return nil, fmt.Errorf("%w: not an origin fragment", ErrInvalid)
	}
	grantRec, grantRef, err := decode(part.GrantBytes)
	if err != nil {
		return nil, err
	}
	g, ok := grantRec.Payload.(record.NormalGrant)
	if !ok || grantRec.Creator != g.Authority.Sequencer {
		return nil, fmt.Errorf("%w: fragment does not enclose a sequencer grant", ErrInvalid)
	}
	return &holding{grantRef: grantRef, fragmentRef: fragmentRef, grant: g}, nil
}

// checkAuthority requires the grant to come from the installed authority and
// sequencer launch, and Self to be exactly its named distinct recipient. For
// O=A this is B's verification of A's grant against the installed sequencer.
func (r *Recipient) checkAuthority(h *holding) error {
	g, installed := h.grant, r.cfg.Authority
	if g.Slot.Authority != r.authority || g.Slot.Sequencer != installed.Sequencer || g.Authority.Sequencer != installed.Sequencer {
		return ErrAuthority
	}
	want := installed.Sequencer
	if g.Origin.Origin == installed.Sequencer.Node {
		want = installed.OwnerPartner
	}
	if g.Recipient != r.cfg.Self || r.cfg.Self != want || g.OriginLaunch.Node == r.cfg.Self.Node {
		return ErrRole
	}
	return nil
}

// checkOrder allows exactly one outstanding reservation. A slot handed off
// before its RESULT stays reserved for its grant, so no rival grant for it is
// accepted here. Serial 1 names the configured baseline; a successor names the slot this M last retained a
// RESULT for. Cuts must name that same trusted predecessor: older cuts would
// need certificates M does not hold. With a OneOrder admit decides, over both roles.
func (r *Recipient) checkOrder(g record.NormalGrant) error {
	if r.handedOff != nil && g.Slot == *r.handedOff {
		return ErrTransferred
	}
	if r.cfg.OneOrder != nil {
		return nil
	}
	if r.pending != nil {
		if r.pending.grant.Slot == g.Slot {
			return ErrConflict
		}
		return ErrOrder
	}
	if r.last == nil {
		if g.Slot.Serial != 1 || g.Predecessor != nil || g.Baseline != r.cfg.Baseline || len(g.Cuts) != 0 {
			return ErrOrder
		}
		return nil
	}
	if g.Slot.Serial != r.last.Slot.Serial+1 || g.Predecessor == nil || *g.Predecessor != *r.last {
		return ErrOrder
	}
	for _, cut := range g.Cuts {
		if cut.Selected != *r.last {
			return ErrOrder
		}
	}
	return nil
}

// admit reserves the slot in the order that both roles share, if there is one.
func (r *Recipient) admit(h *holding) (undo func(), err error) {
	if r.cfg.OneOrder == nil {
		return func() {}, nil
	}
	g := h.grant
	return r.cfg.OneOrder.Admit(Reservation{Grant: h.grantRef, Slot: g.Slot, Predecessor: g.Predecessor, Baseline: g.Baseline, Cuts: g.Cuts})
}

// ownDependencies requires exactly the grant's dependency set as verified
// creator bytes and returns owned copies with their total size.
func ownDependencies(g record.NormalGrant, frames [][]byte) (map[record.NormalRef][]byte, uint64, error) {
	owned := make(map[record.NormalRef][]byte, len(frames))
	var size uint64
	for _, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err != nil || !slices.Contains(g.Dependencies, ref) || owned[ref] != nil {
			return nil, 0, ErrDependency
		}
		owned[ref] = bytes.Clone(raw)
		size += uint64(len(raw))
	}
	if len(owned) != len(g.Dependencies) {
		return nil, 0, ErrDependency
	}
	return owned, size, nil
}
