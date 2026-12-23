package normalnode

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/placement/count"
)

var errPlacementOff = errors.New("normalnode: placement exchange is off")

// AdminPlacement is the admin.Config.Placement hook (W6, q15): what this node
// last reported and, on A, its collection rounds. It is an observation;
// nothing acts on it. It fails while the exchange is off.
func (n *Node) AdminPlacement(context.Context) (admin.Placement, error) {
	if n.exchange == nil {
		return admin.Placement{}, errPlacementOff
	}
	return n.exchange.view(), nil
}

func (x *placementExchange) view() admin.Placement {
	x.mu.Lock()
	defer x.mu.Unlock()
	v := admin.Placement{Enabled: true, Role: "none", SentWindow: x.reporter.sentWindow, Accepted: x.reporter.accepted, Refusals: x.reporter.refusals, Refused: x.reporter.refused, Rejected: x.rejected,
		Open: []admin.PlacementOpenRound{}, Rounds: []admin.PlacementRound{}}
	if x.lastErr != nil {
		v.LastError = x.lastErr.Error()
	}
	if x.bound.generation == 0 {
		return v
	}
	v.Role, v.Closure = "reporter", x.bound.closure.String()
	if x.collector == nil {
		return v
	}
	v.Role = "collector"
	for _, last := range x.open {
		o := admin.PlacementOpenRound{Last: last, Received: []string{}}
		for _, node := range x.collector.Received(last) {
			o.Received = append(o.Received, node.String())
		}
		v.Open = append(v.Open, o)
	}
	for _, r := range x.rounds {
		v.Rounds = append(v.Rounds, placementRoundView(r))
	}
	return v
}

func placementRoundView(r placementRound) admin.PlacementRound {
	out := admin.PlacementRound{Round: r.Round.Round, Last: r.Last, Complete: r.Complete}
	for _, c := range r.Counts {
		h := admin.PlacementHost{Node: c.Node.String(), Causes: []string{}}
		causes := r.Causes[c.Node]
		for _, n := range placementCauses {
			if causes&n.cause != 0 {
				h.Causes = append(h.Causes, n.name)
			}
		}
		if causes&count.CauseMissing == 0 {
			requests := c.Requests
			h.Requests = &requests
		}
		out.Hosts = append(out.Hosts, h)
	}
	if r.decision != nil {
		out.Decision = r.decision.view()
	}
	return out
}

func (d *placementDecision) view() *admin.PlacementDecision {
	v := &admin.PlacementDecision{Action: d.Action.String(), Reason: d.Reason.String(), Streak: d.Streak,
		Constrained: []string{}, Ineligible: []admin.PlacementIneligible{}}
	if d.Target.Valid() {
		v.Target = d.Target.String()
	}
	for _, c := range d.Constrained {
		v.Constrained = append(v.Constrained, c.Node.String())
	}
	for _, h := range d.ineligible {
		v.Ineligible = append(v.Ineligible, admin.PlacementIneligible{Node: h.node.String(), Reason: h.reason})
	}
	return v
}

var placementCauses = []struct {
	cause count.Cause
	name  string
}{{count.CauseMissing, "missing"}, {count.CauseFlagged, "incomplete"}, {count.CauseChainGap, "chain-gap"}, {count.CauseClock, "clock"}, {count.CauseDuplicate, "duplicate"}}
