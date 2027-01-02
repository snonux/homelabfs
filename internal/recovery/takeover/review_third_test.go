package takeover

// The independent review of hb5 (docs/spec/Takeover/25-a-third-node-given-up.md).

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/vfs"
)

func reviewThirdWorld(t *testing.T, lost byte) (*world, *broker, Command) {
	t.Helper()
	w, b := fenced(t)
	a := *w.nodes[id(nodeB)]
	a.facts.By = launch(nodeA, lifeA)
	w.nodes[id(nodeA)] = &a
	delete(w.nodes, id(lost))
	w.close.Exclusion.Look = func(context.Context, record.NormalAuthority, [2]record.Launch) error { return nil }
	return w, b, Command{Volume: id(volume), LostNode: id(lost), Authority: w.hash, OwnerStays: true}
}

// C never joined. The one reading of the join records that would say so fails by itself once (B does not answer in time), and the next ones are right. Nothing
// says that C cannot be given up, and the attempt begins. It can never get past C3 then, with the volume closed.
func TestReviewThirdALookThatFailsIsNoWordThatCJoined(t *testing.T) {
	w, b, cmd := reviewThirdWorld(t, nodeC)
	s := w.sit(launch(nodeA, lifeA), newDisk(t, 1, vfs.Lose, vfs.Lose))
	if _, err := s.Start(t.Context(), cmd); err == nil {
		t.Fatal("with a reading that is right it is not refused")
	}
	var calls atomic.Int64
	w, b, cmd = reviewThirdWorld(t, nodeC)
	w.close.Exclusion.Domains = func(ctx context.Context, a record.NormalAuthority, pair [2]record.Launch) ([]fence.Domain, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("the other node did not answer")
		}
		return b.tells(ctx, a, pair)
	}
	s = w.sit(launch(nodeA, lifeA), newDisk(t, 1, vfs.Lose, vfs.Lose))
	a, err := s.Start(t.Context(), cmd)
	if err != nil {
		t.Logf("refused: %v", err)
		return
	}
	t.Errorf("the attempt began, and then: %s", s.waits(a))
}

// A gave one node up, and that attempt does not end. The node is back and says JOINS_CLOSED of itself, and the other one is lost. The next command at A is without the
// other node. A cold start passes over that name, as the promise of the new attempt lets the node in again (Node.lostIn), and here it is a refusal for good.
func TestReviewThirdTheNodeThatWasGivenUpIsNeeded(t *testing.T) {
	for lost, was := range map[byte]record.Launch{nodeB: launch(nodeB, lifeB), nodeC: launch(nodeC, lifeC)} {
		w, b, cmd := reviewThirdWorld(t, lost)
		b.knows = append(b.knows, was)
		for _, n := range w.nodes {
			if n.facts.By.Node != id(nodeA) {
				n.facts.Blocks = append(n.facts.Blocks, Line{Name: BlockJoinsClosed, Reason: "an attempt that gave this node up"})
			}
		}
		s := w.sit(launch(nodeA, lifeA), newDisk(t, 1, vfs.Lose, vfs.Lose))
		if _, err := s.Start(t.Context(), cmd); !slices.Equal(names(err), []string{BlockJoinsClosed}) { // that attempt may still go on, and only the next one that names it may use the node
			t.Errorf("node %d is lost: %v", lost, names(err))
		}
		cmd.Supersedes = []record.UUID{{1}}
		if _, err := s.Start(t.Context(), cmd); slices.Contains(names(err), BlockJoinsClosed) {
			t.Errorf("node %d is lost, and the attempt is named: %v", lost, names(err))
		}
	}
}
