package takeover

// A node of the pair whose disk was set back (docs/spec/Takeover/19-the-successor.md, "A disk that was set back"). S2 or S4 finds it for sure,
// and by then the volume is closed. What both nodes say before anything is stopped shows it too.

import (
	"context"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const needsOwnDisk = "a person: keep every disk that this node ran on, and remove nothing there. A takeover would stop with the volume closed: a write that a client was told of can be missing on this disk, " +
	"and behind a start on an older disk the one that the node had last lacks that start. As long as nothing is stopped, the other nodes go on without it. " +
	"Stop this node and fill its disk by disk-fill (docs/design/Fill-an-older-disk.md), then give takeover-start again. A disk of the sequencer or its partner cannot be filled"

// setBack refuses a node of which others know more than its own disk has: a frame of a journal of its own, a write that A certified, or a
// start. A node writes each of them to its disk before another one hears of it, so what counts is the order of the looks: that at the other
// node has to come first. there was asked behind here. This node is looked at once more, but only if it seems to have less, as it may have
// written meanwhile.
func (c *Controller) setBack(ctx context.Context, l *lines, here, there Facts) {
	l.less(there, here)
	var maybe lines
	if maybe.less(here, here, there); len(maybe) == 0 {
		return
	}
	again, err := c.cfg.Facts(ctx, here.By.Node)
	if err != nil {
		l.facts(err, BlockDiscovery, "see to this node", "this node")
		return
	}
	l.less(again, here, there)
}

// less has one line for each thing that a node in by knows of own's node and own's disk does not have.
func (l *lines) less(own Facts, by ...Facts) {
	if own.Ends == nil {
		return // it does not know all of its journals, and has a block for that, or it is of an older build: S2 looks
	}
	has, said := map[record.OriginStream]uint64{}, map[any]bool{}
	for _, j := range own.Ends.Own {
		has[j.Stream] = j.Through
	}
	add := func(what any, format string, args ...any) {
		if !said[what] {
			said[what] = true
			l.add(BlockSetBack, needsOwnDisk, "node %s runs on an older disk (a snapshot, a clone, a copy), or its disk lost something: "+format, append([]any{own.By.Node}, args...)...)
		}
	}
	for _, f := range by {
		if f.Ends == nil {
			continue
		}
		for _, n := range slices.Concat(f.Launches, f.Ends.Joined) {
			if n.Node == own.By.Node && !slices.Contains(own.Ends.Starts, n.Incarnation) {
				add(n, "node %s knows its launch %s, and its own disk does not", f.By.Node, n.Incarnation)
			}
		}
		for _, j := range f.Ends.Named {
			if j.Stream.Origin == own.By.Node && j.Through > has[j.Stream] {
				add(j.Stream, "its journal %s ends there at frame %d, and node %s knows of frame %d", j.Stream.Journal, has[j.Stream], f.By.Node, j.Through)
			}
		}
	}
}
