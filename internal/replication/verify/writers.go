package verify

import (
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Who may have written the frames of an origin in a slot. A's own verifier asks the
// Adoption that its seal made. One with journals has none: it lets a later launch of the
// node pass here, and checkSuccessor then proves it from the seal in A's stream.

func (v *Verifier) mayStage(f *facts, creator record.Launch) bool {
	if v.journals == nil {
		return f.adopted.Stages(f.grant.Slot, f.grant.OriginLaunch, creator)
	}
	return creator == f.grant.OriginLaunch || creator == f.selection.Choice.Creator
}

func (v *Verifier) mayChoose(g logicalview.Stage, f *facts, s record.SlotSelection) bool {
	if v.journals == nil {
		return f.adopted.Chooses(g.Slot, g.OriginLaunch, s.Choice.Creator, s.Outcome)
	}
	return s.Choice.Creator == g.OriginLaunch || s.Outcome == outcomeNoEffect && v.finishes(g, s.Choice)
}

// mayEnd: who declined in the place of an earlier launch writes the result too.
func (v *Verifier) mayEnd(g logicalview.Stage, f *facts, ref record.NormalRef) bool {
	if v.journals == nil {
		return f.adopted.Ends(g.Slot, g.OriginLaunch, ref.Creator)
	}
	choice := f.selection.Choice.Creator
	return ref.Creator == choice || choice == g.OriginLaunch && v.finishes(g, ref)
}

func (v *Verifier) mayHold(g logicalview.Stage, f *facts, holder, creator, ends record.Launch) bool {
	if v.journals == nil {
		return f.adopted.Holds(g.Slot, g.OriginLaunch, holder)
	}
	return holder == creator || holder == ends
}
