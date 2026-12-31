package origintxn

import "git.buetow.org/homelabfs/internal/recovery/selection"

// decision is what the slots of one authority were chosen from, and each slot with how it was, also one that nobody chose.
type decision struct {
	in  selection.Input
	cut []selection.Slot
}

// LastDecided gives every slot of the last authority before the successor with how it was decided, and what that rests on: what the
// recovery record of a takeover names (docs/spec/Transactions/16-the-takeover-of-a-daemon.md, item 6). Nobody may change it.
func (r *Recovered) LastDecided() (selection.Input, []selection.Slot) { return r.last.in, r.last.cut }
