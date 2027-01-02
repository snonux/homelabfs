package rollback

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/loss"
)

// Launches of which no directory can be shut any more: their disk is lost. There are three ways to know that they are over
// (docs/design/Rollback-in-the-daemon.md, "A disk that is lost").

// naming is one place where a launch stands. under is the authority that names it or that it joined, and zero if that is not known.
type naming struct {
	launch record.Launch
	under  record.Hash
}

func (p *planning) name(under record.Hash, all ...record.Launch) {
	for _, l := range all {
		p.names = append(p.names, naming{l, under})
	}
}

func hashFrom(text string) (h record.Hash, err error) {
	raw, err := hex.DecodeString(text)
	if err != nil || copy(h[:], raw) != len(h) || hexOf(h) != text {
		return h, fmt.Errorf("%w: etcd names authority %q", fsapi.Invalid, text)
	}
	return h, nil
}

// lineage are the authorities that ended before the active one began. Etcd has the last of them. The nodes keep the others with exactly this activation,
// and a restored authority names its own.
func (p *planning) lineage() map[record.Hash]bool {
	all, a := map[record.Hash]bool{}, p.active.Activation
	for _, text := range a.Lineage {
		if h, err := hashFrom(text); err == nil {
			all[h] = true
		}
	}
	for _, s := range p.Statements {
		k := s.Kept
		if k == nil || k.Authority != p.agreed.Active || k.Attempt != a.Attempt || hexOf(k.Manifest) != a.Manifest || k.Revision != uint64(p.active.Revision) || //nolint:gosec // above 0
			coord.Launch(k.Sequencer) != a.Sequencer || coord.Launch(k.Partner) != a.Partner || len(k.Lineage) == 0 || !all[k.Lineage[0]] {
			continue
		}
		for _, h := range k.Lineage {
			all[h] = true
		}
	}
	ends := slices.Clone(p.ends) // the later ones first, as they name earlier ones
	slices.SortStableFunc(ends, func(x, y record.NormalAuthority) int { return cmp.Compare(y.Volumes[0].Epoch, x.Volumes[0].Epoch) })
	for _, x := range ends {
		h, err := record.NormalAuthorityHash(x)
		if err != nil || !record.RestoredAuthority(x) || h != p.agreed.Active && !all[h] {
			continue
		}
		for _, before := range x.FenceLineage {
			all[before] = true
		}
	}
	return all
}

// fenced looks at each launch that something names and no directory has. It is over if all that names it ended before the active authority: a takeover
// commits only once every launch of its predecessor is closed, and a rollback only once each is excluded. Any other one is refused.
func (p *planning) fenced() error {
	before, over := p.lineage(), map[record.Launch]bool{}
	for _, n := range p.names {
		l := n.launch
		if slices.ContainsFunc(p.agreed.Directories, func(d Directory) bool { return d.has(l) }) {
			continue
		}
		if n.under == p.agreed.Active || !before[n.under] {
			why := "an authority that did not end before the active one"
			switch n.under {
			case p.agreed.Active:
				why = "the active authority. If its disk is lost, take the volume over first. If no takeover can begin any more, give that one node with --gone"
			case record.Hash{}:
				why = "a journal of an unknown authority, or an earlier rollback that was not committed"
			}
			return fmt.Errorf("%w: no statement has launch %s of node %s, and it stands in %s. Its directory is missing, and without it there is no proof that it has ended", fsapi.NotFound, l.Incarnation, l.Node, why)
		}
		over[l] = true
	}
	for l := range over {
		p.agreed.Fenced = append(p.agreed.Fenced, l)
	}
	slices.SortFunc(p.agreed.Fenced, func(x, y record.Launch) int {
		return cmp.Or(bytes.Compare(x.Node[:], y.Node[:]), bytes.Compare(x.Incarnation[:], y.Incarnation[:]))
	})
	return nil
}

// wrote names the launches that wrote the journals of which a statement knows the last frame.
func (p *planning) wrote() {
	for _, x := range p.creators {
		under := record.Hash{}
		for i, a := range p.ends {
			if Wrote(a, x.Stream) {
				under = p.hashes[i]
			}
		}
		p.name(under, x.Last.Creator)
	}
}

