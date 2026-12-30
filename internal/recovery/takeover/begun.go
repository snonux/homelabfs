package takeover

// The launches that the two logs of a node know under an authority (docs/spec/Takeover/18-building-the-controller.md,
// "T19, the close", rules 3 and 4). The controller of the node reads them for C4, and its facts tell them to the other node.

import (
	"context"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Begun are the launches of every attempt of this node to end the authority over volume: its controller, its pair, and
// whom nodes told it of. asked is what the log of the asks has. Each log alone can have lost a directory that a
// person moved away; then the other one still names the pair.
func Begun(ctx context.Context, attempts *transition.Store, asked []participant.AskedAttempt, volume record.UUID, authority record.Hash) ([]record.Launch, error) {
	var out []record.Launch
	var ids []record.UUID
	for _, x := range asked {
		if x.Finds() { // else only the attempt log has its pair
			ids = append(ids, x.Attempt)
		}
		if !under(authority)(x.Found) {
			continue
		}
		if out = append(append(out, x.Found.Controller), x.Told...); x.Finds() {
			out = append(out, x.Found.Pair[:]...)
		}
	}
	began, err := attempts.Launches(ctx, volume, authority, ids...)
	return Distinct(append(out, began...)), err
}

// ReadBegun is Begun for a node whose controller has not opened the logs, so that nobody writes them. It writes nothing.
func ReadBegun(ctx context.Context, root participant.Root, attempts *transition.Store, cluster, volume record.UUID, authority record.Hash) ([]record.Launch, error) {
	asked, err := participant.ReadAsks(ctx, root, cluster)
	if err != nil {
		return nil, err
	}
	return Begun(ctx, attempts, asked, volume, authority)
}

// begun is Begun with the logs of this controller.
func (c *Controller) begun(ctx context.Context, volume record.UUID, authority record.Hash) ([]record.Launch, error) {
	asked, err := c.cfg.Asks.Attempts()
	if err != nil {
		return nil, err
	}
	return Begun(ctx, c.cfg.Attempts, asked, volume, authority)
}

// tells adds what the nodes of a look told of launches. The process has it at once, also from a command that was refused, and
// hands it to the next attempt.
func (c *Controller) tells(authority record.Hash, launches []record.Launch) {
	if c.told == nil {
		c.told = map[record.Hash][]record.Launch{}
	}
	c.told[authority] = Distinct(append(c.told[authority], launches...))
}

// keep syncs into the log of the asks what was told of launches, also before D1 has found all. A session that is over tells
// nobody any more, so the next attempt, and that of a later process, reads them there. Nothing is written for a launch that
// the attempt or old names anyway. A look without old came to no node.
func (a *Attempt) keep(ctx context.Context, old record.NormalAuthority) error {
	named := []record.Launch{old.Sequencer, old.OwnerPartner, a.c.self(), a.pair[0], a.pair[1]}
	news := slices.DeleteFunc(slices.Clone(a.c.told[a.cmd.Authority]), func(l record.Launch) bool { return slices.Contains(named, l) })
	if len(news) == 0 || len(old.Volumes) == 0 {
		return nil
	}
	if err := a.c.cfg.Asks.Begin(ctx, a.id, []record.UUID{old.Volumes[0].Volume}, []record.Hash{a.cmd.Authority}); err != nil {
		return err
	}
	return a.c.cfg.Asks.StoreTold(ctx, a.id, news)
}
