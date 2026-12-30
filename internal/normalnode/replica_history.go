package normalnode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// replicaHistory reads the frames that this node holds: its copies of the
// other nodes' journals, its own journal, and the receipts that B keeps in
// RAM. Each stream is asked for by its full name, since a node that restarted
// has several. It serves one restore, whose context it keeps, because the
// readers of verify.Frames have none.
type replicaHistory struct {
	ctx      context.Context
	copies   func(record.OriginStream) (*segment.OriginSource, error)
	own      *segment.OriginSource // or nil
	ownName  record.OriginStream
	receipts map[record.OriginStream][]heldReceipt // by position
	failed   error                                 // the first read that failed, to say why a restore did
}

type heldReceipt struct {
	ref record.NormalRef
	raw []byte
}

var _ fsservice.ReplicaHistory = (*replicaHistory)(nil)

func newReplicaHistory(ctx context.Context, copies func(record.OriginStream) (*segment.OriginSource, error), own *SharedJournal, receipts [][]byte) (*replicaHistory, error) {
	h := &replicaHistory{ctx: ctx, copies: copies, receipts: map[record.OriginStream][]heldReceipt{}}
	if own != nil {
		h.own, h.ownName = own.OriginSource, own.Stream()
	}
	for _, raw := range receipts {
		ref, err := record.NormalReference(raw)
		if err != nil {
			return nil, fmt.Errorf("normalnode: a receipt of B does not decode: %w", err)
		}
		h.receipts[ref.Stream] = append(h.receipts[ref.Stream], heldReceipt{ref, raw})
	}
	for _, held := range h.receipts {
		slices.SortFunc(held, func(x, y heldReceipt) int { return cmp.Compare(x.ref.Sequence, y.ref.Sequence) })
	}
	return h, nil
}

func (h *replicaHistory) journal(s record.OriginStream) (*segment.OriginSource, error) {
	if h.own != nil && s == h.ownName {
		return h.own, nil
	}
	return h.copies(s)
}

func (h *replicaHistory) fail(ref record.NormalRef, err error) {
	if h.failed == nil {
		h.failed = fmt.Errorf("normalnode: frame %d of origin %s: %w", ref.Sequence, ref.Stream.Origin, err)
	}
}

// Frame returns the exact bytes of ref, read now.
func (h *replicaHistory) Frame(ref record.NormalRef) ([]byte, bool) {
	for _, r := range h.receipts[ref.Stream] {
		if r.ref == ref {
			return r.raw, true
		}
	}
	src, err := h.journal(ref.Stream)
	if err != nil {
		h.fail(ref, err)
		return nil, false
	}
	raw, err := src.Read(h.ctx, ref)
	if err != nil {
		h.fail(ref, err)
		return nil, false
	}
	return raw, true
}

// HoldsOther reports whether this node holds a whole frame in the place of ref
// that is not ref. One below the base of a copy was trimmed: that is no other.
func (h *replicaHistory) HoldsOther(ref record.NormalRef) bool {
	for _, r := range h.receipts[ref.Stream] {
		if r.ref.Sequence == ref.Sequence {
			return r.ref != ref
		}
	}
	src, err := h.journal(ref.Stream)
	if err != nil {
		return false
	}
	_, err = src.Read(h.ctx, ref)
	return err != nil && ref.Sequence >= suffixBase(src) && src.Lacks(ref, err)
}

// After looks behind ref for the first frame that match accepts.
func (h *replicaHistory) After(ref record.NormalRef, match func(record.NormalRecord) bool) ([]byte, bool) {
	next, err := h.behind(ref)
	if err != nil {
		h.fail(ref, err)
		return nil, false
	}
	for {
		raw, err := next()
		if errors.Is(err, io.EOF) {
			return nil, false
		}
		if err != nil {
			h.fail(ref, err)
			return nil, false
		}
		f, err := record.DecodeNormal(raw)
		if err != nil {
			h.fail(ref, err)
			return nil, false
		}
		if match(f) {
			return raw, true
		}
	}
}

func (h *replicaHistory) behind(ref record.NormalRef) (func() ([]byte, error), error) {
	if held := h.receipts[ref.Stream]; len(held) != 0 {
		return func() ([]byte, error) {
			for len(held) != 0 {
				r := held[0]
				held = held[1:]
				if r.ref.Sequence > ref.Sequence {
					return r.raw, nil
				}
			}
			return nil, io.EOF
		}, nil
	}
	src, err := h.journal(ref.Stream)
	if err != nil {
		return nil, err
	}
	after := &ref
	if ref.Sequence == 0 {
		after = nil // from the first frame here
	}
	cur, err := src.Cursor(h.ctx, after)
	if err != nil {
		return nil, err
	}
	return func() ([]byte, error) {
		raw, _, err := cur.Next(h.ctx)
		return raw, err
	}, nil
}

// given are the receipts that B's ordinary role gave for A's own writes under
// this authority: of the slots that it holds, and of those that it released.
// They are nowhere else on this node (acceptances). It reads and changes
// nothing, so a stopped or sealed B may be asked too.
func (p *KeptPartner) given() [][]byte {
	p.lock.Lock()
	defer p.lock.Unlock()
	var out [][]byte
	for _, h := range p.Writes().Retained() {
		for _, a := range h.Accepted {
			out = append(out, a.Frame)
		}
	}
	for _, frame := range p.receipts.answers {
		out = append(out, frame)
	}
	return out
}

// receiptsGiven are those of this node under the authority with hash: none on
// a node that is not B, or without runs.
func (r *Replication) receiptsGiven(hash record.Hash) [][]byte {
	r.mu.Lock()
	s := r.roles
	r.mu.Unlock()
	if s == nil {
		return nil
	}
	p := s.partners.of(hash)
	if p == nil {
		return nil
	}
	return p.given()
}
