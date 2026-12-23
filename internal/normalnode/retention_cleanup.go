package normalnode

// Cleanup after the retention GC's own trims (task ib5;
// docs/spec/Checkpoints-W3-cleanup.md): reclaim intents of earlier releases
// and spool files that crashed trims left. It frees names only and decides
// nothing, so its failure never holds up a trim.

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
)

// RetentionCleanup counts the reclaim intents and spool files retired in this
// lifetime. Err is the last attempt's; it is retried every pass.
type RetentionCleanup struct {
	Intents, Spooled int
	Err              error
}

var errRetentionIntentList = errors.New("normalnode: the retention intent directory cannot be listed; intents are kept")

// cleanup runs on the loop's goroutine before a pass trims src, which holds
// stream: once per stream and lifetime, and again after each pass that called
// Trim or a failure. Every earlier trim is settled here: its stream was opened
// or reopened since, or the loop has stopped. A copy that did not reopen leaves
// the loop running, so from then on no spool file is retired.
func (g *retentionGC) cleanup(ctx context.Context, stream record.OriginStream, src *segment.OriginSource) {
	if g.clean[stream] {
		return
	}
	var intents int
	ierr := errRetentionIntentList
	if fsys, ok := g.o.Intents.(segment.Backend); ok {
		intents, ierr = retention.RetireIntents(ctx, fsys, g.o.IntentDir, stream, src)
	}
	var spooled int
	var serr error
	if !g.unsettled {
		spooled, serr = retention.RetireSpooled(ctx, g.o.Backend)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	c := &g.obs.Cleanup
	c.Intents += intents
	c.Spooled += spooled
	c.Err = errors.Join(ierr, serr)
	if g.clean == nil {
		g.clean = map[record.OriginStream]bool{}
	}
	g.clean[stream] = c.Err == nil
}
