package survey

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// ErrPair: this disk does not have yet what the two nodes of a takeover have in common behind S2.
var ErrPair = errors.New("survey: this disk does not have the survey of both nodes")

// Said is what the disk of a node says outside of its journals. Its report does not have it, so the controller brings
// it (record.ReportHoldings).
type Said struct {
	Statements []selection.Statement
	Selected   uint64
}

// Pair gives the disks of both nodes of a takeover as either of them has them behind S2 (task ad5, T8b): from d, its own
// disk, with its own report and the one that it keeps of the other node, and what the other disk says beside its
// journals. Both nodes get the same, in the order of their IDs. Both reports are sealed again from what is here, so a
// copy that is not what the other node reported is an error and never a shorter history.
func Pair(a record.NormalAuthority, d Disk, own, other Set, said Said) (disks []Disk, reports []Report, err error) {
	if own.Reporter().Node != d.Reporter.Node || other.Reporter().Node == own.Reporter().Node {
		return nil, nil, fmt.Errorf("%w: these are not the reports of this node and of another one", ErrInput)
	}
	if own.Unknown() || other.Unknown() || d.Mark != "" || d.Unread != "" {
		return nil, nil, fmt.Errorf("%w: a disk has a mark or was not read whole (%s%s)", ErrPair, d.Mark, d.Unread)
	}
	journals, err := shared(d.Journals, own, other)
	if err != nil {
		return nil, nil, err
	}
	for _, x := range []struct {
		set  Set
		said Said
	}{{own, Said{d.Statements, d.Selected}}, {other, said}} {
		it := Disk{Reporter: x.set.Reporter(), LostRAM: x.set.Records[0].LostRAM, Journals: journals, Statements: x.said.Statements, Selected: x.said.Selected}
		for _, r := range x.set.Records {
			it.Lifetimes = append(it.Lifetimes, r.Origin)
		}
		r, err := x.set.Confirm(a, it)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: node %s: %w", ErrPair, it.Reporter.Node, err)
		}
		disks, reports = append(disks, it), append(reports, r)
	}
	if compareID(disks[0].Reporter.Node, disks[1].Reporter.Node) > 0 {
		slices.Reverse(disks)
		slices.Reverse(reports)
	}
	return disks, reports, nil
}

// shared are the journals that both nodes have: those of each up to its report, and every copy of anybody else's. One
// that is empty at its own node has no copy, so its report brings it in.
func shared(all []Journal, sets ...Set) (out []Journal, err error) {
	for _, j := range all {
		i := slices.IndexFunc(sets, func(s Set) bool { return s.Reporter().Node == j.Stream.Origin })
		named := true
		if i >= 0 {
			if j, named, err = sets[i].cut(j); err != nil {
				return nil, err
			}
		}
		if named {
			out = append(out, j)
		}
	}
	for _, s := range sets {
		for _, r := range s.Records {
			for _, f := range r.Frontiers {
				if f.Durable == 0 && !slices.ContainsFunc(out, func(j Journal) bool { return j.Stream == f.Stream }) {
					out = append(out, Journal{Stream: f.Stream})
				}
			}
		}
	}
	slices.SortFunc(out, func(x, y Journal) int {
		return cmp.Or(compareID(x.Stream.Origin, y.Stream.Origin), compareID(x.Stream.Journal, y.Stream.Journal), compareID(x.Stream.Volume, y.Stream.Volume))
	})
	return out, nil
}

func compareID(x, y record.UUID) int { return slices.Compare(x[:], y[:]) }
