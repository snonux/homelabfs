package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// Independent review of task 9d5, slice 6c1, second look. See REVIEW-9d5-6c.md.

// As TestAnswersHeldFragmentStays, but for the other way to a refusal: the DURABLE of
// a choice whose slot the memory role gave up (6c2). The choice is evidence of a
// claim that the view still has.
func TestR9d56c1HeldChoiceStays(t *testing.T) {
	c := newHolderWorld(t, 62400)
	c.writes(roleC, "one")
	c.writes(roleC, "two")
	cl, header := c.closureOfA(), c.net.b.header(roleC, roleA)
	tried := 0
	for _, f := range c.r9Sent(roleC, roleA) {
		ref, err := record.NormalReference(f.Body)
		if err != nil || ref.Kind != record.NormalChoiceKind {
			continue
		}
		empty, err := memory.New(memory.Config{Self: c.nodes[roleA].launch, Authority: c.authority, Baseline: record.Hash{1}, Limits: memoryLimits, Stream: noStream{}})
		if err != nil {
			t.Fatal(err)
		}
		whole := cl.recipient
		cl.recipient = empty
		err = cl.durable(t.Context(), header, record.Durable{Stream: ref.Stream, Through: ref.Sequence, Last: ref})
		cl.recipient = whole
		if _, held := cl.frames.Frame(ref); !held {
			t.Errorf("%v: the slot's evidence is gone", err)
		}
		tried++
	}
	if tried != 2 {
		t.Fatalf("%d choices", tried)
	}
}
