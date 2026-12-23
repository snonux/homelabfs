package normalnode

// Placement policy on A (task q15, W6; docs/spec/Preferred-owner-W6-wiring.md,
// "Policy"): every closed collection round is evaluated once by
// placement/policy. The outcome, a proposal included, is stored with the round
// for the operator. Nothing reads it to act: there is no handoff controller.

import (
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/count"
	"git.buetow.org/homelabfs/internal/placement/policy"
)

// placementDecision is what the policy made of one round, with the reason why
// each ineligible placement host is not a target.
type placementDecision struct {
	policy.Decision
	ineligible []placementIneligible
}

type placementIneligible struct {
	node   record.UUID
	reason string
}

// decideLocked evaluates the round r, closed at mono. Controller time is the
// monotonic time of this lifetime. Tenure counts from when this lifetime first
// saw the install, so a restart, like every install, waits for the full tenure
// again and no time has to survive it. No attempt is ever in progress. One that
// ended before the restart cannot be known; the tenure, which is longer, covers
// its cooldown.
func (x *placementExchange) decideLocked(r count.Round, mono time.Duration) *placementDecision {
	closure, targets, ok := x.counters.repl.placementFacts(x.bound.generation, x.prove)
	if !ok {
		return nil // another install: the next tick starts over
	}
	closure.Activated = x.activated
	in := policy.Input{Now: mono, Closure: closure, Targets: targets,
		Round: policy.Round{Round: r.Round, Last: r.Last, Complete: r.Complete}}
	for _, c := range r.Counts {
		in.Round.Counts = append(in.Round.Counts, policy.HostCount(c))
		if _, ok := targets[c.Node]; ok {
			in.Placement = append(in.Placement, c.Node)
		}
	}
	d, next, err := policy.Decide(policy.Defaults(), x.state, in)
	if err != nil {
		x.lastErr = err
		return nil
	}
	x.state = next
	out := &placementDecision{Decision: d}
	for _, n := range in.Placement {
		if reason := targets[n].Reason(); reason != "" {
			out.ineligible = append(out.ineligible, placementIneligible{n, reason})
		}
	}
	return out
}

// placementFacts returns what the install generation shows about the closure
// and its placement hosts: the hosts of S that are in some member's R. ok is
// false for another install. Only membership in every R and admission are known
// here. Source readiness, barriers, compatibility, reserve and partner have no
// source yet; they are false unless prove shows them.
func (r *Replication) placementFacts(generation uint64, prove func(record.UUID, *policy.Eligibility)) (policy.Closure, map[record.UUID]policy.Eligibility, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.authority
	if r.closed || a == nil || r.generation != generation {
		return policy.Closure{}, nil, false
	}
	c := policy.Closure{Authority: r.hash, Owner: a.Sequencer.Node}
	if err := r.servingReadyLocked(); err != nil {
		c.Blocked = err.Error()
	}
	targets := map[record.UUID]policy.Eligibility{}
	for _, node := range a.Admitted {
		in := 0
		for _, v := range a.Volumes {
			if slices.Contains(v.Replicas, node) {
				in++
			}
		}
		if in == 0 {
			continue
		}
		e := policy.Eligibility{InEveryR: in == len(a.Volumes), AdmittedNormal: r.auth.Permitted(r.expectedLaunch(node)) != 0}
		if prove != nil {
			prove(node, &e)
		}
		targets[node] = e
	}
	return c, targets, true
}
