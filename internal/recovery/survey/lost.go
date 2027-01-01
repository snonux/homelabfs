package survey

import (
	"errors"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

var (
	// ErrNotProven means that nothing stands for the report of a sequencer that is gone.
	ErrNotProven = errors.New("survey: what the lost sequencer did last is not proven")
	// ErrOwnWrites means that only its own clients are in the way: they can have been told of a write that no other disk has.
	ErrOwnWrites = fmt.Errorf("%w: its own clients can have been told of a write that only its disk has", ErrNotProven)
	// ErrOwnDenied means that Attempt.NoOwnWrites is wrong. Whatever else rests on that word can be wrong too.
	ErrOwnDenied = errors.New("survey: the lost sequencer is said to have had no clients of its own, and its owner partner holds or held a step of a write of one")
)

// LostSequencer proves what stands for the reports of the missing launches when the sequencer's disk never comes back (S4;
// docs/spec/Takeover/19-the-successor.md, "Without the disk of A"). said are the close reports of all the other nodes. The
// caller has excluded each launch in a.Excluded for good. InputOf holds the reports against the same rule again.
func LostSequencer(a Attempt, missing []record.Launch, said []record.OriginCloseReport) ([]selection.Equivalent, error) {
	var out []selection.Equivalent
	for _, l := range missing {
		if a.noCopy(l.Node) {
			out = append(out, selection.Equivalent{Missing: l, Proof: selection.FrontierNoCopy})
			continue
		}
		if l.Node != a.Authority.Sequencer.Node {
			return nil, fmt.Errorf("%w: launch %s of another node has no report either", ErrNotProven, l.Incarnation)
		}
		out = append(out, selection.Equivalent{Missing: l, Proof: selection.FrontierLostSequencer})
	}
	a.Equivalents = out
	own, err := a.lost(said)
	if err != nil {
		return nil, err
	}
	if own == selection.OwnUnknown {
		return nil, ErrOwnWrites
	}
	for i := range out {
		if out[i].Proof == selection.FrontierLostSequencer {
			out[i].Own = own
		}
	}
	return out, nil
}

// lost says why the reports do not prove that a grant which none of these disks has took no effect, or else what they say of
// the sequencer's own clients.
func (a Attempt) lost(said []record.OriginCloseReport) (selection.OwnWrites, error) {
	gone := a.Authority.Sequencer
	if !slices.ContainsFunc(a.Equivalents, func(e selection.Equivalent) bool {
		return e.Missing == gone && e.Proof == selection.FrontierLostSequencer
	}) {
		return 0, fmt.Errorf("%w: launch %s is not given up", ErrNotProven, gone.Incarnation)
	}
	for _, e := range a.Equivalents {
		if !slices.Contains(a.Excluded, e.Missing) {
			return 0, fmt.Errorf("%w: launch %s is not excluded", ErrNotProven, e.Missing.Incarnation)
		}
	}
	whole := map[record.UUID]bool{}
	own, denied := selection.OwnUnknown, false
	for _, r := range said {
		switch {
		case r.Origin.Node == gone.Node:
			return 0, fmt.Errorf("%w: its node has a report", ErrNotProven)
		case r.State == 1 || !reflect.DeepEqual(r.Promise, a.Promise):
			return 0, fmt.Errorf("%w: the report of node %s does not count", ErrNotProven, r.Origin.Node)
		}
		whole[r.Origin.Node] = true
		// Only this launch could accept a step of the sequencer's own writes, and it did so in its RAM. If it still lives, it
		// says that its RAM is lost only because it did.
		if r.Origin == a.Authority.OwnerPartner && r.Reporter == r.Origin {
			if denied = r.LostRAM; !denied {
				own = selection.OwnUnaccepted
			}
		}
	}
	if a.Kept.Whole {
		own = selection.OwnKept // also if there is nothing in it, and whatever became of the launch that wrote it
	}
	for _, n := range a.Authority.Admitted {
		if n != gone.Node && !whole[n] && !a.noCopy(n) {
			return 0, fmt.Errorf("%w: node %s has no report", ErrNotProven, n)
		}
	}
	switch {
	case a.NoOwnWrites && (denied || a.Kept.Frames > 0):
		return selection.OwnDenied, ErrOwnDenied
	case a.NoOwnWrites && !a.Kept.Whole:
		own = selection.OwnNone
	}
	return own, nil
}

// withoutSequencer gives in the basis of a lost sequencer if the reports that count prove it. The number of the last grant
// is the highest one that these disks have.
func (a Attempt) withoutSequencer(in *selection.Input, reports []Report) {
	var said []record.OriginCloseReport
	for _, r := range reports {
		if r.Disk.Node == a.Authority.Sequencer.Node || a.refuses(r) != "" {
			return
		}
		said = append(said, r.Records...)
	}
	own, err := a.lost(said)
	if err != nil && own != selection.OwnDenied {
		return
	}
	if own == selection.OwnKept { // this reader does not know what is in the set, so the slots of the sequencer's own wait
		own = selection.OwnUnknown
	}
	in.Frontier.Basis = selection.FrontierLostSequencer
	in.Lost = &selection.LostSequencer{Node: a.Authority.Sequencer.Node, Own: own}
	in.Equivalents = slices.Clone(in.Equivalents)
	for i := range in.Equivalents {
		in.Equivalents[i].IssuedThrough = in.Frontier.Through
	}
}
