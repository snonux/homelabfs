//go:build linux

package daemoncli

import (
	"context"
	"io"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
)

// Review of ad5, T3: each daemon makes one plan after the other while clients write, while a
// controller has B's and C's gates stopped, and while the daemons end. Nothing waits for a plan.
func TestReviewT3PlansBesideWritesStepsAndTheEnd(t *testing.T) {
	l := newPlanLab(t, nil)
	policy := livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	l.up(planOptions())
	l.writes(4)
	l.register(policy)
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	var mu sync.Mutex
	plans := 0
	for m := range l.configs {
		socket := filepath.Join(l.configs[m].ControlDir, serveAdminSocket)
		wg.Go(func() {
			for ctx.Err() == nil {
				if _, err := admin.CallTakeoverPlan(ctx, socket, admin.TakeoverPlanRequest{}); err == nil {
					mu.Lock()
					plans++
					mu.Unlock()
				} else {
					time.Sleep(10 * time.Millisecond)
				}
			}
		})
	}
	since := time.Now()
	root := l.root(1)
	for i := range 16 {
		l.must(1+i%2, createCommand(root, "beside"+itoa(i)))
	}
	t.Log("16 writes in", time.Since(since))
	ctl := l.e.client(coord.Controller)
	now, err := ctl.GetPolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	o, err := ctl.Observe(t.Context(), uuidN(7))
	if err != nil {
		t.Fatal(err)
	}
	c := newController(t, l.serveCluster, 1)
	c.over(l.auth)
	r, err := ctl.Reserve(t.Context(), coord.ReserveRequest{Attempt: uuidN(60), Controller: coord.Launch(c.me), Trigger: coord.TriggerSequencer, PolicyRevision: now.Revision,
		Members: []coord.MemberRevision{{Volume: uuidN(7), Revision: o.Grant.Revision}}, Predecessors: []string{hexHash(l.hash)}})
	if err != nil {
		t.Fatal(err)
	}
	c.attempt = r.Attempt
	session, launch := c.session(2)
	since = time.Now()
	for _, step := range liveSteps {
		c.answered(session, c.request(step, launch))
	}
	t.Log("the steps in", time.Since(since))
	since = time.Now()
	for m := range l.configs {
		l.stopOne(m)
	}
	if took := time.Since(since); took > 15*time.Second {
		t.Fatalf("the daemons ended in %v", took)
	}
	t.Log("three ends in", time.Since(since))
	cancel()
	wg.Wait()
	if plans < 3 {
		t.Fatalf("%d plans only", plans)
	}
	t.Log(plans, "plans")
	if err := Run(t.Context(), append([]string{"takeover-plan", "--config", configName(l.configs[1])}, l.named()...), io.Discard, io.Discard); err == nil {
		t.Fatal("a daemon that does not run gives no exit code 0")
	}
}