// vanished takes the word of a person that the disk of one node is gone, where no earlier rollback named its directory: another launch ended as well, and
// no takeover can begin any more. Such a launch is over if the sequencer is, of each authority that names it and did not end before: every commit and
// every read goes through that one launch, and its directory is here and gets shut. To take the volume over takes the disks of two nodes, and the
// two that are left get shut. So nothing else of the other two may be gone.
func (p *planning) vanished() error {
	if (p.Gone == record.UUID{}) || len(p.Replaced.Plan) > 0 {
		return nil
	}
	switch {
	case !slices.Contains(p.set.Admitted, p.Gone):
		return fmt.Errorf("%w: node %s is none of this volume", fsapi.NotFound, p.Gone)
	case len(p.earlier) > 0: // one that only a mark knows, as etcd is an older one, has no plan to compare. Its new directories need their statements all the same
		return fmt.Errorf("%w: this plan supersedes a rollback. Give the plan of that one too, which says what was on the disk of node %s", fsapi.Invalid, p.Gone)
	}
	here := func(l record.Launch) bool {
		return slices.ContainsFunc(p.agreed.Directories, func(d Directory) bool { return !d.gone() && d.has(l) })
	}
	before, lost := p.lineage(), map[record.Launch]bool{}
	for _, n := range p.names {
		if n.launch.Node != p.Gone || here(n.launch) || n.under != p.agreed.Active && before[n.under] { // fenced knows those of a takeover
			continue
		}
		i := slices.Index(p.hashes, n.under)
		if i < 0 {
			return fmt.Errorf("%w: launch %s of node %s stands in a journal of an authority that no statement has. Nobody knows who could have served with it", fsapi.NotFound, n.launch.Incarnation, n.launch.Node)
		}
		if s := p.ends[i].Sequencer; !here(s) {
			return fmt.Errorf("%w: launch %s of node %s is the sequencer of authority %x, and no statement has it. Only behind its end the disk of node %s can be given up", fsapi.NotFound, s.Incarnation, s.Node, n.under[:6], p.Gone)
		}
		lost[n.launch] = true
	}
	if len(lost) == 0 {
		return fmt.Errorf("%w: each launch of node %s that could still have a right is in a statement, so nothing of it is gone", fsapi.NotFound, p.Gone)
	}
	d := Directory{Node: p.Gone, Gone: p.agreed.Active, Uncounted: true}
	for l := range lost {
		d.Launches = append(d.Launches, l.Incarnation)
	}
	d.Launches = ascending(d.Launches)
	p.agreed.Directories = append(p.agreed.Directories, d)
	return nil
}

func (p *planning) isGone(whole record.Hash) bool {
	return slices.ContainsFunc(p.agreed.Directories, func(d Directory) bool { return d.gone() && d.Whole == whole })
}

// lost takes the word of a person that the directories of one node are gone, which the plan before this one named. (Without such a plan see vanished.) Behind its L2 a takeover is refused,
// so nothing else would ever end its hold. A directory that is there has a newer statement, or none is needed.
func (p *planning) lost() error {
	if (p.Gone == record.UUID{}) || len(p.Replaced.Plan) == 0 {
		return nil
	}
	plan, err := loss.DecodePlan(p.Replaced.Plan)
	if err != nil {
		return fmt.Errorf("the superseded plan: %w", err)
	}
	named, digest := sum(p.Replaced.Terms), sum(p.Replaced.Plan)
	if plan.Terms != named {
		return fmt.Errorf("%w: the superseded plan is for other terms", fsapi.Stale)
	}
	g, err := DecodeAgreed(p.Replaced.Terms)
	if err != nil {
		return fmt.Errorf("the superseded plan: %w", err)
	}
	i := slices.IndexFunc(p.earlier, func(r coord.Rollback) bool {
		return r.Loss.Transition == plan.Transition && r.Loss.Plan == hexOf(digest)
	})
	switch {
	case i < 0:
		return fmt.Errorf("%w: etcd does not have the superseded plan %s, or this plan does not name it with its transition %s. Only behind its L2 a directory can be given up", fsapi.NotFound, hexOf(digest), plan.Transition)
	case p.earlier[i].State == coord.RollbackSuperseded:
		return fmt.Errorf("%w: rollback %s was superseded itself. Give the plan of the last one", fsapi.Stale, plan.Transition)
	}
	found := false
	give := func(d Directory) {
		found, d.Gone = true, digest
		p.agreed.Directories = append(p.agreed.Directories, d)
	}
	for i, d := range p.agreed.Directories {
		if d.Node == p.Gone && slices.ContainsFunc(g.Directories, func(x Directory) bool { return x.Node == d.Node && x.Whole == d.Whole }) {
			found, p.agreed.Directories[i].Gone = true, digest
		}
	}
	for _, d := range g.Directories { // one that was gone for the plan before as well, and never had a statement
		if d.Node == p.Gone && d.gone() && d.Whole == (record.Hash{}) {
			give(d)
		}
	}
	for _, l := range g.Terms.Launches {
		if l.Node != p.Gone || slices.ContainsFunc(p.agreed.Directories, func(d Directory) bool { return slices.Contains(d.Launches, l.Incarnation) }) {
			continue
		}
		if p.earlier[i].State == coord.RollbackCommitted { // then it can have formed and served, and nobody else needs to know
			return fmt.Errorf("%w: rollback %s was committed, and no statement has launch %s of node %s, a daemon that it named. It may have served: take the volume over", fsapi.Unsupported, plan.Transition, l.Incarnation, l.Node)
		}
		give(Directory{Node: l.Node, Launches: []record.UUID{l.Incarnation}})
	}
	if !found {
		return fmt.Errorf("%w: no statement of node %s is one that the superseded plan had. Give that one for the directory that is gone", fsapi.NotFound, p.Gone)
	}
	return nil
}
