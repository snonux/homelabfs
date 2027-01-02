package daemoncli

import "errors"

// A first authority of four nodes (docs/design/Fourth-node.md, slice 1): authority-first --d. The fourth node is admitted, so it takes writes, and
// keeps no copy of the volume. What does not know such a node yet refuses it here, before the daemons have an authority.

const fourthUsage = "private daemon config (or identity file) of a fourth node, which takes writes and keeps no copy of the volume; the static registry has four nodes then, and the cluster has no transactions, and a mount only with all_origin_nfs_lab_takeover. Behind a takeover the fourth node serves its clients in its first start only"

// checkFourthKeys is for each of the four nodes, beside checkFirstKeys. Retirement and its checkpoints are shown with four nodes only as a part of
// what a takeover needs, and so is the lab mount (slice 4).
func checkFourthKeys(c Config) error {
	for _, k := range []struct {
		name string
		on   bool
	}{
		{"all_origin_transactions", c.AllOriginTransactions},
		{"all_origin_restored", c.AllOriginRestored}, {"all_origin_replica_resync", c.AllOriginReplicaResync},
	} {
		if k.on {
			return errors.New("a volume of four nodes cannot have " + k.name + " yet (docs/design/Fourth-node.md)")
		}
	}
	if c.AllOriginSnapshotHolder != "" {
		return errors.New("a volume of four nodes cannot have all_origin_snapshot_holder yet: a set of it would end CAPTURED and could not be restored (docs/design/Fourth-node.md)")
	}
	if hasLabNFSKey(c) && (!c.AllOriginNFSLab || !c.AllOriginNFSLabMount || !c.AllOriginNFSLabTakeover) {
		return errors.New("a volume of four nodes cannot have all_origin_nfs_lab or all_origin_nfs_lab_mount without all_origin_nfs_lab_takeover (docs/design/Fourth-node.md)")
	}
	if (c.AllOriginRetirement || c.AllOriginCheckpoints) && !c.AllOriginTakeover {
		return errors.New("a volume of four nodes cannot have all_origin_retirement or all_origin_checkpoints without all_origin_takeover (docs/design/Fourth-node.md)")
	}
	return nil
}
