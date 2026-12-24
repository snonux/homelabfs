package origintxn

import (
	"errors"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// OrderKnown is what B says to A about their one order: its word, and its answer to
// certificates (docs/spec/Transactions/06-one-order-joining.md, items 1 and 2). Only a
// Partner may make one.
type OrderKnown struct {
	Authority record.Hash
	Launch    record.Launch
	// Order is the identity of the order itself: one made again has another.
	Order record.UUID
	// Last is the last slot whose certificate B has. nil: none, or a slot is open now.
	Last *record.SelectedRef
}

// Partner is B: both of its memory roles over one order. Nothing else may give B's word,
// for only what NewPartner builds is known to share an order. It lives as long as B's
// launch: one made again for the same authority has lost what the first one retained.
type Partner struct {
	Phases *Memory           // the role of the phase engine
	Writes *memory.Recipient // the ordinary role

	order *memory.OneOrder
	known OrderKnown
}

// NewPartner builds B's order and both of its memory roles. streams are B's own; cfg is
// that of the ordinary role, without an order. random gives the order's identity.
func NewPartner(streams *Streams, cfg memory.Config, random io.Reader) (*Partner, error) {
	if streams == nil || random == nil || cfg.OneOrder != nil || streams.self != cfg.Self || cfg.Self != cfg.Authority.OwnerPartner {
		return nil, fmt.Errorf("%w: a partner needs its own streams and no other order", ErrRole)
	}
	hash, err := record.NormalAuthorityHash(cfg.Authority)
	if err != nil {
		return nil, err
	}
	p := &Partner{known: OrderKnown{Authority: hash, Launch: cfg.Self}}
	if _, err := io.ReadFull(random, p.known.Order[:]); err != nil {
		return nil, err
	}
	if !p.known.Order.Valid() {
		return nil, errors.New("origintxn: no identity for the order")
	}
	if p.order, err = memory.NewOneOrder(cfg.Self, cfg.Authority, cfg.Baseline, nil); err != nil {
		return nil, err
	}
	cfg.OneOrder = p.order
	if p.Writes, err = memory.New(cfg); err != nil {
		return nil, err
	}
	p.Phases = NewMemory(streams, cfg.Authority)
	if err := p.Phases.Share(p.order, cfg.Baseline); err != nil {
		return nil, err
	}
	return p, nil
}

// Learn takes certificates of A, all of them or none. Known answers them.
func (p *Partner) Learn(certificates [][]byte) error { return p.order.Learn(certificates) }

// Known is B's word, and its answer to Learn.
func (p *Partner) Known() OrderKnown {
	k := p.known
	k.Last = p.order.Taken()
	return k
}
