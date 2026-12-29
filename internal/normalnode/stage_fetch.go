package normalnode

import (
	"context"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// One fetch of the replica: a StageRequest and the wait for its reply. The holder is
// another node, so the wait is bounded twice: by the time without a new piece and by the
// time for the whole reply. The first alone would let a holder send a byte now and then.
//
// A StageBusy says that the holder works. The fetch then asks again, and what the holder
// took so far counts only against a third, much longer limit. A pass of the resync must
// not end for it: the next one may ask for a newer checkpoint, and the work would be for
// nothing. But the caller is the goroutine that also ends the round of a replaced
// authority (CatchUp.step), so another install ends the wait.
//
// A fetch that ends early leaves the connection open, since delivery uses it too. What
// still comes for it has a correlation that nobody waits for, and is dropped.

// stageLimits are the limits of a fetch.
type stageLimits struct {
	silence time.Duration // without a new piece of the running request
	chunk   time.Duration // of one reply, for each chunk asked for
	busy    time.Duration // after which a StageBusy ends the fetch
	remind  time.Duration // between two copies of the request, which keep the connection
	pause   time.Duration // after a StageBusy
}

// stageLimitsOf derives them from the connection's idle limit. In that time the
// connection has to carry any one frame, and a piece is one frame, of which a chunk has
// up to four beside the daemon's message limit: 30 s and 2 minutes in the daemon, which
// is 35 KB/s. A holder answers sooner than silence, if only that it is busy.
func stageLimitsOf(idle time.Duration) stageLimits {
	return stageLimits{silence: idle, chunk: 4 * idle, busy: stageBusyLimit, remind: idle / 3, pause: idle / 300}
}

// stageBusyLimit does not come from the connection but from the longest work of an honest
// holder, to read one artifact for its table: 1 GiB at most, at 1 MiB/s from a disk that is
// slow or busy, and twice that because another replica may have every other turn. That is
// 34 minutes. A scan that takes still longer goes on in a later fetch (shelfScan).
const (
	slowDisk       = 1 << 20 // bytes in a second
	stageBusyLimit = 2 * closurestore.MaxArtifact / slowDisk * time.Second
)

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
	_, _, generation, _ := c.repl.installedAt()
	for start := time.Now(); ; {
		got, err := p.askStage(ctx, l.header, req)
		if err != nil || !slices.ContainsFunc(got, func(c receiver.StageChunk) bool { return c.Code == receiver.StageBusy }) {
			return got, err
		}
		if time.Since(start) >= p.limits.busy {
			return nil, errStageSlow
		}
		// An install raises the generation first and drops the session a little later.
		if _, _, now, _ := c.repl.installedAt(); now != generation {
			return nil, errStageRole
		}
		if l, err := c.transport.carrier.link(p.replica); err != nil || l.header.Session != p.session {
			return nil, errStageRole
		}
		select {
		case <-time.After(p.limits.pause):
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
	errStageRole    = fmt.Errorf("%w: the authority or the session was replaced during the stage transfer", ErrNotReady)
	errStageSlow    = fmt.Errorf("%w: the holder takes too long for a stage chunk", ErrNotReady)
)

// askStage sends req once and returns its reply.
func (p *bulkPeer) askStage(ctx context.Context, header record.ControlHeader, req receiver.StageRequest) ([]receiver.StageChunk, error) {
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
	silent, over := time.NewTimer(p.limits.silence), time.NewTimer(p.limits.chunk*time.Duration(req.Count))
	remind := time.NewTicker(p.limits.remind)
	defer silent.Stop()
	defer over.Stop()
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
		case <-over.C:
			return nil, errStageSlow
		case <-remind.C:
			// The holder reads nothing else from here, and its side of the connection
			// has an idle limit too. If this fails, the connection has ended or is full
			// of frames, which do the same.
			_ = sendStageFrame(ctx, p.conn, header, corr, toRecordRequest(req))
		}
	}
}
