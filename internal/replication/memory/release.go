package memory

import (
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
func (r *Recipient) Release(grant record.NormalRef, c record.SourceCoverage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, err := r.lookup(grant)
	if err != nil {
		return err
	}
	if h.phase != ResultAccepted {
		return ErrState
	}
	if err := r.checkCoverage(h, c); err != nil {
		return err
	}
	evidence := fmt.Sprintf("coverage:%s:%d", hex.EncodeToString(c.Holder.Node[:]), c.Through)
	if err := r.retire(h, evidence); err != nil {
		return err
	}
	delete(r.held, grant)
	return nil
}

func (r *Recipient) checkCoverage(h *holding, c record.SourceCoverage) error {
	g := h.grant
	tail := c.Last.Stream == c.Stream && c.Last.Sequence == c.Through && (c.Through > h.resultRef.Sequence || c.Last == h.resultRef)
	if c.Stream != g.Origin || !tail || c.Through < h.resultRef.Sequence || c.Holder.Node == g.OriginLaunch.Node || !slices.Contains(r.cfg.Authority.Admitted, c.Holder.Node) {
		return fmt.Errorf("%w: coverage does not span the retained frames on another holder", ErrCoverage)
	}
	if r.cfg.Coverage == nil {
		return fmt.Errorf("%w: no coverage verifier configured", ErrCoverage)
	}
	if err := r.cfg.Coverage.VerifyCoverage(Coverage{Grant: h.grantRef, Slot: g.Slot, Source: c}); err != nil {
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
