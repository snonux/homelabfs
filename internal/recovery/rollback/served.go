package rollback

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// What a rollback gives up: how many slots, and under which authorities (docs/design/Rollback-in-the-daemon.md, "What is lost, and the word for it").

// Top is the highest slot of one authority that any statement names, and how many of its slots the set does not have.
type Top struct {
	Authority  record.Hash
	Slot, Lost uint64
}

// before gives the authorities that ended before h began, as far as the statements and etcd know. The files of a set of h have what is left of theirs.
func (p *planning) before(h record.Hash) map[record.Hash]bool {
	all := map[record.Hash]bool{}
	for next := []record.Hash{h}; len(next) > 0; next = next[1:] {
		add := func(more ...record.Hash) {
			for _, x := range more {
				if x != h && !all[x] {
					all[x], next = true, append(next, x)
				}
			}
		}
		for _, line := range p.lines() {
			if i := slices.Index(line, next[0]); i >= 0 {
				add(line[i+1:]...)
			}
		}
		if i := slices.Index(p.hashes, next[0]); i >= 0 && record.RestoredAuthority(p.ends[i]) {
			add(p.ends[i].FenceLineage...)
		}
	}
	return all
}

// lines are the takeovers that etcd and the nodes keep: the authorities one behind the other, the last one first.
func (p *planning) lines() [][]record.Hash {
	now := []record.Hash{p.agreed.Active}
	for _, text := range p.active.Activation.Lineage {
		if h, err := hashFrom(text); err == nil {
			now = append(now, h)
		}
	}
	all := [][]record.Hash(nil)
	if i := slices.Index(p.hashes, p.agreed.Active); i < 0 || !record.RestoredAuthority(p.ends[i]) { // that one names all that ended in no order
		all = append(all, now)
	}
	for _, s := range p.Statements {
		if k := s.Kept; k != nil {
			all = append(all, append([]record.Hash{k.Authority}, k.Lineage...))
		}
	}
	return all
}

// slots counts what is lost. Each authority counts its slots from 1. Of that of the set all behind the cut are lost. Of one before it nothing is, as
// the set has it. Of every other one all are, also those that an earlier rollback gave up already.
func (p *planning) slots() error {
	set := p.Checked.Cut.Selected.Slot
	had, tops := p.before(set.Authority), map[record.Hash]uint64{}
	for _, s := range p.Statements {
		for _, x := range s.Slots {
			tops[x.Authority] = max(tops[x.Authority], x.Slot)
		}
	}
	for h, slot := range tops {
		t := Top{Authority: h, Slot: slot, Lost: slot}
		switch {
		case h == set.Authority:
			t.Lost = slot - min(slot, set.Serial)
		case had[h]:
			t.Lost = 0
		}
		if t.Lost > math.MaxUint64-p.gives {
			return fmt.Errorf("%w: the statements name more slots than there can be", fsapi.Invalid)
		}
		p.gives += t.Lost
		p.agreed.Tops = append(p.agreed.Tops, t)
	}
	slices.SortFunc(p.agreed.Tops, func(a, b Top) int { return bytes.Compare(a.Authority[:], b.Authority[:]) })
	return nil
}

// restored are the recovery generations that a rollback made.
func (p *planning) restored() (all []record.UUID) {
	for _, a := range p.ends {
		if record.RestoredAuthority(a) {
			all = append(all, a.RecoveryGeneration)
		}
	}
	for _, s := range p.Statements {
		for _, l := range s.Losses {
			all = append(all, l.Generation)
		}
	}
	for _, r := range p.earlier {
		all = append(all, r.Attempt.Reserved[0].History.Generation)
	}
	return all
}

// behind says whether h took over a volume that began with a rollback, or a successor of one. A takeover keeps the generation.
func (p *planning) behind(h record.Hash) bool {
	if i := slices.Index(p.hashes, h); i >= 0 {
		return !record.RestoredAuthority(p.ends[i]) && slices.Contains(p.restored(), p.ends[i].RecoveryGeneration)
	}
	for _, line := range p.lines() {
		i := slices.Index(line, h)
		if i >= 0 && slices.ContainsFunc(line[i+1:], func(x record.Hash) bool {
			j := slices.Index(p.hashes, x)
			return j >= 0 && record.RestoredAuthority(p.ends[j])
		}) {
			return true
		}
	}
	return false
}

// formed: what may have served is lost with this plan. Under the authority of etcd, those that it followed and that of the set that is what a
// rollback is for, and the count of the slots tells how much. In a volume that began with a rollback each one that may have served needs a word of
// the operator, its successors too: whoever only begins again takes that volume for one that never was. So does one that etcd does not know. One that
// ended before that of the set needs none, as the set has its writes.
// That it served is seen by its formation or by a slot, and of a successor by etcd: it is activated only to serve.
func (p *planning) formed() error {
	known, had := p.lineage(), p.before(p.Checked.Cut.Selected.Slot.Authority)
	known[p.agreed.Active], known[p.Checked.Cut.Selected.Slot.Authority] = true, true
	at, all := map[record.Hash]record.UUID{}, []record.Hash(nil)
	for _, s := range p.Statements {
		for _, h := range s.Committed {
			if !slices.Contains(p.hashes, h) {
				return fmt.Errorf("%w: node %s has a formation under authority %x, which no statement has", fsapi.Stale, s.Node, h[:6])
			}
			at[h] = s.Node
			all = append(all, h)
		}
	}
	tops := map[record.Hash]uint64{}
	for _, t := range p.agreed.Tops {
		if t.Slot > 0 {
			tops[t.Authority] = t.Slot
			all = append(all, t.Authority)
		}
	}
	all = append(all, p.agreed.Active)
	asks := []string(nil)
	for _, h := range sorted(all) {
		i := slices.Index(p.hashes, h)
		if i < 0 && !known[h] && !had[h] {
			return fmt.Errorf("%w: something names slot %d of authority %s, and no statement has that one. A directory is missing", fsapi.NotFound, tops[h], hexOf(h))
		}
		node, formed := at[h]
		restored := i >= 0 && record.RestoredAuthority(p.ends[i])
		switch {
		case had[h], slices.Contains(p.Served, h), known[h] && !restored && !p.behind(h), restored && !formed && tops[h] == 0:
			continue
		case formed:
			asks = append(asks, fmt.Sprintf("a volume has formed under authority %s at node %s and may have served, up to slot %d as far as the statements know", hexOf(h), node, tops[h]))
		default:
			asks = append(asks, fmt.Sprintf("authority %s may have served, up to slot %d as far as the statements know", hexOf(h), tops[h]))
		}
	}
	if len(asks) > 0 {
		return fmt.Errorf("%w: %s. If a node of that volume is lost, take it over. If what was written under it behind the set shall be lost, name each one with --served", fsapi.Stale, strings.Join(asks, "; "))
	}
	for _, h := range p.Served {
		if !slices.Contains(p.hashes, h) && !slices.Contains(all, h) {
			return fmt.Errorf("%w: no statement has authority %x, which you say has served", fsapi.NotFound, h[:6])
		}
	}
	return nil
}
