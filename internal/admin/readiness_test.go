package admin

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// Without a Readiness hook, the default, "readiness" is an unrecognized
// operation exactly as before R22: denied and audited, never answered;
// status and lag replies carry no readiness key.
func TestReadinessOffByDefault(t *testing.T) {
	c := testConfig(t)
	var mu sync.Mutex
	var events []Event
	c.Audit = func(_ context.Context, e Event) error { mu.Lock(); events = append(events, e); mu.Unlock(); return nil }
	testServer(t, c)
	response, err := call(t, c, Request{Operation: "readiness"})
	if err == nil || response.Readiness != nil || !strings.Contains(err.Error(), "control denied or unsupported") {
		t.Fatalf("readiness answered without a hook: %+v %v", response, err)
	}
	mu.Lock()
	if len(events) != 1 || events[0].Operation != "readiness" || events[0].Outcome != "denied" {
		t.Fatalf("audit: %+v", events)
	}
	mu.Unlock()
	for _, r := range []Response{{Version: 1, Status: &Status{NodeID: "node"}}, {Version: 1, ReplicationLag: &ReplicationLag{}}} {
		raw, err := encodeResponse(t, r)
		if err != nil || strings.Contains(raw, "readiness") {
			t.Fatalf("reply changed: %s %v", raw, err)
		}
	}
}

// With a hook, readiness is a Read-level observation: authorized like
// status, not audited as a control, and refused by a read restriction.
func TestReadinessIsReadObservation(t *testing.T) {
	c := testConfig(t)
	c.Readiness = func(context.Context) (Readiness, error) {
		return Readiness{Enabled: true, Alive: true, State: "RECOVERING", WaitReason: "c EXCLUDING",
			Closures: []ClosureReadiness{{Closure: "c", Installed: true, Phase: "EXCLUDING", State: "RECOVERING", WaitReason: "EXCLUDING"}}}, nil
	}
	var audited atomic.Bool
	c.Audit = func(context.Context, Event) error { audited.Store(true); return nil }
	testServer(t, c)
	response, err := call(t, c, Request{Operation: "readiness"})
	if err != nil || response.Readiness == nil || response.Readiness.State != "RECOVERING" || response.Readiness.Closures[0].ServingReady || response.Status != nil || response.ReplicationLag != nil {
		t.Fatalf("readiness: %+v %v", response, err)
	}
	if audited.Load() {
		t.Fatal("a read observation was audited as a control")
	}
	denied := testConfig(t)
	denied.Readiness = c.Readiness
	denied.Authorize = func(_ Peer, l Level) bool { return l != Read }
	testServer(t, denied)
	if response, err := call(t, denied, Request{Operation: "readiness"}); err == nil || response.Readiness != nil {
		t.Fatalf("restricted read answered: %+v", response)
	}
}

// A readiness request takes no control fields, a failing hook reports no
// readiness, and an observation beyond the admin frame bound is refused,
// not truncated.
func TestReadinessRefusals(t *testing.T) {
	c := testConfig(t)
	big := Readiness{Enabled: true, Alive: true, State: "RECOVERING"}
	for range 200 {
		big.Closures = append(big.Closures, ClosureReadiness{Closure: strings.Repeat("c", 36), Phase: "STARTING", State: "RECOVERING"})
	}
	var fail atomic.Bool
	fail.Store(true)
	c.Readiness = func(context.Context) (Readiness, error) {
		if fail.Load() {
			return Readiness{}, context.DeadlineExceeded
		}
		return big, nil
	}
	testServer(t, c)
	for _, r := range []Request{{Operation: "readiness", Fault: "x"}, {Operation: "readiness", ExpectedNode: "node", ExpectedVolume: "volume", ExpectedGeneration: "generation"}} {
		if response, err := call(t, c, r); err == nil || !strings.Contains(err.Error(), "no control fields") || response.Readiness != nil {
			t.Fatalf("readiness request with control fields answered: %+v %v", response, err)
		}
	}
	if response, err := call(t, c, Request{Operation: "readiness"}); err == nil || !strings.Contains(err.Error(), "unavailable") || response.Readiness != nil {
		t.Fatalf("failed hook answered: %+v %v", response, err)
	}
	fail.Store(false)
	if response, err := call(t, c, Request{Operation: "readiness"}); err == nil || !strings.Contains(err.Error(), "exceeds") || response.Readiness != nil {
		t.Fatalf("oversized readiness: %+v %v", response, err)
	}
}
