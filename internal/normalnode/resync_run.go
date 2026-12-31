package normalnode

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// The replica resync beside the steps of the catch-up. A transfer can take hours, and a
// step has more to do meanwhile: checkpoints, PROGRESS, releases, and the end of the
// round when the authority is replaced.
//
// One run at a time belongs to a round and uses only that round's receiver. The end of
// the round cancels it and waits for it, so no run has a copy open when the next round
// opens the same ones, and none writes ROOT for a round that has ended.
//
// What a run holds is the receiver's resyncMu, which no step takes, and for the install
// the receiver's lock, which every step and every frame needs. The install changes the
// copies under it and then reads the whole installed checkpoint back. For so long a step
// waits, once for each install, and again for each one that a failed readback left open. That
// is the disk's time, not the transfer's. Later readbacks of the same checkpoint are under
// resyncMu alone. A step does one itself if the last is receiver.InstalledRecheck old, which
// happens only beside a run that transfers for so long, or if the last one failed.

type resyncRun struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// over reports whether the run has ended.
func (r *resyncRun) over() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// driveResync is driveReplicaResync for a step. A replica's part, the transfer, runs
// beside it. A's stays in line: a cancelled append would close A's own stream until a
// restart, so the end of a round must not cancel it.
func (c *CatchUp) driveResync(ctx context.Context, r *catchUpRound, a record.NormalAuthority) {
	if c.self.Node != a.Sequencer.Node {
		c.startResync(ctx, r, a)
		return
	}
	c.o.Report("replica resync", record.UUID{}, driveReplicaResync(ctx, c))
}

// startResync starts a run for r, whose authority a is, if none runs.
func (c *CatchUp) startResync(ctx context.Context, r *catchUpRound, a record.NormalAuthority) {
	c.runResync(ctx, r, func(ctx context.Context) error { return fetchAndInstall(ctx, c, r, a) })
}

// runResync starts work for r beside the steps, if no run of r is left. Only the goroutine
// of the steps calls it. A run that was cancelled, or that a promise or another authority kept
// from the install, reports nothing: that is no failure.
func (c *CatchUp) runResync(ctx context.Context, r *catchUpRound, work func(context.Context) error) {
	if r.resync != nil && !r.resync.over() {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	run := &resyncRun{cancel: cancel, done: make(chan struct{})}
	r.resync = run
	go func() {
		defer close(run.done)
		defer cancel()
		err := work(ctx)
		if ctx.Err() == nil && !errors.Is(err, receiver.ErrNotPermitted) {
			c.o.Report("replica resync", record.UUID{}, err)
		}
	}()
}

// stopRuns ends what runs for r beside the steps, a resync or a start, and waits for it. The caller holds no
// lock of the catch-up.
func (r *catchUpRound) stopRuns() {
	if r == nil {
		return
	}
	runs := []*resyncRun{r.resync}
	if r.starts != nil {
		runs = append(runs, r.starts.run, r.starts.asks)
	}
	for _, run := range runs {
		if run != nil {
			run.cancel()
			<-run.done
		}
	}
}
