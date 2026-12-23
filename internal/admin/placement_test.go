package admin

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
)

// With a hook, placement is a Read-level observation like readiness:
// answered without an audit, refused by a read restriction, no control
// fields, no failed or oversized observation.
func TestPlacementIsReadObservation(t *testing.T) {
	c := testConfig(t)
	var reply atomic.Pointer[Placement]
	n := uint64(7)
	reply.Store(&Placement{Enabled: true, Role: "collector", Rounds: []PlacementRound{{Last: 5, Hosts: []PlacementHost{{Node: "a", Requests: &n}, {Node: "b"}}}}})
	c.Placement = func(context.Context) (Placement, error) {
		if p := reply.Load(); p != nil {
			return *p, nil
		}
		return Placement{}, context.DeadlineExceeded
	}
	var audited atomic.Bool
	c.Audit = func(context.Context, Event) error { audited.Store(true); return nil }
	testServer(t, c)
	response, err := call(t, c, Request{Operation: "placement"})
	if err != nil || response.Placement == nil || response.Status != nil || audited.Load() {
		t.Fatalf("placement: %+v %v, audited %v", response, err, audited.Load())
	}
	if h := response.Placement.Rounds[0].Hosts; *h[0].Requests != 7 || h[1].Requests != nil {
		t.Fatalf("hosts %+v", h)
	}
	if response, err := call(t, c, Request{Operation: "placement", Fault: "x"}); err == nil || !strings.Contains(err.Error(), "no control fields") || response.Placement != nil {
		t.Fatalf("control fields answered: %+v %v", response, err)
	}
	reply.Store(&Placement{LastError: strings.Repeat("x", 20000)})
	if response, err := call(t, c, Request{Operation: "placement"}); err == nil || !strings.Contains(err.Error(), "exceeds") || response.Placement != nil {
		t.Fatalf("oversized: %+v %v", response, err)
	}
	reply.Store(nil)
	if response, err := call(t, c, Request{Operation: "placement"}); err == nil || !strings.Contains(err.Error(), "unavailable") || response.Placement != nil {
		t.Fatalf("failed hook answered: %+v %v", response, err)
	}
	denied := testConfig(t)
	denied.Placement = c.Placement
	denied.Authorize = func(_ Peer, l Level) bool { return l != Read }
	testServer(t, denied)
	if response, err := call(t, denied, Request{Operation: "placement"}); err == nil || response.Placement != nil {
		t.Fatalf("restricted read answered: %+v", response)
	}
}

// A large S does not lose the whole view: the oldest rounds go first, then the
// hosts, and the reply says so.
func TestPlacementViewIsCutToTheFrame(t *testing.T) {
	c := testConfig(t)
	hosts := 20
	view := func() Placement {
		p := Placement{Role: "collector", Open: []PlacementOpenRound{{Last: 9, Received: make([]string, hosts)}}}
		for last := uint64(6); last <= 8; last++ {
			r := PlacementRound{Last: last, Decision: &PlacementDecision{Action: "hold", Ineligible: make([]PlacementIneligible, hosts)}}
			for range hosts {
				r.Hosts = append(r.Hosts, PlacementHost{Node: strings.Repeat("n", 36), Causes: []string{"missing"}})
			}
			p.Rounds = append(p.Rounds, r)
		}
		return p
	}
	kept := view()
	c.Placement = func(context.Context) (Placement, error) { return kept, nil }
	testServer(t, c)
	for _, x := range []struct {
		hosts, rounds int
		detail, cut   bool
	}{{20, 3, true, false}, {90, 1, true, true}, {400, 1, false, true}} {
		hosts = x.hosts
		kept = view()
		r, err := call(t, c, Request{Operation: "placement"})
		if err != nil || r.Placement == nil {
			t.Fatalf("%d hosts: %v", x.hosts, err)
		}
		p := r.Placement
		if len(p.Rounds) != x.rounds || p.Truncated != x.cut || (len(p.Rounds[0].Hosts) > 0) != x.detail || p.Rounds[len(p.Rounds)-1].Last != 8 || p.Rounds[0].Decision.Action != "hold" {
			t.Fatalf("%d hosts: %d rounds, truncated %v", x.hosts, len(p.Rounds), p.Truncated)
		}
		if len(kept.Rounds) != 3 || len(kept.Rounds[2].Hosts) != x.hosts || len(kept.Open[0].Received) != x.hosts || len(kept.Rounds[2].Decision.Ineligible) != x.hosts {
			t.Fatal("the node's own view was changed")
		}
	}
}
