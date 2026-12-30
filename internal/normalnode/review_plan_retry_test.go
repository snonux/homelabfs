package normalnode

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

type retryReviewPlanner struct {
	calls   []record.UUID
	failure error
}

func (p *retryReviewPlanner) Plan(_ context.Context, _ *logicalview.Observation, _ fsapi.Cred, _ fsapi.Command, id fsapi.UUID, _ fsapi.ObjectID) (fsservice.Planned, error) {
	p.calls = append(p.calls, id)
	return fsservice.Planned{}, p.failure
}

// C's request owns the first step. B's enqueue then reaches C's head.
// In both cases an error leaves that head in place until C withdraws.
func TestReviewPlanRetryOnEnqueue(t *testing.T) {
	temporary := errors.New("temporary planner failure")
	for _, tc := range []struct {
		name    string
		enabled bool
		failure error
		waits   bool
	}{
		{"on", true, temporary, true},
		{"default", false, temporary, false},
		{"canceled", true, fmt.Errorf("read: %w", context.Canceled), false},
		{"deadline", true, errors.Join(temporary, context.DeadlineExceeded), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkRetryOnEnqueue(t, tc.enabled, tc.failure, tc.waits)
		})
	}
}

func reviewPlanBus(t *testing.T, enabled bool, failure error) (*roleBus, *retryReviewPlanner) {
	p := &retryReviewPlanner{failure: failure}
	w, b := newRoleWorldWith(t, 33751, func(role int, rc *RoleConfig) {
		if role == roleA {
			rc.isolateRetries = enabled
			rc.planner = func(*fsservice.LogicalPlanner) sequencer.Planner { return p }
		}
	})
	w.install()
	b.connectAll()
	a := w.nodes[roleA].r
	a.selfChecked(a.hash)
	for _, role := range []int{roleB, roleC} {
		if err := a.peerChecked(b.header(role, roleA).Session, earlierRuleClients|earlierRulePhaseSlots); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.FirstWriteWait(); err != nil {
		t.Fatal(err)
	}
	return b, p
}
func checkRetryOnEnqueue(t *testing.T, enabled bool, failure error, waits bool) {
	b, p := reviewPlanBus(t, enabled, failure)
	a := b.w.nodes[roleA].r
	submit := func(role int, name string) (record.UUID, sequencer.Event, error) {
		q, plan := b.claim(role, name)
		e, err := a.Request(t.Context(), record.NormalControl{Header: b.header(role, roleA), Payload: q}, plan)
		return q.Operation, e, err
	}
	head, _, err := submit(roleC, "first")
	if !errors.Is(err, failure) {
		t.Fatalf("own step: %v", err)
	}
	second, e, err := submit(roleB, "second")
	if waits {
		if err != nil || e != (sequencer.Event{Kind: sequencer.Waiting, Operation: head}) {
			t.Fatalf("foreign step: %+v %v", e, err)
		}
	} else if !errors.Is(err, failure) {
		t.Fatalf("expected error, got %+v %v", e, err)
	}
	if len(p.calls) != 2 || p.calls[0] != head || p.calls[1] != head || len(b.queue) != 0 || len(b.replies) != 0 {
		t.Fatalf("unexpected dispatch attempts %v, on wire %d,%d", p.calls, len(b.queue), len(b.replies))
	}
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	cl.withdraw(b.header(roleC, roleA).Session)
	if cl.machine.InUse(head) || !cl.machine.InUse(second) {
		t.Fatal("withdrawal affected wrong request")
	}
	p.failure = fsapi.Permission
	if err := cl.sequence(t.Context(), func(ctx context.Context) error { _, err := cl.pump(ctx, record.UUID{}); return err }); err != nil {
		t.Fatal(err)
	}
	if len(b.replies) != 1 || b.replies[0].Operation != second || b.replies[0].Code != uint16(fsapi.Permission) || !cl.machine.Quiescent() {
		t.Fatalf("remaining request lost or denied twice: %+v", b.replies)
	}
}
