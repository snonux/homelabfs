package takeover

import (
	"context"
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// anyStep does every step of a takeover at once, and proves nothing.
type anyStep struct{}

func (anyStep) Participants(context.Context, transition.Request) ([]record.UUID, error) {
	return []record.UUID{id(nodeB)}, nil
}

func (anyStep) Perform(_ context.Context, r transition.Request) (transition.Outcome, error) {
	groups := r.Step.Classes
	if groups == nil {
		groups = [][]uint8{{transition.ClassAcknowledge}}
	}
	out := transition.Outcome{Members: r.Header.Members}
	for i, g := range groups {
		size, ok := map[uint8]int{transition.ClassAuthority: 0, transition.ClassExclusion: 0, transition.ClassFence: 32, transition.ClassEtcd: 9, transition.ClassAcknowledge: 32}[g[0]]
		if !ok {
			size = 1
		}
		out.Evidence = append(out.Evidence, transition.Evidence{Class: g[0], Digest: sha256.Sum256([]byte{byte(i), byte(r.Step.Code)}), Locator: make([]byte, size)})
	}
	return out, nil
}

func (anyStep) Verify(context.Context, transition.Request, []transition.Evidence) (bool, error) {
	return true, nil
}

// After a takeover that went well no attempt has the volume, and the next launch says nothing of a controller that restarted.
func TestNothingIsLeftOfAFinishedAttempt(t *testing.T) {
	w, disk := newWorld(t), newDisk(t, 1, vfs.Keep, vfs.Keep)
	s := w.sit(launch(nodeC, lifeC), disk)
	first := s.start(w.command())
	if got := s.run(first); got != atD5 {
		t.Fatal(got)
	}
	_ = s.asks.Close()
	next := w.sit(launch(nodeC, 90), disk)
	if _, ok, err := next.Last(t.Context(), id(volume)); err != nil || !ok {
		t.Fatalf("before its end: %v, %v", ok, err)
	}
	store, err := transition.NewStore(disk, id(theCluster))
	if err != nil {
		t.Fatal(err)
	}
	log, err := store.Load(t.Context(), first.ID(), launch(nodeC, 90))
	if err != nil {
		t.Fatal(err)
	}
	c, err := transition.New(transition.Config{Log: log, Discoverer: anyStep{}, Closer: anyStep{}, Surveyor: anyStep{}, Selector: anyStep{}, Materializer: anyStep{}, Installer: anyStep{},
		Clock: s.clock, Backoff: transition.Backoff{Initial: 1, Max: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Run(t.Context()); err != nil || c.Result() != transition.Finished {
		t.Fatalf("%v, %v", c.Result(), err)
	}
	if last, ok, err := next.Last(t.Context(), id(volume)); err != nil || ok {
		t.Fatalf("%+v, %v, %v", last, ok, err)
	}
}
