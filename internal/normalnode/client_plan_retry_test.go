package normalnode

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

type retryPlan struct {
	clientWrites
	attempts *atomic.Int32
}

func (p retryPlan) PlanExact(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, c fsapi.Command, claim fsapi.UUID, allocation fsapi.ObjectID, same func(record.Intent) error) (fsservice.Planned, error) {
	if c.Name == "queued" && p.attempts.Add(1) == 1 {
		return fsservice.Planned{}, errors.New("temporary planner failure")
	}
	return p.clientWrites.PlanExact(ctx, o, cred, c, claim, allocation, same)
}

func TestClientPlanRetryPreservesPublishingSession(t *testing.T) {
	var attempts atomic.Int32
	opts := ClientOptions{HolderWait: time.Hour, IsolateDispatchRetries: true}
	c := newClientWorldLimited(t, 3751, opts, simLimits, func(rc *RoleConfig) {
		base := rc.planner
		rc.planner = func(p *fsservice.LogicalPlanner) sequencer.Planner {
			return retryPlan{base(p).(clientWrites), &attempts}
		}
	})
	first, resume := c.pausedWrite(roleB)
	queued := c.queue(roleC, "queued")
	resume()
	c.until("planning C beside B's publication", func() bool { return attempts.Load() > 0 })
	c.net.settle()
	session := c.net.b.sessions[[2]int{min(roleA, roleB), max(roleA, roleB)}]
	if !c.nodes[roleA].r.SessionReady(session) {
		t.Errorf("B lost its session on C's planner error: %v", c.net.carriers[roleA].LastError())
	}
	if err := c.closureOfA().checkHolder(time.Now, time.Hour); err != nil {
		t.Fatal(err)
	}
	if got := c.code(queued); got != fsapi.OK || attempts.Load() != 2 {
		t.Fatalf("C retry: %v, attempts %d", got, attempts.Load())
	}
	if got := c.code(first); got != fsapi.OK {
		t.Fatalf("B outcome: %v", got)
	}
	if names := c.slots(); !slices.Equal(names, []string{"first", "queued"}) {
		t.Fatalf("slots %q", names)
	}
}
