package admin

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// Default-path proof (W1): with no optional hook, the admin operation set
// is main's: "status" is the only Read-level operation, "test-fault" the
// only control, and every other name, the opt-in observations included, is
// denied and audited as unrecognized. The real status reply carries no
// transitions, readiness or lag.
func TestDefaultAdminOperationSetUnchanged(t *testing.T) {
	c := testConfig(t)
	var mu sync.Mutex
	var events []Event
	c.Audit = func(_ context.Context, e Event) error { mu.Lock(); events = append(events, e); mu.Unlock(); return nil }
	testServer(t, c)
	// The real status reply from the socket carries none of the opt-in
	// observations (review round 1, mutant A4).
	if response, err := call(t, c, Request{Operation: "status"}); err != nil || response.Status == nil ||
		response.Transitions != nil || response.Readiness != nil || response.ReplicationLag != nil || response.Placement != nil {
		t.Fatalf("status: %+v %v", response, err)
	}
	unrecognized := []string{lagOperation, readinessOperation, transitionOperation, placementOperation, "formation", "unknown"}
	for _, op := range unrecognized {
		response, err := call(t, c, Request{Operation: op})
		if err == nil || !strings.Contains(err.Error(), "control denied or unsupported") || response.Transitions != nil || response.Readiness != nil || response.ReplicationLag != nil {
			t.Fatalf("%s answered without a hook: %+v %v", op, response, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != len(unrecognized) {
		t.Fatalf("audit: %+v", events)
	}
	for i, e := range events {
		if e.Operation != unrecognized[i] || e.Outcome != "denied" {
			t.Fatalf("audit %d: %+v", i, e)
		}
	}
}

// With a hook, transition is a Read-level observation like readiness:
// answered without an audit, refused by a read restriction, no control
// fields, no failed or oversized observation.
func TestTransitionIsReadObservation(t *testing.T) {
	c := testConfig(t)
	var fail atomic.Bool
	row := TransitionStatus{Closure: "c", State: "BLOCKED", WaitReason: "quarantined:x", OperatorNeeded: true,
		Transition: &TransitionPosition{Attempt: "a", Phase: "SURVEYING", Step: "S1", Hold: "QUARANTINED"}}
	var reply atomic.Pointer[Transitions]
	reply.Store(&Transitions{Enabled: true, Attempts: []TransitionStatus{row}})
	c.Transition = func(context.Context) (Transitions, error) {
		if fail.Load() {
			return Transitions{}, context.DeadlineExceeded
		}
		return *reply.Load(), nil
	}
	var audited atomic.Bool
	c.Audit = func(context.Context, Event) error { audited.Store(true); return nil }
	testServer(t, c)
	response, err := call(t, c, Request{Operation: "transition"})
	if err != nil || response.Transitions == nil || len(response.Transitions.Attempts) != 1 || response.Transitions.Attempts[0].Transition.Step != "S1" || response.Status != nil {
		t.Fatalf("transition: %+v %v", response, err)
	}
	if audited.Load() {
		t.Fatal("a read observation was audited as a control")
	}
	if response, err := call(t, c, Request{Operation: "transition", Fault: "x"}); err == nil || !strings.Contains(err.Error(), "no control fields") || response.Transitions != nil {
		t.Fatalf("control fields answered: %+v %v", response, err)
	}
	fail.Store(true)
	if response, err := call(t, c, Request{Operation: "transition"}); err == nil || !strings.Contains(err.Error(), "unavailable") || response.Transitions != nil {
		t.Fatalf("failed hook answered: %+v %v", response, err)
	}
	fail.Store(false)
	row.WaitReason = strings.Repeat("x", 20000)
	reply.Store(&Transitions{Enabled: true, Attempts: []TransitionStatus{row}})
	if response, err := call(t, c, Request{Operation: "transition"}); err == nil || !strings.Contains(err.Error(), "exceeds") || response.Transitions != nil {
		t.Fatalf("oversized transition: %+v %v", response, err)
	}
	denied := testConfig(t)
	denied.Transition = c.Transition
	denied.Authorize = func(_ Peer, l Level) bool { return l != Read }
	testServer(t, denied)
	if response, err := call(t, denied, Request{Operation: "transition"}); err == nil || response.Transitions != nil {
		t.Fatalf("restricted read answered: %+v", response)
	}
}
