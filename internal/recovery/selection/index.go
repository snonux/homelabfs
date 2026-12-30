package selection

import "git.buetow.org/homelabfs/internal/journal/record"

// index has the evidence by the grant that it is about, in the order of the Input. Without it each slot would go through the
// evidence of all: a volume of 8,000 slots took minutes, longer than the controller of a takeover waits.
type index struct {
	of map[record.NormalRef]evidenceOf
}

// evidenceOf is what an Input says of one grant.
type evidenceOf struct {
	choices    []Choice
	adoptions  []Adoption
	selections []Selection
	result     bool // there is a result
}

func indexOf(in Input) index {
	x := index{of: make(map[record.NormalRef]evidenceOf, len(in.Choices))}
	add := func(grant record.NormalRef, change func(*evidenceOf)) {
		e := x.of[grant]
		change(&e)
		x.of[grant] = e
	}
	for _, c := range in.Choices {
		add(c.Grant, func(e *evidenceOf) { e.choices = append(e.choices, c) })
	}
	for _, a := range in.Adoptions {
		add(a.Grant, func(e *evidenceOf) { e.adoptions = append(e.adoptions, a) })
	}
	for _, s := range in.Selections {
		add(s.Grant, func(e *evidenceOf) { e.selections = append(e.selections, s) })
	}
	for _, r := range in.Results {
		add(r.Grant, func(e *evidenceOf) { e.result = true })
	}
	return x
}
