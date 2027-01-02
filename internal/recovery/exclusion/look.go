package exclusion

import (
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// Look is takeover.Exclusion.Look: C3 for pair as it would begin now, up to its first question. Behind D3 the two nodes stay stopped
// for good, so what cannot be fenced has to be found before. A launch beside the pair counts as open, though its own answer to C2 may
// still close it: none can have given that for an attempt that has not begun. What it says of recorded stops comes last, as that alone
// does not count for a volume that is closed already.
func (e *Excluder) Look(ctx context.Context, a record.NormalAuthority, pair [2]record.Launch) error {
	runs, err := e.runs(ctx, a, pair)
	if err != nil {
		return takeover.WaitFor("discovery", err)
	}
	ended, err := e.ended(ctx, a, runs, pair)
	if err != nil {
		return err
	}
	c := takeover.Case{Authority: a, Pair: pair}
	for _, r := range runs {
		if r.Daemon != pair[0] && r.Daemon != pair[1] && !slices.Contains(ended, r.Daemon) {
			c.Open = append(c.Open, fence.Domain{Key: fence.Key{Launch: r.Daemon}})
		}
	}
	guests, err := guestsOf(runs, c)
	if err != nil {
		return err
	}
	for _, g := range guests {
		if _, err := e.floor(ctx, c, g); err != nil {
			return err
		}
	}
	return closable(guests)
}

// closable: how a launch ended before the one that a guest is in now, only the broker can say, by a stop that it recorded or by the start of the
// guest behind it, if the launch guard recorded both in one boot of the host. C3 orders no stop for it: not where the pair lives, and of a guest
// with two open launches no stop proves both (alone). What only the broker has is not seen here, also if a join record names the later launch: that
// says nothing of the guard, the boot or an incident. So a person has to say it (Command.StopsRecorded). A proof in the log of an attempt
// came behind D2, and from there on the caller takes no notice of this.
func closable(guests []guest) error {
	open := map[record.UUID]codec.Target{} // the one launch of each guest that a stop can still close
	for _, g := range guests {
		why := takeover.NoRecordedStop + g.node().String()
		if !g.mayStop {
			return takeover.WaitFor(why, fmt.Errorf("exclusion: launch %v of node %v ran in launch %v of its guest, which is over, and nobody here knows whether the broker can prove that, by a recorded stop or a later start",
				g.daemons[0].Incarnation, g.node(), g.Launch.Launch))
		}
		if o, ok := open[g.VM]; ok {
			return takeover.WaitFor(why, fmt.Errorf("exclusion: the guest of node %v was started again, and nobody here knows whether the broker can prove the end of its launch %v or %v, by a recorded stop or a later start: no stop proves both",
				g.node(), o.Launch.Launch, g.Launch.Launch))
		}
		open[g.VM] = g.Target
	}
	return nil
}
