package normalnode

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The loop beside the captures of a barrier. Both note that they began to write, and
// only the authority lease keeps them apart (run with -race).
func TestReviewLoopBesideBarrierCaptures(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	o := c.p.o
	o.Interval = 50 * time.Microsecond
	p, err := newCheckpointer(c.a, o)
	if err != nil {
		t.Fatal(err)
	}
	go p.run(p.ctx)
	capture := checkpointCapturer{p, c.in.Generation}
	for range 40 {
		if err := c.gate.Close(t.Context(), c.id); err != nil {
			t.Fatal(err)
		}
		got, err := capture.Capture(t.Context(), c.id)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Microsecond) // HELD: the storage snapshots
		if err := p.leased(t.Context(), func(ctx context.Context) error {
			if cur, ok, err := p.store.Current(); err != nil || !ok || cur.Digest != got.Checkpoint {
				return errors.Join(errors.New("the current checkpoint is not the set's"), err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := c.gate.Open(t.Context(), c.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}
