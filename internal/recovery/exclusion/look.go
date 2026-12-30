package exclusion

import (
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// Look is takeover.Exclusion.Look: C3 for pair as it would begin now, up to its first question. Behind D3 the two nodes stay stopped
// for good, so what cannot be fenced has to be found before. A launch beside the pair counts as open, though its own answer to C2 may
// still close it: none can have given that for an attempt that has not begun.
func (e *Excluder) Look(ctx context.Context, a record.NormalAuthority, pair [2]record.Launch) error {
	runs, err := e.runs(ctx, a)
	if err != nil {
		return takeover.WaitFor("discovery", err)
	}
	c := takeover.Case{Authority: a, Pair: pair}
	for _, r := range runs {
		if r.Daemon != pair[0] && r.Daemon != pair[1] {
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
	return nil
}
