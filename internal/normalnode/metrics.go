package normalnode

import (
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// MetricsObservation is what the metrics sampler (task p15) reads from the
// node for one volume. Origins is S of the installed authority, or nil.
// Recovery is nil without readiness gating; with it, a volume that no
// installed authority names and a closure without a reported status read as
// the zero status, which is never ready.
type MetricsObservation struct {
	Origins  []record.UUID
	Recovery *recovery.Status
}

// MetricsObservation reads the current state under the replication and gate
// locks, one after the other, so it may wait for an install in progress:
// call it from a sampler, never while answering a scrape.
func (n *Node) MetricsObservation(volume record.UUID) MetricsObservation {
	var o MetricsObservation
	if n.repl == nil {
		return o
	}
	authority, _, _, installed := n.repl.installedAt()
	installed = installed && slices.ContainsFunc(authority.Volumes, func(v record.NormalVolume) bool { return v.Volume == volume })
	if installed {
		o.Origins = slices.Clone(authority.Admitted)
	}
	if n.readiness == nil {
		return o
	}
	var status recovery.Status
	if installed {
		status, _ = n.readiness.Status(authority.Closure)
	}
	o.Recovery = &status
	return o
}
