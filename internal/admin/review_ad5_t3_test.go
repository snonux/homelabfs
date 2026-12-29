package admin

// Review of ad5, T3 (docs/reviews/REVIEW-ad5-t3.md). A test with Shows in its name passes while the
// finding is there: its cure turns it round.

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// reviewT3Raw sends one frame and returns the exact bytes of the answer.
func reviewT3Raw(t *testing.T, path, request string) string {
	t.Helper()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(c, request+"\n"); err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Without the hook each answer has the bytes that 42c877fd, the build before T3, gives: this same test ran there.
func TestReviewT3WireBytesWithoutTheKey(t *testing.T) {
	for _, loss := range []bool{false, true} {
		c := testConfig(t)
		if loss {
			c.Loss = func(context.Context, Peer, LossRequest) (LossReply, error) { return LossReply{}, nil }
		}
		var events []Event
		c.Audit = func(_ context.Context, e Event) error { events = append(events, e); return nil }
		testServer(t, c)
		const denied, invalid = `{"version":1,"error":"control denied or unsupported"}` + "\n", `{"version":1,"error":"invalid request"}` + "\n"
		for _, q := range [][2]string{
			{`{"version":1,"operation":"takeover-plan"}`, denied},
			{`{"version":1,"operation":"takeover-plan","volume":"v"}`, invalid},
			{`{"version":1,"operation":"takeover-plan","operation":"status"}`, invalid},
			{`{"version":2,"operation":"takeover-plan"}`, invalid},
			{`{"version":1,"operation":"no-such"}`, denied},
		} {
			if got := reviewT3Raw(t, c.SocketPath, q[0]); got != q[1] {
				t.Errorf("loss %t, %s: %q", loss, q[0], got)
			}
		}
		if s := reviewT3Raw(t, c.SocketPath, `{"version":1,"operation":"status"}`); !strings.HasPrefix(s, `{"version":1,"status":{`) || strings.Contains(s, "plan") {
			t.Errorf("status: %s", s)
		}
		if len(events) != 2 || events[0].Operation != "takeover-plan" || events[0].Outcome != "denied" {
			t.Errorf("audited %+v", events)
		}
	}
}

// Forty askers beside a plan that takes its time: each is refused at once, and the status answers.
func TestReviewT3ManyAskersLeaveTheStatus(t *testing.T) {
	in, out := make(chan struct{}, 1), make(chan struct{})
	c := planConfig(t, func(context.Context, TakeoverPlanRequest) (TakeoverPlan, error) {
		in <- struct{}{}
		<-out
		return TakeoverPlan{Verdict: PlanBlocked}, nil
	})
	testServer(t, c)
	first := make(chan error, 1)
	go func() { _, err := askPlan(t, c, TakeoverPlanRequest{}); first <- err }()
	<-in
	since := time.Now()
	for range 40 {
		if _, err := askPlan(t, c, TakeoverPlanRequest{}); err == nil {
			t.Fatal("two plans at once")
		}
	}
	if s := reviewT3Raw(t, c.SocketPath, `{"version":1,"operation":"status"}`); !strings.Contains(s, `"status"`) || time.Since(since) > 3*time.Second {
		t.Fatalf("%v: %s", time.Since(since), s)
	}
	close(out)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}

// Finding 2, second half. A hook that does not return, as at a disk that hangs, holds up neither its asker
// nor the end of the server, and each later plan is refused with the reason, until it returns.
func TestReviewT3APlanThatHangsHoldsNothing(t *testing.T) {
	out := make(chan struct{})
	hook := func(context.Context, TakeoverPlanRequest) (TakeoverPlan, error) {
		<-out
		return TakeoverPlan{Verdict: PlanBlocked}, nil
	}
	s := &Server{config: Config{TakeoverPlan: hook}}
	plan := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		_, err := s.planInTime(ctx, TakeoverPlanRequest{})
		return err
	}
	for _, says := range []string{"PLAN_HANGS: it did not return", "PLAN_HANGS: the plan that began at"} {
		if err := plan(); err == nil || !strings.Contains(err.Error(), says) {
			t.Fatalf("%v, want %s", err, says)
		}
	}
	close(out)
	for since := time.Now(); plan() != nil; time.Sleep(time.Millisecond) {
		if time.Since(since) > 10*time.Second {
			t.Fatal("no plan behind one that returned")
		}
	}
}

func TestReviewT3TheEndLeavesAPlanBehind(t *testing.T) {
	in, out := make(chan struct{}), make(chan struct{})
	c := planConfig(t, func(context.Context, TakeoverPlanRequest) (TakeoverPlan, error) {
		close(in)
		<-out
		return TakeoverPlan{}, nil
	})
	defer close(out)
	s, err := Listen(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	told := make(chan error, 1)
	go func() { _, err := CallTakeoverPlan(t.Context(), c.SocketPath, TakeoverPlanRequest{}); told <- err }()
	<-in
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the end waits for a plan")
	}
	if err := <-told; err == nil || !strings.Contains(err.Error(), "the daemon ends") {
		t.Fatal(err)
	}
}

// The end leaves only a plan behind. A status or a snapshot command that runs is waited for, as before.
func TestReviewT3TheEndStillWaitsForOtherHooks(t *testing.T) {
	for _, plan := range []bool{false, true} {
		in, out := make(chan struct{}), make(chan struct{})
		c := testConfig(t)
		if plan {
			c.TakeoverPlan = func(context.Context, TakeoverPlanRequest) (TakeoverPlan, error) { return TakeoverPlan{}, nil }
		}
		status := c.Status
		c.Status = func(ctx context.Context) (Status, error) { close(in); <-out; return status(ctx) }
		s, err := Listen(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		told := make(chan string, 1)
		go func() { told <- reviewT3Raw(t, c.SocketPath, `{"version":1,"operation":"status"}`) }()
		<-in
		closed := make(chan error, 1)
		go func() { closed <- s.Close() }()
		select {
		case err := <-closed:
			t.Fatalf("the end left a status behind: %v", err)
		case <-time.After(200 * time.Millisecond):
		}
		close(out)
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		if got := <-told; !strings.Contains(got, `"status"`) {
			t.Fatal(got)
		}
		if _, err := net.Dial("unix", c.SocketPath); err == nil {
			t.Fatal("a call behind the close")
		}
	}
}
