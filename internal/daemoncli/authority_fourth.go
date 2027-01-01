package daemoncli

import "errors"

// A first authority of four nodes (docs/design/Fourth-node.md, slice 1): authority-first --d. The fourth node is admitted, so it takes writes, and
// keeps no copy of the volume. What does not know such a node yet refuses it here, before the daemons have an authority.

const fourthUsage = "private daemon config (or identity file) of a fourth node, which takes writes and keeps no copy of the volume; the static registry has four nodes then, and the cluster has no takeover, no mount and no later start of a node"

var errFourthOrdered = errors.New("four nodes have no ordered formation yet, and so no restart and no takeover: leave out --ordered, or the fourth node (docs/design/Fourth-node.md)")

// checkFourthKeys is for each of the four nodes, beside checkFirstKeys.
func checkFourthKeys(c Config) error {
	for _, k := range []struct {
		name string
		on   bool
	}{
		{"all_origin_nfs_lab", c.AllOriginNFSLab}, {"all_origin_nfs_lab_mount", c.AllOriginNFSLabMount}, {"all_origin_retirement", c.AllOriginRetirement},
		{"all_origin_checkpoints", c.AllOriginCheckpoints}, {"all_origin_transactions", c.AllOriginTransactions}, {"all_origin_takeover", c.AllOriginTakeover},
	} {
		if k.on {
			return errors.New("a volume of four nodes cannot have " + k.name + " yet (docs/design/Fourth-node.md)")
		}
	}
	return nil
}
