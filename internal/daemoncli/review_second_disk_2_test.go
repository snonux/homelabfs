package daemoncli

import (
	"testing"
	"time"
)

// C is away. D's delivery makes a pass with each tick, and not one behind the other without a pause.
func TestReviewAFailedDialBringsNoPassAtOnce(t *testing.T) {
	s := newClientClusterOf(t, 4)
	opts := retentionServeOptions
	opts.tick = 200 * time.Millisecond
	s.run(opts)
	root := s.root(3)
	s.must(3, createCommand(root, "first"))
	s.stopOne(2)
	s.await("the end of the session with C", func() bool {
		return !s.serves[3].node.Replication().SessionReady(s.session(3, 2))
	})
	time.Sleep(time.Second)
	before, _ := s.serves[3].catchUp.DeliveryObservation()
	time.Sleep(2 * time.Second)
	after, _ := s.serves[3].catchUp.DeliveryObservation()
	t.Logf("%d passes in 2 s with a tick of %v", after.Passes-before.Passes, opts.tick)
	if n := after.Passes - before.Passes; n > 30 {
		t.Errorf("%d passes in 2 s with a tick of %v", n, opts.tick)
	}
}
