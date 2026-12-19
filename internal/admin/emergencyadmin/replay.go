package emergencyadmin

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/admin"
)

// ConsumedApproval is one durable replay record: the approval a guard
// admitted, by nonce, with the transition and plan it bound and its audit
// ordinal. UUIDs and digests are in their document form.
type ConsumedApproval struct {
	Nonce, Transition, PlanSHA256, ApprovalSHA256 string
	Ordinal                                       uint64
}

// Validate checks the record's shape.
func (c ConsumedApproval) Validate() error {
	err := errors.Join(admin.CheckUUID(c.Nonce), admin.CheckUUID(c.Transition), admin.CheckHash(c.PlanSHA256), admin.CheckHash(c.ApprovalSHA256))
	if c.Ordinal == 0 {
		err = errors.Join(err, errors.New("admin: consumed approval ordinal 0"))
	}
	return err
}

// ApprovalReplayStore keeps consumed approvals across restarts. Load
// returns every record; Consume returns only once the record is durable.
// An error from either means the replay state is not known.
type ApprovalReplayStore interface {
	Load() ([]ConsumedApproval, error)
	Consume(ConsumedApproval) error
}

// OpenEmergencyApprovalGuard builds a guard whose replay state is loaded
// from store and made durable in it before an approval is admitted.
func OpenEmergencyApprovalGuard(p admin.Policy, capacity int, store ApprovalReplayStore) (*EmergencyApprovalGuard, error) {
	if store == nil {
		return nil, fmt.Errorf("admin: durable approval guard needs a replay store")
	}
	g, err := NewEmergencyApprovalGuard(p, capacity)
	if err != nil {
		return nil, err
	}
	recs, err := store.Load()
	if err != nil {
		return nil, fmt.Errorf("admin: approval replay state: %w", err)
	}
	if len(recs) > capacity {
		return nil, fmt.Errorf("admin: %d consumed approvals exceed the guard capacity %d", len(recs), capacity)
	}
	ordinals := map[uint64]bool{}
	for _, c := range recs {
		if err := c.Validate(); err != nil {
			return nil, fmt.Errorf("admin: approval replay record: %w", err)
		}
		_, seen := g.nonces[c.Nonce]
		bound, started := g.transitions[c.Transition]
		if seen || ordinals[c.Ordinal] || started && bound != c.PlanSHA256 {
			return nil, errors.New("admin: approval replay records contradict each other")
		}
		ordinals[c.Ordinal] = true
		g.nonces[c.Nonce] = consumedApproval{transition: c.Transition, plan: c.PlanSHA256, approval: c.ApprovalSHA256}
		g.transitions[c.Transition] = c.PlanSHA256
		g.lastOrdinal = max(g.lastOrdinal, c.Ordinal)
	}
	g.store = store
	return g, nil
}

// Bound returns the plan digest a transition is bound to, if any.
func (g *EmergencyApprovalGuard) Bound(transition string) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	plan, ok := g.transitions[transition]
	return plan, ok
}
