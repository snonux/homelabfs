package takeover

// Launches of B and C that ended before the ones of the pair (docs/spec/Takeover/21-a-node-that-comes-back.md, "A daemon that was started again in
// its guest").

import (
	"context"
	"errors"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// withEnded adds to own, the answers of the pair that count, those for the launches before them. The promise of C2 binds the
// node, and such a launch has no process any more: so it is as quiet as the one that answers. The gate of a sequencer has a frontier that only itself knows, and is
// never among them. A close that is in the log is taken from there, and its node is not asked again.
func (a *Attempt) withEnded(ctx context.Context, inventory []fence.Domain, own []fence.Reply) ([]fence.Reply, error) {
	ended := a.c.cfg.Close.Exclusion.Ended
	open := func(l record.Launch) bool {
		_, whole := answersOf(l, inventory, own)
		return !whole && !slices.Contains(a.seen.pair[:], l) && slices.ContainsFunc(a.seen.pair[:], func(p record.Launch) bool { return p.Node == l.Node })
	}
	launches := slices.DeleteFunc(launchesOf(inventory), func(l record.Launch) bool { return !open(l) })
	if ended == nil || len(launches) == 0 {
		return own, nil
	}
	closed, err := a.c.cfg.Asks.Closed(a.id)
	if err != nil {
		return nil, err
	}
	cooperative := func(k fence.Key) bool {
		return slices.ContainsFunc(closed, func(c fence.Completion) bool { return c.Domain == k && c.Method == fence.Cooperative })
	}
	var over []record.Launch
	asked := false
	for _, l := range launches {
		if !slices.ContainsFunc(inventory, func(d fence.Domain) bool { return d.Launch == l && !cooperative(d.Key) }) {
			over = append(over, l)
			continue
		}
		if asked {
			continue
		}
		asked = true
		said, err := ended(ctx, a.seen.authority, a.seen.pair)
		if err != nil {
			return nil, err
		}
		over = append(over, said...)
	}
	promises, err := a.decoded()
	if err != nil {
		return nil, err
	}
	for _, d := range inventory {
		if !slices.Contains(launches, d.Launch) || !slices.Contains(over, d.Launch) || d.Kind != fence.OriginChoice && d.Kind != fence.PartnerMemory {
			continue
		}
		i := slices.IndexFunc(promises, func(p record.TransitionPromise) bool { return p.PredecessorAuthority == d.Predecessor })
		if i < 0 {
			return nil, errors.New("takeover: a launch that ended is of no predecessor of the attempt")
		}
		raw, err := record.EncodeTransitionPromise(promises[i])
		if err != nil {
			return nil, err
		}
		own = append(own, fence.Reply{Domain: d.Key, Answer: fence.AnswerClosed, Promise: raw})
	}
	return own, nil
}
