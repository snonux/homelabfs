package takeover

// A node of the pair whose disk was set back (docs/spec/Takeover/19-the-successor.md, "A disk that was set back"). S2 or S4 finds it for sure,
// and by then the volume is closed. What both nodes say before anything is stopped shows it too.

import (
	"context"
	"errors"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const needsOwnDisk = "a person: keep every disk that this node ran on, and remove nothing there. A takeover would stop with the volume closed: a write that a client was told of can be missing on this disk, " +
	"and the disk that the node had before lacks the start on this one, so to put that one back does not help any more. As long as nothing is stopped, the other nodes go on without it, or only read if it was cut within a write. " +
	"If it is neither the sequencer nor its partner, stop it, fill the disk that it ran on last by disk-fill, with each other one as --own (docs/design/Fill-an-older-disk.md), and give takeover-start again. If that disk is gone for good, a new one takes its place (docs/spec/Takeover/24-a-new-disk.md). " +
	"The sequencer and its partner cannot be filled. A takeover without that node makes it the third one, and then it comes back on its older disk without a fill. Read the steps there before that takeover: " +
	"a disk from before the last takeover needs the files of takeover-base and a start with them first, and afterwards it is too late. Do not restart the sequencer meanwhile"

const needsSlot = "a person: a volume that was never written has no takeover. If it was written and this node got a new, empty disk, that one is not filled: stop this node, " +
	"make another new disk, and give disk-fill --new-disk before its first start (docs/spec/Takeover/24-a-new-disk.md)"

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

// lostLimit is how long a look waits for the node that is given up, behind the answers of the other two. A node that hangs is a reason for a takeover,
// so there has to be an end.
const lostLimit = 2 * time.Second

// ErrLostSilent is the cause for which Config.Facts is ended at the node that is given up: neither an answer nor an error came in time. The look
// goes on without its word.
var ErrLostSilent = errors.New("takeover: the node that is given up did not say in time what it knows")

// asksLost asks the node that is given up what it knows, beside the look at the other two. Often it is gone, and then nil is all that comes.
// But a daemon that runs has certified writes that perhaps no other disk has, and it is the only one that can say so.
func (c *Controller) asksLost(ctx context.Context, cmd Command) func() *Facts {
	ctx, cancel := context.WithCancelCause(ctx)
	got := make(chan *Facts, 1)
	go func() {
		f, err := c.cfg.Facts(ctx, cmd.LostNode)
		if hash, bad := record.NormalAuthorityHash(f.Authority); err != nil || bad != nil || hash != cmd.Authority || f.By.Node != cmd.LostNode {
			got <- nil
			return
		}
		got <- &f
	}()
	return func() *Facts {
		defer cancel(nil)
		select {
		case f := <-got:
			return f
		case <-time.After(lostLimit):
			cancel(ErrLostSilent)
			return nil
		}
	}
}

// setBackByLost is setBack by the word of the node that is given up. It was not asked before the others, so a node that seems to have less is
// looked at once more.
func (c *Controller) setBackByLost(ctx context.Context, l *lines, lost *Facts, nodes ...Facts) {
	if lost == nil {
		return
	}
	for _, f := range nodes {
		var maybe lines
		if maybe.less(f, *lost); len(maybe) == 0 {
			continue
		}
		again, err := c.cfg.Facts(ctx, f.By.Node)
		if err != nil {
			l.facts(err, BlockDiscovery, "see to that node", "node "+f.By.Node.String())
			continue
		}
		l.less(again, *lost)
	}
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
