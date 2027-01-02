package exclusion

// Who ran under the authority, and in which launch of which guest.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// runs are those of Config, each launch once, and only if nothing says that one is missing.
func (e *Excluder) runs(ctx context.Context, a record.NormalAuthority, pair [2]record.Launch) ([]Run, error) {
	told, err := e.cfg.Runs(ctx, a, pair)
	if err != nil {
		return nil, fmt.Errorf("exclusion: which launches ran is not known: %w", err)
	}
	var out []Run
	for _, r := range told {
		if err := e.checkRun(a, r); err != nil {
			return nil, err
		}
		i := slices.IndexFunc(out, func(o Run) bool { return o.Daemon == r.Daemon })
		if i < 0 {
			out = append(out, r)
			continue
		}
		// Two records of one launch: what either says that it had counts, and a guest only if both name the same one.
		if out[i].Guest != r.Guest {
			out[i].Guest = codec.Target{}
		}
		out[i].Generations = append(slices.Clone(out[i].Generations), r.Generations...)
		out[i].Views = append(slices.Clone(out[i].Views), r.Views...)
	}
	wrote, err := e.cfg.Creators(ctx, a)
	if err != nil {
		return nil, fmt.Errorf("exclusion: who wrote the journals is not known: %w", err)
	}
	for _, l := range append([]record.Launch{a.Sequencer, a.OwnerPartner}, wrote...) {
		if _, ok := runOf(out, l); !ok {
			return nil, fmt.Errorf("exclusion: launch %v of node %v had rights, and no record says so: others can be missing", l.Incarnation, l.Node)
		}
	}
	return out, nil
}

func (e *Excluder) checkRun(a record.NormalAuthority, r Run) error {
	if !r.Daemon.Incarnation.Valid() || !slices.Contains(a.Admitted, r.Daemon.Node) {
		return fmt.Errorf("exclusion: launch %v is not of a node of the authority, %v", r.Daemon.Incarnation, r.Daemon.Node)
	}
	if r.Guest != (codec.Target{}) && (r.Guest.Launch.Node != r.Daemon.Node || !r.Guest.Launch.Incarnation.Valid() || !r.Guest.Launch.Launch.Valid() || !e.enrolled(r.Guest)) {
		return fmt.Errorf("exclusion: the join record of launch %v names no enrolled guest of node %v", r.Daemon.Incarnation, r.Daemon.Node)
	}
	return nil
}

func runOf(runs []Run, l record.Launch) (Run, bool) {
	i := slices.IndexFunc(runs, func(r Run) bool { return r.Daemon == l })
	if i < 0 {
		return Run{}, false
	}
	return runs[i], true
}

// Domains implements takeover.Exclusion.
func (e *Excluder) Domains(ctx context.Context, a record.NormalAuthority, pair [2]record.Launch) ([]fence.Domain, error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return nil, err
	}
	runs, err := e.runs(ctx, a, pair)
	if err != nil {
		return nil, err
	}
	var out []fence.Domain
	for _, r := range runs {
		for _, k := range participant.Rights(a, hash, r.Daemon) {
			out = append(out, fence.Domain{Key: k})
		}
		for _, v := range r.Views {
			d := fence.Domain{Key: fence.Key{Kind: fence.View, Launch: r.Daemon, View: v.ID, Predecessor: hash}, Mounted: v.Mounted}
			if i := slices.IndexFunc(out, func(o fence.Domain) bool { return o.Key == d.Key }); i >= 0 {
				out[i].Mounted = out[i].Mounted || d.Mounted
				continue
			}
			out = append(out, d)
		}
	}
	return out, nil
}

// guest is one launch of a guest that has to have ended, with all that any daemon launch in it had: a stop ends all of it.
type guest struct {
	codec.Target
	daemons            []record.Launch // those that are open
	generations, views []record.UUID
	joined             []codec.Target // the launches of this guest that a join record names
	again              bool           // the question is that of I5
	mayStop            bool           // else the broker is only asked for what it recorded
}

