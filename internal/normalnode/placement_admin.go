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
	v := admin.Placement{Enabled: true, Role: "none", SentWindow: x.sentWindow, Refusals: x.refusals, Refused: x.refused, Rejected: x.rejected,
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
		v.Rounds = append(v.Rounds, placementRoundView(r.Round))
	}
	return v
}

func placementRoundView(r count.Round) admin.PlacementRound {
	out := admin.PlacementRound{Round: r.Round, Last: r.Last, Complete: r.Complete}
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
	return out
}

var placementCauses = []struct {
	cause count.Cause
	name  string
}{{count.CauseMissing, "missing"}, {count.CauseFlagged, "incomplete"}, {count.CauseChainGap, "chain-gap"}, {count.CauseClock, "clock"}, {count.CauseDuplicate, "duplicate"}}
