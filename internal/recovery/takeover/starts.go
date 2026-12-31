package takeover

// Whether both nodes of the pair have the start at which a survey would begin (docs/spec/Transactions/16-the-takeover-of-a-daemon.md, item
// 6). One node alone cannot say it: a node that lost its starts does not know which one the other noted as agreed.

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// NeedsStart is what helps against a StartGap.
const NeedsStart = "make the plan again, as a start can have come between the two looks. If this stays: a person, to see to the store of starts and to the journals of that node, whose own plan says why. Without that start it cannot be of the pair that goes on"

// StartGap is why S5 or L1 could not begin at the start that the two nodes come to. Node lacks Start; both are zero if the two do not
// come to one.
type StartGap struct {
	Node  record.UUID
	Start record.Hash // zero: the one that the authority began from
	Why   string
}

// StartGaps are those of a pair. Each of here and there is what one of them says, nil if it says nothing: what it lacks is a block of its
// own then.
func StartGaps(nodes [2]record.UUID, here, there *record.FactsStarts) (out []StartGap) {
	if here == nil || there == nil {
		return nil
	}
	at, err := survey.Later(here.Agreed, there.Agreed)
	if err != nil {
		return []StartGap{{Why: err.Error()}}
	}
	for i, s := range []*record.FactsStarts{here, there} {
		switch {
		case at == nil && s.NoBase:
			out = append(out, StartGap{nodes[i], record.Hash{}, fmt.Sprintf("node %s cannot begin at the start that this authority began from", nodes[i])})
		case at != nil && !slices.Contains(s.Kept, *at):
			out = append(out, StartGap{nodes[i], at.Digest, fmt.Sprintf("node %s cannot begin at the agreed start of slot %d (%x)", nodes[i], at.Serial, at.Digest[:4])})
		}
	}
	return out
}

func (l *lines) starts(here, there Facts) {
	for _, gap := range StartGaps([2]record.UUID{here.By.Node, there.By.Node}, here.Starts, there.Starts) {
		l.add(BlockTransaction, NeedsStart, "%s: behind C1 the takeover would end there, with the volume closed", gap.Why)
	}
	for _, f := range []Facts{here, there} {
		if on, _ := f.Authority.Runs(); on && f.Starts == nil && len(f.Blocks) == 0 && f.Asks >= record.AsksLast {
			l.add(BlockDiscovery, "see to what that node cannot read", "node %s does not say which starts it has", f.By.Node)
		}
	}
}
