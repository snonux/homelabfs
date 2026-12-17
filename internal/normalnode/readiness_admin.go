package normalnode

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// errReadinessOff answers a readiness read on a node without the gate.
var errReadinessOff = errors.New("normalnode: readiness gating is off")

// holdNames is the RC02 transition hold vocabulary; Running is "".
var holdNames = map[recovery.Hold]string{recovery.Running: "", recovery.Waiting: "WAITING",
	recovery.NeedsOperator: "NEEDS_OPERATOR", recovery.Quarantined: "QUARANTINED"}

// AdminReadiness is the admin.Config.Readiness hook (R22): one row per
// known closure plus the installed authority's closure (unknown until a
// status is reported), and the node-wide summary. It fails when gating is
// off, so a server given this hook on such a node reports readiness
// unavailable. A node with no closure at all summarizes RECOVERING, never
// SERVING (fail closed).
func (n *Node) AdminReadiness(context.Context) (admin.Readiness, error) {
	g := n.readiness
	if g == nil {
		return admin.Readiness{}, errReadinessOff
	}
	installed, admitted, owner := n.repl.servingFacts()
	statuses := g.Statuses()
	if installed != nil {
		if _, known := g.Status(*installed); !known {
			statuses = append(statuses, recovery.Status{Closure: *installed})
		}
	}
	out := admin.Readiness{Enabled: true, Alive: true, State: "RECOVERING", WaitReason: "no closure", Closures: []admin.ClosureReadiness{}}
	if len(statuses) > 0 {
		out.State, out.WaitReason = recovery.Summarize(statuses)
	}
	for _, s := range statuses {
		row := closureRow(s)
		if installed != nil && s.Closure == *installed {
			row.Installed, row.ServingAdmitted, row.OwnerOriginReady = true, admitted, owner
		}
		out.Closures = append(out.Closures, row)
	}
	return out, nil
}

// closureRow projects one status; an undefined phase or hold names UNKNOWN.
func closureRow(s recovery.Status) admin.ClosureReadiness {
	r := s.Readiness()
	hold, ok := holdNames[s.Hold]
	if !ok || !s.Valid() {
		hold = "UNKNOWN"
	}
	return admin.ClosureReadiness{Closure: s.Closure.String(), Phase: s.Phase.String(), Hold: hold,
		RecoveryReady: r.RecoveryReady, ServingReady: r.ServingReady, State: r.Admin, WaitReason: r.WaitReason}
}

// servingFacts returns the installed closure (nil without an authority),
// whether serving is admitted now and whether owner-origin work could be.
// The three facts, and the gate statuses AdminReadiness reads, are taken
// under separate locks, so one admin row can mix nearby instants (for
// example serving_admitted from before an install and the closure from
// after). That is acceptable for an observation, which grants nothing.
func (r *Replication) servingFacts() (*record.UUID, bool, bool) {
	r.mu.Lock()
	var closure *record.UUID
	if r.authority != nil {
		c := r.authority.Closure
		closure = &c
	}
	r.mu.Unlock()
	return closure, r.Ready() == nil, r.OwnerOriginReady() == nil
}
