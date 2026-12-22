package admin

import (
	"context"
	"encoding/json"
	"slices"
)

// placementOperation is the opt-in placement observation (W6, task q15).
// Without a Config.Placement hook, the default, it is an unrecognized
// operation: denied and audited like every other unknown name.
const placementOperation = "placement"

// Placement is what a node reports of its placement summaries and, as role
// "collector", of its collection rounds. It is an observation: nothing acts
// on it. Windows are named by their last one-minute bucket (Unix time / 60).
type Placement struct {
	Enabled    bool   `json:"enabled"`
	Role       string `json:"role"` // none, reporter or collector
	Closure    string `json:"closure"`
	SentWindow uint64 `json:"sent_window"` // newest window sent to the collector; 0 is none
	// Accepted: the collector acknowledged a summary of this install. Refusals
	// counts those it did not acknowledge within a minute, before the first it
	// did. Refused: the node therefore stopped and tries one an hour.
	Accepted  bool   `json:"accepted"`
	Refusals  int    `json:"refusals"`
	Refused   bool   `json:"refused"`
	Rejected  uint64 `json:"rejected"` // received summaries that did not count
	LastError string `json:"last_error"`
	// Open are the rounds before their deadline, Rounds the newest closed ones.
	Open   []PlacementOpenRound `json:"open"`
	Rounds []PlacementRound     `json:"rounds"`
	// Truncated: older rounds, and then the hosts, were left out to fit one
	// admin frame.
	Truncated bool `json:"truncated"`
}

// PlacementOpenRound names the hosts heard so far.
type PlacementOpenRound struct {
	Last     uint64   `json:"last"`
	Received []string `json:"received"`
}

// PlacementRound is one closed round. Only a complete one says anything about
// demand.
type PlacementRound struct {
	Round    uint64          `json:"round"`
	Last     uint64          `json:"last"`
	Complete bool            `json:"complete"`
	Hosts    []PlacementHost `json:"hosts"`
	// Decision is what the policy makes of the round; null when it could not
	// evaluate it. A proposal is shown and never carried out.
	Decision *PlacementDecision `json:"decision"`
}

// PlacementDecision is the policy's outcome for one round.
type PlacementDecision struct {
	Action      string                `json:"action"` // hold or propose
	Reason      string                `json:"reason"`
	Target      string                `json:"target"`      // the candidate, if any
	Streak      int                   `json:"streak"`      // complete rounds in a row with this candidate
	Constrained []string              `json:"constrained"` // hosts outside R hotter than every host in R
	Ineligible  []PlacementIneligible `json:"ineligible"`
}

// PlacementIneligible is a placement host that cannot be a target, and the
// first fact missing.
type PlacementIneligible struct {
	Node   string `json:"node"`
	Reason string `json:"reason"`
}

// PlacementHost is one host's five-minute count; null when it did not report.
type PlacementHost struct {
	Node     string   `json:"node"`
	Requests *uint64  `json:"requests"`
	Causes   []string `json:"causes"` // why the round is incomplete
}

// placementResponse answers an authorized placement read on the terms of
// readinessResponse: no control fields, no partial observation, one frame.
func (s *Server) placementResponse(ctx context.Context, r Request) Response {
	response := Response{Version: protocolVersion}
	if r.Fault != "" || r.Enabled || r.ExpectedNode != "" || r.ExpectedVolume != "" || r.ExpectedGeneration != "" {
		response.Error = "placement has no control fields"
		return response
	}
	p, err := s.config.Placement(ctx)
	if err != nil {
		response.Error = "placement unavailable"
		return response
	}
	response.Placement = &p
	for {
		raw, err := json.Marshal(response)
		if err == nil && len(raw)+1 <= maxFrame {
			return response
		}
		if err != nil || !p.shrink() {
			return Response{Version: protocolVersion, Error: "placement exceeds admin bound"}
		}
	}
}

// shrink leaves out the oldest round, or the newest one's and the open rounds'
// hosts once it is the last. It reports false when nothing is left to omit.
func (p *Placement) shrink() bool {
	p.Truncated = true
	if len(p.Rounds) > 1 {
		p.Rounds = p.Rounds[1:]
		return true
	}
	hosts := false
	p.Rounds = slices.Clone(p.Rounds)
	for i := range p.Rounds {
		r := &p.Rounds[i]
		hosts = hosts || len(r.Hosts) > 0
		r.Hosts = nil
		if r.Decision != nil {
			d := *r.Decision
			hosts = hosts || len(d.Constrained)+len(d.Ineligible) > 0
			d.Constrained, d.Ineligible = nil, nil
			r.Decision = &d
		}
	}
	p.Open = slices.Clone(p.Open)
	for i := range p.Open {
		hosts = hosts || len(p.Open[i].Received) > 0
		p.Open[i].Received = nil
	}
	return hosts
}
