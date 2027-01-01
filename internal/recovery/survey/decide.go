package survey

import (
	"maps"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Attempt is what the reports are held against.
type Attempt struct {
	Authority record.NormalAuthority
	Promise   record.TransitionPromise
	Base      uint64 // the last slot that the predecessor's manifest installed
	Excluded  []record.Launch
	// Equivalents replace the reports of nodes that have none. Whoever hands them in has
	// verified their proof (S4). Those of LostSequencer and of LostPartner are held against the reports again.
	Equivalents []selection.Equivalent
	// NoOwnWrites: it is proven that the sequencer never had a client of its own nor ran a transaction under this authority: the
	// phase slots of one have the sequencer as their origin too. No disk but its own can show that. Without it only a partner that kept its RAM can stand for a lost sequencer.
	NoOwnWrites bool
	// Kept is what the journals of the pair have of the partner's memory (Kept), and never what a report says of it.
	Kept KeptWord
}

// Decide selects the cut, or says why there is none.
func Decide(a Attempt, reports []Report) (selection.Decision, error) {
	in, err := InputOf(a, reports)
	if err != nil {
		return selection.Decision{}, err
	}
	return selection.Select(in), nil
}

// InputOf joins the reports. One that does not count is left out as if it had not come,
// but what its journals prove against others stays. The same report twice counts once.
func InputOf(a Attempt, reports []Report) (selection.Input, error) {
	c, err := scopeOf(a.Authority)
	if err != nil {
		return selection.Input{}, err
	}
	in := selection.Input{Authority: c.hash, Base: a.Base, Admitted: a.Authority.Admitted, Excluded: a.Excluded, Equivalents: a.Equivalents, NoCopy: NoCopy(a.Authority)}
	in.Frontier.Through = a.Base
	var counted []Report
	reported := map[record.UUID]bool{}
	for i, r := range reports {
		if !slices.Contains(a.Authority.Admitted, r.Disk.Node) || repeated(reports[:i], r) {
			continue
		}
		in.Grants, in.Choices = append(in.Grants, r.grants...), append(in.Choices, r.choices...)
		in.Selections, in.Results = append(in.Selections, r.selections...), append(in.Results, r.results...)
		in.Sources = append(in.Sources, r.sources...)
		counted = append(counted, r)
		d := r.Disk
		if why := a.refuses(r); why != "" {
			d.Unread = why
		} else {
			reported[d.Node] = true
		}
		in.Disks = append(in.Disks, d)
		for _, c := range r.Records {
			in.Origins = append(in.Origins, c.Origin)
			if d.Unread == "" {
				in.Reports = append(in.Reports, selection.CloseReport{OriginCloseReport: c})
			}
		}
	}
	in.Adoptions = adoptions(counted)
	for _, e := range a.Equivalents {
		in.Origins = append(in.Origins, e.Missing)
		in.Frontier.Through = max(in.Frontier.Through, e.IssuedThrough)
	}
	for _, g := range in.Grants {
		in.Frontier.Through = max(in.Frontier.Through, g.Serial)
	}
	gone, beside := a.givenUp()
	switch {
	case !reported[a.Authority.Sequencer.Node]:
		a.withoutSequencer(&in, counted)
	case !reported[a.Authority.OwnerPartner.Node] || beside && !reported[gone]:
		a.withoutPartner(&in, counted)
	default:
		in.Frontier.Basis = selection.FrontierSurvey
	}
	return in, nil
}

// adoptions joins the sequencer's seals with the grants that they list, whoever's disk has
// either. One disk can have a grant in a fragment only.
func adoptions(reports []Report) (out []selection.Adoption) {
	grants := map[record.NormalRef]record.NormalGrant{}
	for _, r := range reports {
		maps.Copy(grants, r.slots)
	}
	seen := map[record.NormalRef]bool{}
	for _, r := range reports {
		for _, s := range r.seals {
			if seen[s.ref] {
				continue
			}
			seen[s.ref] = true
			for _, g := range s.Grants {
				if by, ok := record.AdoptionOfGrant(s.LifetimeSeal, g, grants[g]); ok {
					out = append(out, selection.Adoption{Grant: g, Slot: grants[g].Slot, By: by, Reports: s.Reports})
				}
			}
		}
	}
	return out
}

// repeated reports whether r came before, the same in everything.
func repeated(before []Report, r Report) bool {
	return slices.ContainsFunc(before, func(b Report) bool { return reflect.DeepEqual(b, r) })
}

// refuses says why r does not count as the report of its node.
func (a Attempt) refuses(r Report) string {
	if len(r.Records) == 0 {
		return "it has no close report"
	}
	for _, c := range r.Records {
		switch {
		case c.Origin.Node != r.Disk.Node || c.Reporter.Node != r.Disk.Node:
			return "a close report of another node"
		case !reflect.DeepEqual(c.Promise, a.Promise):
			return "the report is under another promise"
		case c.Origin != c.Reporter && !slices.Contains(a.Excluded, c.Origin):
			return "an old lifetime is not excluded"
		}
	}
	return ""
}
