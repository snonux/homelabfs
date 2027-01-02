package normalnode

import (
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// spare is the node that a takeover of a can take in (takeover.Command.Admit), zero for none: the one node that the registry of this start admits
// and a does not. The allowlist of the fence broker has to have its guest, or no later takeover could stop it: then the volume would have none.
func (n *Node) spare(a record.NormalAuthority) (node record.UUID) {
	if n.registry == nil || n.takeover == nil || n.takeover.fence == nil {
		return node
	}
	for _, t := range n.takeover.fence.allow.Targets {
		x, ok := n.registry.Node(t.Node)
		if !ok || x.Admission != cluster.Admitted || t.Cluster != a.Cluster || slices.Contains(a.Admitted, t.Node) {
			continue
		}
		if node.Valid() {
			return record.UUID{} // which one of two is nobody's guess
		}
		node = t.Node
	}
	return node
}
