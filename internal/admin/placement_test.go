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
