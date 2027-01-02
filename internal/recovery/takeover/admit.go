package takeover

// A takeover that takes a node in (task n15; docs/design/Fourth-node.md, slice 5): the authority has three nodes, and the successor those and one
// more, which keeps no copy. Nobody asks that node for anything: it has no launch under the authority that ends, and the successor names none. It
// comes with the files of takeover-base, like a node on a new disk, and its first launch serves.

import (
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
)

const needsPlace = "nothing for this cluster if its place was not prepared: the static cluster file, the policy in etcd and the allowlist of the fence broker have to name the node since before the first start (authority-first --spare), and none of them is changed for it later. Else see to what that node has. The same command without --admit takes nobody in"

func (cmd Command) change() resolved.Change {
	return resolved.Change{Admit: cmd.Admit, CopyTo: cmd.CopyTo}
}

// copiesTo is what stands against moving the copy of the lost node. Nobody asks the node that gets it: behind the commit it comes as a node on a new
// disk does, and until it has all frames the volume has two copies, as behind every takeover.
func (l *lines) copiesTo(cmd Command, a record.NormalAuthority) {
	if cmd.CopyTo == (record.UUID{}) {
		return
	}
	if err := resolved.MayCopyTo(a, cmd.change()); err != nil {
		l.add(BlockCopyTo, "name the admitted node that keeps no copy, or one that the same command takes in (--admit), or give the command without --copy-to", "%v", err)
	}
}

// admits is what stands against taking node in. Both nodes of the pair check the successor by what they have themselves, and that would be behind
// the close, with the volume stopped. So each has to say before that it knows the node, and a build from before this says nothing.
func (l *lines) admits(node record.UUID, a record.NormalAuthority, pair ...Facts) {
	if node == (record.UUID{}) {
		return
	}
	if err := resolved.MayAdmit(a, node); err != nil {
		l.add(BlockAdmit, "give the command without --admit", "%v", err)
		return
	}
	for _, f := range pair {
		if f.Spare != node {
			l.add(BlockAdmit, needsPlace, "node %s has no place prepared for it (%s)", f.By.Node, spareOf(f.Spare))
		}
	}
}

// policyAdmits: nothing changes the policy of a cluster that runs, so one that does not name the node would stand against each later takeover
// (BlockSet). No policy, or none that can be read, is a line of its own.
func (l *lines) policyAdmits(node record.UUID, a record.NormalAuthority, e Etcd) {
	if node == (record.UUID{}) || e.Err != nil || e.Policy == nil || resolved.MayAdmit(a, node) != nil {
		return
	}
	if !sameNodes(admittedBy(e.Policy.Policy), append(slices.Clone(a.Admitted), node)) {
		l.add(BlockAdmit, needsPlace, "the policy in etcd has no place for node %s beside the nodes of the authority", node)
	}
}

func spareOf(n record.UUID) string {
	if n == (record.UUID{}) {
		return "it names no such node"
	}
	return "it names " + n.String()
}
