package normalnode

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// refusing is A's journal that refuses the first certificate, unwritten.
type refusing struct {
	*fencedSource
	refused atomic.Bool
}

func (f *refusing) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	if ref, err := record.NormalReference(frame); err == nil && ref.Kind == record.NormalSelectionKind && !f.refused.Swap(true) {
		return record.NormalRef{}, segment.ErrNoRoom
	}
	return f.fencedSource.Append(ctx, frame)
}

// A holds C's COMMIT and its acceptance, but the certificate failed. That ends
// C's session. C sends the COMMIT again, and only the repeated step can then
// select the slot.
func TestClientAcceptedButNotSelected(t *testing.T) {
	c := newHolderWorld(t, 3500)
	source := &refusing{}
	c.machine(func(cl *closure) {
		source.fencedSource = &fencedSource{source: cl.source.source}
		cl.source.source = source
	})
	session := c.ac
	r, err := c.create(roleC, "file")
	if err != nil {
		t.Fatal(err)
	}
	c.until("A ends the session", func() bool { return !c.nodes[roleA].r.SessionReady(session) })
	c.nodes[roleC].r.CloseSession(session)
	if code := c.code(r); code != fsapi.IO {
		t.Fatalf("C's call: %v", code)
	}
	c.net.settle()
	c.net.open(roleA, roleC)
	c.until("A has nothing open", c.quiescent)
	c.writes(roleB, "of B")
	if names := c.slots(); !source.refused.Load() || !slices.Equal(names, []string{"file", "of B"}) {
		t.Fatalf("slots %q", names)
	}
}
