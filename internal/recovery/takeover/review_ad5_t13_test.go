package takeover

// Attacks of the independent review of T13 on Controller.last (docs/reviews/REVIEW-ad5-t13.md). A test with Shows in its name
// passes while the finding is there; the cure turns it round.

import (
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A takeover went well. A second attempt began at this node, it may have stopped nodes, and a person moved its logs away; only the log
// of the volume still names it. The controller knows that it does not know (unsure), and says so.
func TestReviewT13AFinishedAttemptHidesNoUnknownOne(t *testing.T) {
	w, disk := newWorld(t), newDisk(t, 1, vfs.Keep, vfs.Keep)
	s := w.sit(launch(nodeC, lifeC), disk)
	first := s.start(w.command())
	if got := s.run(first); got != atD5 {
		t.Fatal(got)
	}
	_ = s.asks.Close()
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
	h := log.Header()
	h.Supersedes = nil
	if _, err := store.Create(t.Context(), id(201), launch(nodeC, 90), h, launch(nodeB, lifeB)); err != nil {
		t.Fatal(err)
	}
	root := "transition-v1/" + id(theCluster).String() + "/attempts/"
	if err := disk.Simulator.Rename(t.Context(), root+id(201).String(), "kept"); err != nil {
		t.Fatal(err)
	}
	next := w.sit(launch(nodeC, 91), disk)
	last, ok, err := next.Last(t.Context(), id(volume))
	if err != nil {
		t.Fatal(err)
	}
	if !next.unsure {
		t.Fatal("the controller does not know that it does not know")
	}
	if !ok || last.Reason != reasonUnknownAttempt || !last.Unsure {
		t.Fatalf("%v, %+v", ok, last)
	}
}
