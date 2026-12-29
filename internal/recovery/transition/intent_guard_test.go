package transition

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const quiesceCode uint16 = 102 // I6

// guarded is an Installer with an IntentGuard. It asks before each INTENT and
// answers for one step only.
type guarded struct {
	*fake
	step  string
	ends  bool
	err   error
	asked map[key]int
}

func (g *guarded) BeforeIntent(_ context.Context, r Request) (bool, error) {
	g.asked[keyOf(r)]++
	if r.Step.ID != g.step {
		return false, nil
	}
	return g.ends, g.err
}

// Participants gives I6 its one instance A.
func (g *guarded) Participants(ctx context.Context, r Request) ([]record.UUID, error) {
	if r.Step.Code == quiesceCode {
		return []record.UUID{nodeX}, nil
	}
	return g.fake.Participants(ctx, r)
}

func (w *world) guard(c *Controller, step string) *guarded {
	g := &guarded{fake: w.fake, step: step, asked: map[key]int{}}
	c.cfg.Installer = g
	return g
}

// The guard ends the attempt with neither an INTENT nor an effect of the step.
func TestIntentGuardEndsBeforeTheIntent(t *testing.T) {
	w := newWorld(t)
	c := w.begin(TriggerPlacement)
	w.guard(c, "I6").ends = true
	if _, err := c.Run(context.Background()); err != nil || c.Result() != Superseded {
		t.Fatalf("result %v, %v", c.Result(), err)
	}
	if countType(c.cfg.Log, TypeIntent, quiesceCode) != 0 || w.fake.order[len(w.fake.order)-1] != "P1" {
		t.Fatalf("the ended step left a trace: %v", w.fake.order)
	}
}

// An error of the guard writes nothing, and the guard is asked again.
func TestIntentGuardErrorIsRetried(t *testing.T) {
	w := newWorld(t)
	c := w.begin(TriggerPlacement)
	g := w.guard(c, "I6")
	g.err = errors.New("no answer")
	c.cfg.Backoff.Retries = 0
	if _, err := c.Run(context.Background()); !errors.Is(err, g.err) || c.Result() != Active || countType(c.cfg.Log, TypeIntent, quiesceCode) != 0 {
		t.Fatalf("result %v, %v", c.Result(), err)
	}
	g.err = nil
	if _, err := c.Run(context.Background()); err != nil || c.Result() != Finished {
		t.Fatalf("result %v, %v", c.Result(), err)
	}
}

// Once the INTENT is on disk the guard is not asked again, not by a retry and
// not by a controller that was restarted: it could end nothing then.
func TestIntentGuardIsNotAskedAfterTheIntent(t *testing.T) {
	w := newWorld(t)
	c := w.begin(TriggerPlacement)
	w.guard(c, "I6")
	w.fail = "I6." + PointAfterIntent
	if _, err := c.Run(context.Background()); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	c = w.crash()
	g := w.guard(c, "I6")
	g.ends = true
	w.fake.scripts["I6"] = script{{Hold: Waiting, Reason: "quiesce"}, {}}
	w.fake.scripts["I8"] = script{{Hold: Waiting, Reason: "promise"}, {}}
	for n := 0; c.Result() == Active; n++ { // Step: nobody advances the clock
		if _, err := c.Step(context.Background()); err != nil || n > 100 {
			t.Fatalf("step %d: %v", n, err)
		}
	}
	if c.Result() != Finished || len(g.asked) == 0 {
		t.Fatalf("result %v, asked %v", c.Result(), g.asked)
	}
	for k, n := range g.asked {
		if n != 1 || k.code == quiesceCode {
			t.Fatalf("step %d asked %d times", k.code, n)
		}
	}
}
