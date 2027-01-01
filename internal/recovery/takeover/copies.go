package takeover

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// NeedsCopies is what helps against an authority that KnowsCopies refuses.
const NeedsCopies = "none: the first version knows three nodes, each with a copy, and one more node without one"

// KnowsCopies is why a takeover of a can not be, nil if it can: a has to be over one volume with a copy at each of three nodes, A and B among them.
// A fourth node may be admitted, which keeps no copy (docs/design/Fourth-node.md, "What a takeover needs of D"). Nobody asks it for anything: it is
// excluded like the lost node, and what it was told is on the disks of the others. Of a transaction that is not shown, so beside one there is no fourth node.
func KnowsCopies(a record.NormalAuthority) error {
	if len(a.Volumes) != 1 {
		return fmt.Errorf("the closure has %d volumes", len(a.Volumes))
	}
	of := a.Volumes[0].Replicas
	has := func(n record.UUID) bool { return slices.Contains(of, n) && slices.Contains(a.Admitted, n) }
	if len(of) != 3 || len(a.Admitted) < 3 || len(a.Admitted) > 4 || slices.ContainsFunc(of, func(n record.UUID) bool { return !has(n) }) || !has(a.Sequencer.Node) || !has(a.OwnerPartner.Node) {
		return fmt.Errorf("%d nodes are admitted, and volume %s has %d copies", len(a.Admitted), a.Volumes[0].Volume, len(of))
	}
	if on, _ := a.Runs(); on && len(a.Admitted) > 3 {
		return fmt.Errorf("%d nodes are admitted, and the volume has transactions", len(a.Admitted))
	}
	return nil
}
