package survey

import (
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// LostPartner proves what stands for the reports of the missing launches when the owner partner is lost and the sequencer lives, still
// in the launch that the authority names (docs/spec/Takeover/23-a-new-partner.md, "The survey"). said are the close reports of all the
// other nodes. The caller has excluded each launch in a.Excluded for good. InputOf holds the reports against the same rule again.
func LostPartner(a Attempt, missing []record.Launch, said []record.OriginCloseReport) ([]selection.Equivalent, error) {
	a.Equivalents = nil
	for _, l := range missing {
		proof := selection.FrontierLostPartner
		if a.noCopy(l.Node) {
			proof = selection.FrontierNoCopy
		}
		a.Equivalents = append(a.Equivalents, selection.Equivalent{Missing: l, Proof: proof})
	}
	if err := a.lostPartner(said); err != nil {
		return nil, err
	}
	return a.Equivalents, nil
}

// lostPartner says why the reports do not prove that a slot of the partner's which is not selected, and of which none of these disks
// has the choice, was promised to nobody. nil: they do. It is no other with transactions: what the partner accepted of the sequencer's own work
// was durable in the journal of the sequencer before it was sent, and that one is here.
func (a Attempt) lostPartner(said []record.OriginCloseReport) error {
	gone, sequencer := a.Authority.OwnerPartner, a.Authority.Sequencer
	given := false
	for _, e := range a.Equivalents {
		switch {
		case e.Proof == selection.FrontierNoCopy && a.noCopy(e.Missing.Node) && slices.Contains(a.Excluded, e.Missing):
			continue
		case e.Missing.Node != gone.Node || e.Proof != selection.FrontierLostPartner:
			return fmt.Errorf("%w: launch %s of another node has no report either", ErrNotProven, e.Missing.Incarnation)
		case !slices.Contains(a.Excluded, e.Missing):
			return fmt.Errorf("%w: launch %s is not excluded", ErrNotProven, e.Missing.Incarnation)
		}
		given = given || e.Missing == gone
	}
	if !given {
		return fmt.Errorf("%w: launch %s is not given up", ErrNotProven, gone.Incarnation)
	}
	whole, lives := map[record.UUID]bool{}, false
	for _, r := range said {
		switch {
		case r.Origin.Node == gone.Node:
			return fmt.Errorf("%w: its node has a report", ErrNotProven)
		case r.State == 1 || !reflect.DeepEqual(r.Promise, a.Promise):
			return fmt.Errorf("%w: the report of node %s does not count", ErrNotProven, r.Origin.Node)
		}
		whole[r.Origin.Node] = true
		lives = lives || r.Origin == sequencer && r.Reporter == sequencer
	}
	for _, n := range a.Authority.Admitted {
		if n != gone.Node && !whole[n] && !a.noCopy(n) {
			return fmt.Errorf("%w: node %s has no report", ErrNotProven, n)
		}
	}
	if !lives { // a later launch of it does not know what the one before gave out from its memory
		return fmt.Errorf("%w: launch %s of the sequencer does not report itself", ErrNotProven, sequencer.Incarnation)
	}
	return nil
}

// withoutPartner gives in the basis of a lost partner if the reports that count prove it. This reader does not know the slots of a
// transaction, so with them it proves nothing: origintxn has the same rule.
func (a Attempt) withoutPartner(in *selection.Input, reports []Report) {
	if on, _ := a.Authority.Runs(); on {
		return
	}
	var said []record.OriginCloseReport
	for _, r := range reports {
		if r.Disk.Node == a.Authority.OwnerPartner.Node || a.refuses(r) != "" {
			return
		}
		said = append(said, r.Records...)
	}
	if a.lostPartner(said) != nil {
		return
	}
	in.Frontier.Basis, in.LostPartner = selection.FrontierLostPartner, &a.Authority.OwnerPartner.Node
	in.Equivalents = slices.Clone(in.Equivalents)
	for i := range in.Equivalents {
		in.Equivalents[i].IssuedThrough = in.Frontier.Through
	}
}
