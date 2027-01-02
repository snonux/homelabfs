package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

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

// checkFourthRegistry holds a daemon to checkFourthKeys as soon as its registry has four admitted nodes: a takeover can take the fourth one in at
// any time (slice 5), and then it is too late to see that a key of this node does not go with it.
func checkFourthRegistry(ctx context.Context, c Config, registry cluster.Loader) error {
	m, err := registry.Load(ctx)
	if err != nil {
		return err
	}
	n := 0
	for _, x := range m.Nodes {
		if x.Admission == cluster.Admitted {
			n++
		}
	}
	if n < 4 {
		return nil
	}
	return checkFourthKeys(c)
}

const spareUsage = "UUID of a fourth node of the static registry that this authority does not admit: its place is prepared, and takeover-start --admit can take it in later. The same keys are refused as with --d"

// spareNode is the value of --spare (docs/design/Fourth-node.md, slice 5), zero without it.
type spareNode struct{ id fsapi.UUID }

func (s *spareNode) String() string {
	if s == nil || s.count() == 0 {
		return ""
	}
	return s.id.String()
}

func (s *spareNode) Set(text string) (err error) {
	if s.count() != 0 {
		return errors.New("need one --spare")
	}
	s.id, err = fsapi.ParseUUID(text)
	return err
}

func (s spareNode) count() int {
	if s.id == (fsapi.UUID{}) {
		return 0
	}
	return 1
}

// in is nil without --spare, or if m admits the node.
func (s spareNode) in(m cluster.Config) error {
	if s.count() == 0 || slices.ContainsFunc(m.Nodes, func(n cluster.Node) bool { return n.ID == s.id && n.Admission == cluster.Admitted }) {
		return nil
	}
	return fmt.Errorf("--spare: node %s is not an admitted node of the static registry", s.id)
}

// beside: it is none of the nodes of the authority.
func (s spareNode) beside(launches []record.Launch) error {
	if s.count() != 0 && slices.ContainsFunc(launches, func(l record.Launch) bool { return l.Node == s.id }) {
		return fmt.Errorf("--spare: node %s is one of A, B and C", s.id)
	}
	return nil
}
