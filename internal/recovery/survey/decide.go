package survey

import (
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
	// verified their proof (S4).
	Equivalents []selection.Equivalent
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
	if _, err := scopeOf(a.Authority); err != nil {
		return selection.Input{}, err
	}
	in := selection.Input{Base: a.Base, Admitted: a.Authority.Admitted, Excluded: a.Excluded, Equivalents: a.Equivalents}
	in.Frontier.Through = a.Base
	reported := map[record.UUID]bool{}
	for i, r := range reports {
		if !slices.Contains(a.Authority.Admitted, r.Disk.Node) || repeated(reports[:i], r) {
			continue
		}
		in.Grants, in.Choices = append(in.Grants, r.grants...), append(in.Choices, r.choices...)
		in.Selections, in.Results = append(in.Selections, r.selections...), append(in.Results, r.results...)
		in.Sources = append(in.Sources, r.sources...)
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
	for _, e := range a.Equivalents {
		in.Origins = append(in.Origins, e.Missing)
		in.Frontier.Through = max(in.Frontier.Through, e.IssuedThrough)
	}
	for _, g := range in.Grants {
		in.Frontier.Through = max(in.Frontier.Through, g.Serial)
	}
	if reported[a.Authority.Sequencer.Node] && reported[a.Authority.OwnerPartner.Node] {
		in.Frontier.Basis = selection.FrontierSurvey
	}
	return in, nil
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
