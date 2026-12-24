package receiver

import (
	"context"
	"errors"
	"io"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// scanEarlier takes the checkpoints of r's earlier launches from their own
// streams, for every stream that r's present own stream has none of. Without
// them a copy that lost frames would open as merely short, although the creator
// may have let those frames go because r confirmed them.
//
// The streams have no order, so of several checkpoints the highest counts: a
// copy that never got back what it lost is LOST again after every Open, also if the
// present own stream already has a lower one. One of
// an origin that left S is only noted: its copy is not open. The earlier stream
// keeps it for the Open after the origin's return, or until Flush has written
// it to a present stream that is trimmed (keep.go).
func (r *Receiver) scanEarlier(ctx context.Context) error {
	found := map[record.OriginStream]*checkpointInfo{}
	for _, src := range r.cfg.Earlier {
		if err := r.scanEarlierStream(ctx, src, found); err != nil {
			return err
		}
	}
	for s, info := range found {
		state := r.state
		if r.hasLeft(s) {
			state = r.departedState
		}
		c := state(s)
		c.confirms(info)
		if c.ck == nil {
			c.ck = info
		}
	}
	return nil
}

func (r *Receiver) scanEarlierStream(ctx context.Context, src *segment.OriginSource, found map[record.OriginStream]*checkpointInfo) error {
	cur, err := src.Cursor(ctx, nil)
	if err != nil {
		return err
	}
	for {
		data, ref, err := cur.Next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if ref.Kind != record.NormalFrontierKind {
			continue
		}
		s, info := r.checkpointIn(data)
		if info == nil || r.authorize(r.cfg.Self.Node, s) != nil && !r.hasLeft(s) {
			continue
		}
		if old := found[s]; old == nil || info.through > old.through {
			// Never of this launch, whatever the frame says: a creator gets only
			// checkpoints of the present own stream, so the next Flush must
			// write one there.
			info.launch = record.Launch{}
			found[s] = info
		}
	}
}

// LostCopy is a copy that holds less than this node once confirmed.
type LostCopy struct {
	Stream             record.OriginStream
	Through, Confirmed uint64
	// Cut: the beginning of the frame behind Through is there, from a write that was cut
	// off. It stays until the origin has sent that frame again.
	Cut bool
}

// Lost lists the copies in state LOST, in a stable order. The first Flush after
// Open writes what they still hold as the new checkpoint, except where the lost
// checkpoint is of this launch. The state ends when the confirmed frame is back.
func (r *Receiver) Lost() []LostCopy {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []LostCopy
	for _, c := range r.sorted() {
		if c.state == StateLost {
			out = append(out, LostCopy{Stream: c.stream, Through: c.through, Confirmed: c.confirmed(), Cut: c.held != nil})
		}
	}
	return out
}
