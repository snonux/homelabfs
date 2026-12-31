package normalnode

// The time of a takeover plan at a disk that hangs (review of T3, finding 2). vfs asks the context
// before a call to the disk, not during it. So the look at the disk runs by itself and hands over a
// value, and whoever asked leaves it behind at the end of its time.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrPlanHangs: a look at the disk for a takeover plan does not return.
var ErrPlanHangs = errors.New("a takeover plan is at a disk that does not return")

// planGrace is what a look gets behind the end of its time to hand over what it has. One that
// needs longer is at a call that does not return, or at one very large read.
const planGrace = 3 * time.Second

// planLooks lets one look at the disk run at a time.
type planLooks struct {
	grace time.Duration // zero is planGrace
	kept  planKept      // of the look that runs, or of the next one

	mu    sync.Mutex
	since time.Time
	done  chan struct{} // closed at the end of the last look, nil before the first
	ended bool
	stop  context.CancelFunc // of the last look, nil unless it was for facts: nobody else ends its context with the daemon
}

// begin runs look by itself, unless an earlier one still runs. The value comes only from this look. The end of the
// daemon calls stop, which may be nil, and only that of a look that began: a question that is told busy must not take
// the place of the look that runs.
func (p *planLooks) begin(stop context.CancelFunc, look func() planDisk) (<-chan planDisk, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ended {
		return nil, errors.New("this daemon ends")
	}
	if p.done != nil {
		select {
		case <-p.done:
		default:
			return nil, fmt.Errorf("%w: an earlier look at it, begun at %s, still waits, and there is no other one before it returns", ErrPlanHangs, p.since.UTC().Format(time.RFC3339))
		}
	}
	done, out := make(chan struct{}), make(chan planDisk, 1)
	p.since, p.done, p.stop = time.Now(), done, stop
	go func() {
		disk := look()
		close(done) // first: who has the answer may begin the next look at once
		out <- disk
	}()
	return out, nil
}

// beginBehind is begin, but it waits for a look that runs already, up to the end of ctx. A person makes the plan at both nodes, and each asks
// the other one, so two looks meet at a disk that is well.
func (p *planLooks) beginBehind(ctx context.Context, look func() planDisk) (<-chan planDisk, error) {
	for {
		out, err := p.begin(nil, look)
		if !errors.Is(err, ErrPlanHangs) {
			return out, err
		}
		p.mu.Lock()
		done := p.done
		p.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil, err
		}
	}
}

// end lets no look begin any more, and waits for the one that runs until then at the latest. Its
// context has to be over.
func (p *planLooks) end(then time.Time) error {
	p.mu.Lock()
	p.ended = true
	done, since := p.done, p.since
	if p.stop != nil {
		p.stop()
	}
	p.mu.Unlock()
	if done == nil {
		return nil
	}
	t := time.NewTimer(time.Until(then))
	defer t.Stop()
	select {
	case <-done:
		return nil
	case <-t.C:
	}
	select {
	case <-done:
		return nil
	default:
		return fmt.Errorf("%w since %s", ErrPlanHangs, since.UTC().Format(time.RFC3339))
	}
}

// planDiskInTime is planDisk, or what the RAM knows and planDisk.hangs. It returns planGrace
// behind ctx at the latest.
func (n *Node) planDiskInTime(ctx context.Context, a record.NormalAuthority, hash record.Hash) planDisk {
	out, err := n.takeover.looks.beginBehind(ctx, func() planDisk { return n.planDiskWithRoom(ctx, a, hash) })
	return n.diskOfLook(ctx, cmp.Or(n.takeover.looks.grace, planGrace), hash, out, err)
}

// stop is that of planLooks.begin.
func (n *Node) diskInTime(ctx context.Context, stop context.CancelFunc, grace time.Duration, hash record.Hash, look func() planDisk) planDisk {
	out, err := n.takeover.looks.begin(stop, look)
	return n.diskOfLook(ctx, grace, hash, out, err)
}

// diskOfLook waits for out, which a look gives that began. err is why none did.
func (n *Node) diskOfLook(ctx context.Context, grace time.Duration, hash record.Hash, out <-chan planDisk, err error) planDisk {
	busy := err != nil
	if err == nil {
		select {
		case d := <-out:
			return d
		case <-ctx.Done():
		}
		t := time.NewTimer(grace)
		defer t.Stop()
		select {
		case d := <-out:
			return d
		case <-t.C:
			err = fmt.Errorf("%w, or at one very large read", ErrPlanHangs)
		}
	}
	d := n.planMemory(hash)
	d.hangs, d.unknown, d.checkpointErr, d.busy = err, err, err, busy
	return d
}
