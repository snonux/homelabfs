package normalnode

import (
	"context"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
)

// The pin of B's copy of A's stream (r15 slice 4d-4g, part 3, slice 3c;
// docs/spec/Transactions/09-one-order-own-writes-recovery.md, item 4, P3). Only
// RoleConfig.runs reaches it, which no daemon sets.
//
// A slot that B's ordinary role released is its choice in B's RAM and its fragment and
// result in B's copy of A's stream on B's disk. That copy is the second disk of the write,
// so the trim of it keeps every frame from the oldest released slot on. The pin is in RAM
// with the receipts: a B that does not know what was released keeps the whole copy.
//
// Not built yet: the two ends of the pin (a checkpoint of A's closure on B's disk that
// covers the slot; a successor that serves), and its bound (Limits.PartnerPin, PIN_FULL).
// Until then a pin only grows, which costs room and no safety: the copy fills to its cap,
// its frames are Blocked there, and nothing is dropped.

const (
	pinReleased = "own writes of A that B released: their fragments and results are only on this disk and A's"
	pinUnknown  = "own writes of A: this launch has no roles of B under the installed authority, and does not know what was released"
	pinEarlier  = "own writes of A under another authority than the installed one: this launch does not know what its B released"
)

// partnerPins are the pins that this node puts on its copy of stream, the journal of
// another node, for the own writes of A that a B released. None without runs.
//
//   - Under the installed authority only B pins, and only A's stream: from the first frame
//     of the oldest slot that it released, or the whole copy if it has no roles.
//   - A copy of a stream of another authority than the installed one is kept whole by every
//     node with runs: it cannot tell who was A and B then, nor what was released. That is
//     more than the rule asks for, never less.
func (r *Replication) partnerPins(_ context.Context, stream record.OriginStream, _ uint64) ([]retention.Pin, error) {
	r.mu.Lock()
	s, a, hash, local := r.roles, r.authority, r.hash, r.local
	r.mu.Unlock()
	if s == nil || s.cfg.runs == nil || a == nil || stream.Origin == local.Node {
		return nil, nil
	}
	pin := retention.Pin{Category: retention.CategoryRecovery, Stream: stream}
	switch {
	case !slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool {
		return a.Cluster == stream.Cluster && v.Volume == stream.Volume && v.Generation == stream.Generation && v.Configuration == stream.Configuration && v.Epoch == stream.Epoch
	}):
		pin.ID = pinEarlier
	case local != a.OwnerPartner || stream.Origin != a.Sequencer.Node:
		return nil, nil
	default:
		p := s.partners.of(hash)
		if p == nil {
			pin.ID = pinUnknown
			break
		}
		if pin.From = p.oldestReleased(stream); pin.From == 0 {
			return nil, nil // nothing was released: the role and its seal have every slot whole
		}
		pin.ID = pinReleased
	}
	return []retention.Pin{pin}, nil
}

// oldestReleased is the lowest frame of stream that belongs to a slot that the ordinary
// role released, or 0 if it released none. The receipts have each such frame by its
// reference, for the repeats.
func (p *KeptPartner) oldestReleased(stream record.OriginStream) (from uint64) {
	p.lock.Lock()
	defer p.lock.Unlock()
	for ref := range p.receipts.answers {
		if ref.Stream == stream && (from == 0 || ref.Sequence < from) {
			from = ref.Sequence
		}
	}
	return from
}

// PartnerPin is the status of B's pin (stub).
type PartnerPin struct {
	Authority    record.Hash
	Stream       record.OriginStream
	From         uint64
	Why          string
	Bytes, Limit int64
	Full         bool
}

func (p *PartnerPin) String() string { return "" }

const partnerPinDefault = 64 << 20

func (r *Replication) PartnerPin() *PartnerPin { return nil }

func (r *Replication) notePin(context.Context, record.OriginStream, *segment.OriginSource) error {
	return nil
}

func (r *Replication) pinFull(record.OriginStream, *segment.OriginSource, int) bool { return false }
