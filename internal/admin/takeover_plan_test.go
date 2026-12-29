package admin

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func planConfig(t *testing.T, hook func(context.Context, TakeoverPlanRequest) (TakeoverPlan, error)) Config {
	t.Helper()
	c := testConfig(t)
	c.TakeoverPlan = hook
	return c
}

func askPlan(t *testing.T, c Config, r TakeoverPlanRequest) (TakeoverPlan, error) {
	t.Helper()
	return CallTakeoverPlan(t.Context(), c.SocketPath, r)
}

// Without the hook, the default, the operation is any unknown one.
func TestTakeoverPlanOffByDefault(t *testing.T) {
	c := testConfig(t)
	testServer(t, c)
	if _, err := askPlan(t, c, TakeoverPlanRequest{}); err == nil || !strings.Contains(err.Error(), "control denied or unsupported") {
		t.Fatal(err)
	}
	if _, err := askPlan(t, c, TakeoverPlanRequest{Volume: "volume-a"}); err == nil || err.Error() != "invalid request" {
		t.Fatal(err)
	}
}

// It is a read: the hook gets the names, a plan beyond the usual frame arrives, and no audit line is
// written. It is there beside the loss operations too, whose frames another path reads.
func TestTakeoverPlanIsReadObservation(t *testing.T) {
	for _, loss := range []bool{false, true} {
		var got TakeoverPlanRequest
		c := planConfig(t, func(ctx context.Context, r TakeoverPlanRequest) (TakeoverPlan, error) {
			got = r
			if end, ok := ctx.Deadline(); !ok || time.Until(end) < 2*ioTimeout {
				return TakeoverPlan{}, errors.New("no time to read a disk")
			}
			return TakeoverPlan{Verdict: PlanBlocked, Note: strings.Repeat("n", 40<<10), Blocks: []PlanLine{{Name: "X"}}}, nil
		})
		if loss {
			c.Loss = func(context.Context, Peer, LossRequest) (LossReply, error) { return LossReply{}, nil }
		}
		var audited atomic.Bool
		c.Audit = func(context.Context, Event) error { audited.Store(true); return nil }
		testServer(t, c)
		plan, err := askPlan(t, c, TakeoverPlanRequest{Volume: "v", LostNode: "n", Authority: "a"})
		if err != nil || plan.Verdict != PlanBlocked || len(plan.Note) != 40<<10 || len(plan.Blocks) != 1 {
			t.Fatalf("loss %t: %v %v", loss, plan.Verdict, err)
		}
		if got.Volume != "v" || got.LostNode != "n" || got.Authority != "a" || audited.Load() {
			t.Fatalf("loss %t: %+v, audited %t", loss, got, audited.Load())
		}
	}
}

func TestTakeoverPlanRefusals(t *testing.T) {
	asked := false
	hook := func(context.Context, TakeoverPlanRequest) (TakeoverPlan, error) {
		asked = true
		return TakeoverPlan{}, errors.New("no plan")
	}
	c := planConfig(t, hook)
	testServer(t, c)
	if _, err := askPlan(t, c, TakeoverPlanRequest{Volume: "a\tb"}); err == nil || err.Error() != "invalid request" || asked {
		t.Fatalf("%v, asked %t", err, asked)
	}
	s := &Server{config: Config{TakeoverPlan: hook}}
	for _, raw := range []string{`{"version":1,"operation":"takeover-plan","force":true}`, `{"version":2,"operation":"takeover-plan"}`, `{"version":1,"operation":"takeover-plan","Volume":"v"}`} {
		if r := s.takeoverPlan(t.Context(), Peer{UID: uint32(os.Geteuid())}, []byte(raw)); r.Error == "" || r.TakeoverPlan != nil || asked {
			t.Fatalf("%s: %+v, asked %t", raw, r, asked)
		}
	}
	if _, err := askPlan(t, c, TakeoverPlanRequest{}); err == nil || !strings.Contains(err.Error(), "no plan") {
		t.Fatal(err)
	}
	denied := planConfig(t, hook)
	denied.Authorize = func(_ Peer, l Level) bool { return l != Read }
	testServer(t, denied)
	if _, err := askPlan(t, denied, TakeoverPlanRequest{}); err == nil || err.Error() != "permission denied" {
		t.Fatal(err)
	}
}

// One plan at a time, and the next one after it.
func TestTakeoverPlanBusy(t *testing.T) {
	in, out := make(chan struct{}, 2), make(chan struct{})
	c := planConfig(t, func(context.Context, TakeoverPlanRequest) (TakeoverPlan, error) {
		in <- struct{}{}
		<-out
		return TakeoverPlan{Verdict: PlanNoBlock}, nil
	})
	testServer(t, c)
	first := make(chan error, 1)
	go func() {
		_, err := CallTakeoverPlan(t.Context(), c.SocketPath, TakeoverPlanRequest{})
		first <- err
	}()
	<-in
	if _, err := askPlan(t, c, TakeoverPlanRequest{}); err == nil || !strings.Contains(err.Error(), "ask again") {
		t.Fatal(err)
	}
	close(out)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if _, err := askPlan(t, c, TakeoverPlanRequest{}); err != nil {
		t.Fatal(err)
	}
}
