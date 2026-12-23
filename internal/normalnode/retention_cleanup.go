package normalnode

// Cleanup after the retention GC's own trims (task ib5;
// docs/spec/Checkpoints-W3-cleanup.md): reclaim intents and anchors of earlier
// releases and spool files that crashed trims left. It frees names only and
// decides nothing, so its failure never holds up a trim, except one that needs
// an anchor beyond the bound.

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
)

// RetentionCleanup counts the reclaim intents, spool files and anchors retired
// in this lifetime. Err is the last attempt's; it is retried every pass.
type RetentionCleanup struct {
	Intents, Spooled, Anchors int
	Err                       error
}

var errRetentionIntentList = errors.New("normalnode: the retention intent directory cannot be listed; intents are kept")

// cleanup runs on the loop's goroutine before a pass trims: once per
// lifetime, and again after each pass that called Trim or a failure. Every
// earlier trim is settled here: src was opened or reopened since, or the loop
// has stopped.
func (g *retentionGC) cleanup(ctx context.Context, src *segment.OriginSource) {
	if g.clean {
		return
	}
	var intents int
	ierr := errRetentionIntentList
	if fsys, ok := g.o.Intents.(segment.Backend); ok {
		intents, ierr = retention.RetireIntents(ctx, fsys, g.o.IntentDir, g.o.Stream, src)
	}
	spooled, serr := retention.RetireSpooled(ctx, g.o.Backend)
	anchors, aerr := src.CompactAnchors(ctx)
	g.mu.Lock()
	defer g.mu.Unlock()
	c := &g.obs.Cleanup
	c.Intents += intents
	c.Spooled += spooled
	c.Anchors += anchors
	c.Err = errors.Join(ierr, serr, aerr)
	g.clean = c.Err == nil
}
