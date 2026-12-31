package exclusion

// A daemon of B or C that was started again in its guest (task ad5; docs/spec/Takeover/21-a-node-that-comes-back.md, "A daemon that was started
// again in its guest"). No stop can prove the end of the launch before: it would end the attempt too. The later launch can, by
// lifetime-exclusion.

import (
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// Ended implements takeover.Exclusion.
func (e *Excluder) Ended(ctx context.Context, a record.NormalAuthority, pair [2]record.Launch) ([]record.Launch, error) {
	runs, err := e.runs(ctx, a)
	if err != nil {
		return nil, takeover.WaitFor("discovery", err)
	}
	return e.ended(ctx, a, runs, pair)
}

// ended are the launches in the very guests in which the pair lives that the nodes of the pair call over, and that the join records know in that
// guest. A node is asked only if there is one. The sequencer is never among them, as no node of the pair was one: what it granted its followers
// is for a stop.
func (e *Excluder) ended(ctx context.Context, a record.NormalAuthority, runs []Run, pair [2]record.Launch) (out []record.Launch, _ error) {
	if e.cfg.Ended == nil {
		return nil, nil
	}
	for _, l := range pair {
		mine, ok := runOf(runs, l)
		if !ok || mine.Guest == (codec.Target{}) {
			continue
		}
		before := slices.DeleteFunc(slices.Clone(runs), func(r Run) bool {
			return r.Daemon.Node != l.Node || r.Daemon == l || r.Guest != mine.Guest || len(r.Views) > 0 || r.Daemon == a.Sequencer
		})
		if len(before) == 0 {
			continue
		}
		said, err := e.cfg.Ended(ctx, a, l.Node)
		if err != nil {
			return nil, takeover.WaitFor("discovery", fmt.Errorf("exclusion: whether the launches of node %v before %v are over is not known: %w", l.Node, l.Incarnation, err))
		}
		for _, r := range before {
			if s, ok := runOf(said, r.Daemon); ok && s.Guest == r.Guest {
				out = append(out, r.Daemon)
			}
		}
	}
	return out, nil
}
