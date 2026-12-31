package origintxn

import (
	"errors"
	"fmt"
	"io"
	"sync"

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
	// Lost takes the word back: B accepts no phase any more, or an earlier B of the same
	// launch accepted something that this one does not know.
	Lost bool
}

// Partner is B: both of its memory roles over one order. Nothing else may give B's word,
// for only what Partners.New builds is known to share an order.
type Partner struct {
	phases *Memory
	writes *memory.Recipient
	order  *memory.OneOrder
	known  OrderKnown
}

// Partners builds the Partners of one launch. A process has one, for its whole life: it
// knows for which authorities there was a Partner before.
type Partners struct {
	mu   sync.Mutex
	made map[record.Hash]bool
}

// New builds B's order and both of its memory roles. streams are B's own; cfg is that of
// the ordinary role, without an order. random gives the order's identity. tell sends A
// what Known says as soon as the word is taken back; it is called where that happens.
// A second Partner for one authority is lost from the start: it does not know what the
// first one retained, and says so to A, to each grant and to whoever seals it.
func (ps *Partners) New(streams *Streams, cfg memory.Config, random io.Reader, tell func(OrderKnown)) (*Partner, error) {
	if streams == nil || random == nil || tell == nil || cfg.OneOrder != nil || streams.self != cfg.Self || cfg.Self != cfg.Authority.OwnerPartner {
		return nil, fmt.Errorf("%w: a partner needs its own streams, a way to tell A, and no other order", ErrRole)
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
	if p.writes, err = memory.New(cfg); err != nil {
		return nil, err
	}
	p.phases = NewMemory(streams, cfg.Authority)
	if err := p.phases.Share(p.order, cfg.Baseline); err != nil {
		return nil, err
	}
	p.phases.ended = func() {
		if !p.known.Lost {
			p.known.Lost = true
			tell(p.Known())
		}
	}
	ps.mu.Lock()
	again := ps.made[hash]
	if ps.made == nil {
		ps.made = map[record.Hash]bool{}
	}
	ps.made[hash] = true
	ps.mu.Unlock()
	if again {
		p.order.Lose()
		p.phases.Lose()
	}
	return p, nil
}

// Stop ends both roles for a takeover: no slot is admitted and no phase retained from here on,
// and A is told that the word is taken back. What the phase role retained stays, for Seal.
func (p *Partner) Stop() {
	p.order.Lose()
	p.phases.stopped, p.phases.out = true, nil
	p.phases.end()
}

// Holds reports whether either role ever kept a slot, or lost what it may have kept.
func (p *Partner) Holds() bool { return p.phases.lost || p.order.Used() }

// Seal ends B under this authority for a recovery: the phase role accepts nothing more and
// gives what it kept (Memory.Seal), and the order is lost, so that the ordinary role takes
// no new slot either (part 8 of the transactions, item 4). Else a write of A's own that A
// granted before it heard of the seal would be prepared and accepted behind it, and the
// seal would not be all that B held.
//
// It gives what the ordinary role holds too: of each slot whose choice it accepted the
// origin's fragment, its choice and, if accepted, its result. Without them a recovery finds
// a result in the origin's journal whose choice the copy of its holder does not have. The
// caller sees to it that the ordinary role accepts nothing behind the seal (it has the lock).
func (p *Partner) Seal() ([][]byte, error) {
	frames, err := p.phases.Seal()
	p.order.Lose()
	if err != nil {
		return frames, err
	}
	for _, h := range p.writes.Retained() {
		frames = append(frames, h.Fragment, h.Choice)
		if h.Result != nil {
			frames = append(frames, h.Result)
		}
	}
	return frames, nil
}

// Kept gives the length of each frame that Seal would give, for a look at how much a takeover brings to B's disk. ok is false where Seal
// gives ErrLost. It ends nothing.
func (p *Partner) Kept(frame func(int)) (ok bool) {
	if !p.phases.kept(frame) {
		return false
	}
	p.writes.RetainedLengths(frame)
	return true
}

// Phases is the memory role of the phase engine.
func (p *Partner) Phases() *Memory { return p.phases }

// Writes is the ordinary memory role.
func (p *Partner) Writes() *memory.Recipient { return p.writes }

// Learn takes certificates of A, all of them or none. Known answers them.
func (p *Partner) Learn(certificates [][]byte) error { return p.order.Learn(certificates) }

// Known is B's word, and its answer to Learn; or that there is no word.
func (p *Partner) Known() OrderKnown {
	k := p.known
	if !k.Lost {
		k.Last = p.order.Taken()
	}
	return k
}
