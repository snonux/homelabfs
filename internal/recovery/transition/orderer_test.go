package transition

import (
	"context"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ordered gives the instances of one step in an order that is not theirs by ID.
type ordered struct {
	*fake
	step string
	give []record.UUID
}

func (o *ordered) InOrder(st Step) bool { return st.ID == o.step }

func (o *ordered) Participants(ctx context.Context, r Request) ([]record.UUID, error) {
	if r.Step.ID == o.step {
		return o.give, nil
	}
	return o.fake.Participants(ctx, r)
}

// The instances of a step with an order begin in it, and those of any other step by their IDs. The same one twice is refused.
func TestTheOrderOfAnAction(t *testing.T) {
	for _, give := range [][]record.UUID{{nodeY, nodeX}, {nodeX, nodeY}} {
		w := newWorld(t)
		c := w.begin(TriggerPlacement)
		c.cfg.Installer = &ordered{fake: w.fake, step: "I3", give: give}
		if _, err := c.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		got := map[uint16][]record.UUID{}
		for _, r := range c.cfg.Log.Records() {
			if r.Type == TypeIntent && r.Instance != nil {
				got[r.Step] = append(got[r.Step], *r.Instance)
			}
		}
		if !slices.Equal(got[codeI3], give) || !slices.Equal(got[codeI3-1], []record.UUID{nodeX, nodeY}) {
			t.Fatalf("I3 %v, I2 %v", got[codeI3], got[codeI3-1])
		}
	}
	w := newWorld(t)
	c := w.begin(TriggerPlacement)
	c.cfg.Installer = &ordered{fake: w.fake, step: "I3", give: []record.UUID{nodeY, nodeX, nodeY}}
	c.cfg.Backoff.Retries = 0
	if _, err := c.Run(context.Background()); err == nil {
		t.Fatal("a participant twice")
	}
}
