package normalnode

import (
	"context"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// One fetch of the replica: a StageRequest and the wait for its reply. The holder is
// another node, so the wait is bounded twice: by the time without a new piece and by the
// time for the whole reply. The first alone would let a holder send a byte now and then.
//
// A fetch that ends early leaves the connection open, since delivery uses it too. What
// still comes for it has a correlation that nobody waits for, and is dropped.

// stageLimits are the limits of a fetch.
type stageLimits struct {
	silence time.Duration // without a new piece of the running request
	chunk   time.Duration // for each chunk asked for, with every StageBusy before it
	remind  time.Duration // between two copies of the request, which keep the connection
	pause   time.Duration // after a StageBusy
}

// stageLimitsOf derives them from the connection's idle limit. In that time the
// connection has to carry any one frame, and a piece is one frame, of which a chunk has
// up to four beside the daemon's message limit: 30 s and 2 minutes in the daemon, which
// is 35 KB/s. A holder answers in half of the idle limit, if only that it is busy, and
// keeps what it has read, so a scan that takes longer than one fetch ends in a later one.
func stageLimitsOf(idle time.Duration) stageLimits {
	return stageLimits{silence: idle, chunk: 4 * idle, remind: idle / 3, pause: idle / 300}
}

func (p *bulkPeer) fetch(ctx context.Context, c *CatchUp, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	select {
	case p.fetching <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ended:
		return nil, errHolderClosed
	}
	defer func() { <-p.fetching }()
	l, err := c.transport.carrier.link(p.replica)
	if err != nil {
		return nil, err
	}
	if l.header.Session != p.session || !validStageRequest(req) {
		return nil, fmt.Errorf("%w: invalid stage request or stale session", ErrNotReady)
	}
	over := time.NewTimer(p.limits.chunk * time.Duration(req.Count))
	defer over.Stop()
	for {
		got, err := p.askStage(ctx, l.header, req, over.C)
		if err != nil || !slices.ContainsFunc(got, func(c receiver.StageChunk) bool { return c.Code == receiver.StageBusy }) {
			return got, err
		}
		select {
		case <-time.After(p.limits.pause):
		case <-over.C:
			return nil, errStageSlow
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-p.ended:
			return nil, errHolderClosed
		}
	}
}

var (
	errHolderClosed = fmt.Errorf("%w: the holder closed the bulk connection", ErrNotReady)
	errStageSilent  = fmt.Errorf("%w: the holder sends nothing of the stage chunk any more", ErrNotReady)
	errStageSlow    = fmt.Errorf("%w: the holder takes too long for a stage chunk", ErrNotReady)
)

// askStage sends req once and returns its reply.
func (p *bulkPeer) askStage(ctx context.Context, header record.ControlHeader, req receiver.StageRequest, over <-chan time.Time) ([]receiver.StageChunk, error) {
	corr, err := newCorrelation()
	if err != nil {
		return nil, err
	}
	got := newStageAssembly(corr, req)
	p.setStage(got)
	defer p.setStage(nil)
	if err := sendStageFrame(ctx, p.conn, header, corr, toRecordRequest(req)); err != nil {
		return nil, err
	}
	silent, remind := time.NewTimer(p.limits.silence), time.NewTicker(p.limits.remind)
	defer silent.Stop()
	defer remind.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-p.ended:
			return nil, errHolderClosed
		case <-got.done:
			return got.whole, got.err
		case <-got.more:
			silent.Reset(p.limits.silence)
		case <-silent.C:
			return nil, errStageSilent
		case <-over:
			return nil, errStageSlow
		case <-remind.C:
			// The holder reads nothing else from here, and its side of the connection
			// has an idle limit too. If this fails, the connection has ended or is full
			// of frames, which do the same.
			_ = sendStageFrame(ctx, p.conn, header, corr, toRecordRequest(req))
		}
	}
}