func (g guest) node() record.UUID { return g.Launch.Node }

func waitClose(node record.UUID, format string, args ...any) error {
	return takeover.WaitFor("close:"+node.String(), fmt.Errorf(format, args...))
}

// waitCommand is waitClose where this attempt asks nobody any more, whatever a broker could say by now.
func waitCommand(node record.UUID, format string, args ...any) error {
	return takeover.WaitFor(takeover.NewCommand+node.String(), fmt.Errorf(format, args...))
}

// guests are the guest launches behind c.Open. A launch that no stop can ever close is a wait before anything is asked: no
// guest is stopped for an attempt that cannot go on.
func (e *Excluder) guests(ctx context.Context, c takeover.Case) ([]guest, error) {
	runs, err := e.runs(ctx, c.Authority, c.Pair)
	if err != nil {
		return nil, takeover.WaitFor("discovery", err)
	}
	return guestsOf(runs, c)
}

func guestsOf(runs []Run, c takeover.Case) ([]guest, error) {
	for _, l := range c.Pair {
		if r, ok := runOf(runs, l); !ok || r.Guest == (codec.Target{}) {
			return nil, waitClose(l.Node, "exclusion: no join record says in which guest the living launch %v of node %v runs, so a stop could end it", l.Incarnation, l.Node)
		}
	}
	var out []guest
	for _, d := range c.Open {
		r, ok := runOf(runs, d.Launch)
		if !ok {
			return nil, takeover.WaitFor("discovery", fmt.Errorf("exclusion: launch %v of node %v is not known any more", d.Launch.Incarnation, d.Launch.Node))
		}
		if r.Guest == (codec.Target{}) {
			return nil, waitClose(d.Launch.Node, "exclusion: launch %v of node %v has no join record, or two that differ", d.Launch.Incarnation, d.Launch.Node)
		}
		i := slices.IndexFunc(out, func(g guest) bool { return g.Target == r.Guest })
		if i < 0 {
			out = append(out, whole(runs, r.Guest))
			i = len(out) - 1
		}
		if !slices.Contains(out[i].daemons, d.Launch) {
			out[i].daemons = append(out[i].daemons, d.Launch)
		}
	}
	return out, spare(out, runs, c.Pair)
}

// whole is what all daemon launches of a guest launch had.
func whole(runs []Run, t codec.Target) guest {
	g := guest{Target: t, mayStop: true}
	for _, r := range runs {
		if r.Guest.VM == t.VM {
			g.joined = append(g.joined, r.Guest)
		}
		if r.Guest != t {
			continue
		}
		g.generations = append(g.generations, r.Generations...)
		for _, v := range r.Views {
			g.views = append(g.views, v.ID)
		}
	}
	g.generations, g.views = distinct(g.generations), distinct(g.views)
	return g
}

func distinct(ids []record.UUID) []record.UUID {
	out := slices.Clone(ids)
	slices.SortFunc(out, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	return slices.Compact(out)
}

// spare keeps the pair out of it. A launch in the very guest in which the pair lives that its node does not call over (Ended) cannot be proven to
// have ended: the stop would end the attempt. One in an earlier launch of such a guest can only be a stop that is recorded already.
func spare(guests []guest, runs []Run, pair [2]record.Launch) error {
	for _, l := range pair {
		r, _ := runOf(runs, l)
		for i, g := range guests {
			if g.VM != r.Guest.VM && g.node() != l.Node {
				continue
			}
			if guests[i].mayStop = false; g.Target == r.Guest {
				return waitCommand(l.Node, "exclusion: launch %v of node %v is open, and it ran in the guest in which the pair of the attempt lives: only a stop of that guest or its start in another launch closes it, and then another attempt",
					g.daemons[0].Incarnation, l.Node)
			}
		}
	}
	return nil
}

var errNoProof = errors.New("exclusion: this proves nothing")
