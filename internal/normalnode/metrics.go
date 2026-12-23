package normalnode

import (
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// MetricsObservation is what the metrics sampler (task p15) reads from the
// node for one volume. Origins is S of the installed authority, or nil.
// Recovery is nil without readiness gating; with it, a volume that no
// installed authority names and a closure without a status reported under the
// installed authority's hash read as the zero status, which is never ready.
// ServingAdmitted is Replication.Ready for that volume: ServingReady and the
// READY session serving needs, the admin row's serving_admitted. JournalsLeft is
// nil unless the catch-up service runs for the volume.
type MetricsObservation struct {
	Origins         []record.UUID
	Recovery        *recovery.Status
	ServingAdmitted bool
	JournalsLeft    *JournalsLeft
}

// MetricsObservation reads one consistent state under the replication lock
// (and, inside it, the gate's, the order Replication itself uses), so it may
// wait for an install in progress: call it from a sampler, never while
// answering a scrape.
func (n *Node) MetricsObservation(volume record.UUID) MetricsObservation {
	var o MetricsObservation
	r := n.repl
	if r == nil {
		return o
	}
	o.JournalsLeft = n.catchUp.Load().JournalsLeft(volume)
	var status recovery.Status
	r.mu.Lock()
	defer r.mu.Unlock()
	if a := r.authority; a != nil && slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool { return v.Volume == volume }) {
		o.Origins = slices.Clone(a.Admitted)
		o.ServingAdmitted = r.readyLocked() == nil
		if n.readiness != nil {
			status = n.readiness.statusUnder(a.Closure, r.hash)
		}
	}
	if n.readiness != nil {
		o.Recovery = &status
	}
	return o
}

// statusUnder is Status for a closure whose status was reported under hash;
// any other reads unknown, as ServingReady treats it.
func (g *ReadinessGate) statusUnder(closure record.UUID, hash record.Hash) recovery.Status {
	g.mu.Lock()
	defer g.mu.Unlock()
	if e, ok := g.statuses[closure]; ok && e.hash == hash {
		return e.status
	}
	return recovery.Status{Closure: closure}
}
