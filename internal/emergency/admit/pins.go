package admit

import (
	"context"
	"slices"
	"sync"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Pins holds the source-side transfer pins of a grant: the frames the
// survivor must retain until the peer's durable copy is reconciled. Hold is
// durable when it returns and idempotent. Nothing but Release removes a
// pin; an implementation must not expire pins by time.
type Pins interface {
	Hold(ctx context.Context, grant em.UUID, pins []em.RecordRef) error
	Held(ctx context.Context, grant em.UUID) ([]em.RecordRef, error)
	Release(ctx context.Context, grant em.UUID) error
}

// Reconciled is the explicit statement that releases a grant's pins: under
// the current Control, every listed frame has a verified durable
// replacement (or its ownership was reconciled by the exit workflow).
type Reconciled struct {
	Grant   em.UUID
	Control em.ObjectRef
	Covered []em.RecordRef
}

// MemPins is the in-memory Pins of simulations.
type MemPins struct {
	mu   sync.Mutex
	held map[em.UUID][]em.RecordRef
}

// NewMemPins returns an empty pin store.
func NewMemPins() *MemPins { return &MemPins{held: map[em.UUID][]em.RecordRef{}} }

// Hold implements Pins.
func (p *MemPins) Hold(_ context.Context, grant em.UUID, pins []em.RecordRef) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, r := range pins {
		if !slices.Contains(p.held[grant], r) {
			p.held[grant] = append(p.held[grant], r)
		}
	}
	return nil
}

// Held implements Pins.
func (p *MemPins) Held(_ context.Context, grant em.UUID) ([]em.RecordRef, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.held[grant]), nil
}

// Release implements Pins.
func (p *MemPins) Release(_ context.Context, grant em.UUID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.held, grant)
	return nil
}
