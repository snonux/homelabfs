package receiver

import (
	"context"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Checkpoints on an own stream that is trimmed (tasks ib5 and qb5;
// docs/spec/Checkpoints-W3-cleanup.md, "Room for receiver checkpoints"). The
// latest checkpoint of every foreign stream is pinned, because a restarted
// receiver reads it back from here. One of a quiet stream would therefore hold
// the whole journal behind it, so it is written again near the tail.

// behindInstances is how far behind the open instance a checkpoint may lie.
const behindInstances = 2

// ownRoom is what a turn of a flush pass knows of r's own stream.
type ownRoom struct {
	state     segment.ReserveState
	instances []segment.OriginInstance
}

func (r *Receiver) ownRoom() ownRoom {
	return ownRoom{r.cfg.Own.Reserve(), r.cfg.Own.Instances()}
}

// trimmed reports whether the own stream makes room for trims at all.
func trimmed(s segment.ReserveState) bool { return s.Withheld > 0 }

// behind reports whether c's latest checkpoint must be written again to let
// r's own stream be trimmed: it lies behindInstances back, or in the oldest
// instance of a full stream. More frames than there are foreign streams must
// follow it, so that writing them all again never makes the first one due. One
// in an earlier lifetime's stream holds up nothing here, but that stream. One of
// an origin in S is written here anyway, as the first of this launch. One of an
// origin that left S must be: nobody appends to the earlier stream any more, so
// it would keep the frames behind it for good (task qb5).
func (r *Receiver) behind(c *copyState, own ownRoom) bool {
	if !trimmed(own.state) || c.ck == nil {
		return false
	}
	if c.ck.seq == 0 {
		return r.departed[c.stream] == c
	}
	instances := own.instances
	at := slices.IndexFunc(instances, func(in segment.OriginInstance) bool { return in.First <= c.ck.seq && c.ck.seq <= in.Last })
	back := len(instances) - 1 - at
	if own.state.Full && at <= 0 && back > 0 {
		return true
	}
	limit := r.cfg.OwnLimits.Instances
	if limit == 0 {
		limit = segment.MaxOriginInstances
	}
	return back >= max(1, min(behindInstances, limit/2)) && r.ownNext-1-c.ck.seq > uint64(len(r.streams)+len(r.departed))
}

// awaited reports whether a trim may wait for c's pending checkpoint: the
// origin has released a prefix that this launch has not discharged. A launch
// without a checkpoint does not know which releases its predecessor
// discharged, so its first one counts too.
func (c *copyState) awaited(self record.Launch) bool {
	return c.ck == nil || c.ck.launch != self || c.ck.through < c.released
}

// hasLeft reports whether s belongs to v's history but its origin is no longer
// in S. The origin may come back under the same stream, so its checkpoint is
// still the only proof of what this copy once held.
func (r *Receiver) hasLeft(s record.OriginStream) bool {
	return inVolume(r.cfg.Authority, r.vol, s) && s.Origin != r.cfg.Self.Node && !slices.Contains(r.cfg.Authority.Admitted, s.Origin)
}

func (r *Receiver) departedState(s record.OriginStream) *copyState {
	c := r.departed[s]
	if c == nil {
		c = &copyState{stream: s, state: StateOK}
		r.departed[s] = c
	}
	return c
}

// departedReady reports whether the checkpoint of c, a departed stream that is
// behind, may be written again: the copy was verified in full in this lifetime
// and still holds everything the checkpoint claims. A copy that is damaged, gone
// or shorter keeps its old checkpoint, and the own stream stays pinned: nobody
// delivers the frames again, so a lower one would only hide the loss. If the copy
// lost frames of a higher one in an earlier stream, that stream keeps the higher
// one, and the latest is written again all the same.
func (r *Receiver) departedReady(ctx context.Context, c *copyState) bool {
	if c.src == nil && c.err == nil {
		r.loadDeparted(ctx, c)
	}
	if c.src != nil && c.err == nil && !c.gated && r.founded(c) && !slices.Contains(c.missing, c.ck.last) {
		return true
	}
	c.blocked = true
	return false
}

// loadDeparted verifies the copy of a departed origin. Unlike load it creates
// nothing, and the copy takes no frame.
func (r *Receiver) loadDeparted(ctx context.Context, c *copyState) {
	src, err := segment.OpenRollingOriginSource(ctx, r.copies, c.stream, r.cfg.CopyLimits)
	if err == nil {
		c.src = src
		err = r.reconcile(ctx, c)
	}
	if ctx.Err() != nil {
		*c = copyState{stream: c.stream, state: StateOK, ck: c.ck, highest: c.highest} // look again
		return
	}
	if err != nil {
		c.state, c.err = StateFailed, err
		r.noteDamaged(ctx, c, err)
	} else if last := c.lostBehind(); last > 0 {
		// This disk lost what it confirmed, as with a copy that takes frames: the trace, before
		// another copy takes one (REVIEW-cl5-7.md, S6). load is never called for this copy.
		_ = r.noteLoss(ctx, c, last)
	}
	c.pending, c.zeroDue = false, false
}
