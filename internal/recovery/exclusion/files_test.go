package exclusion_test

import (
	"context"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
	"git.buetow.org/homelabfs/internal/transport"
)

// C3 with the broker behind files: the stop of a living A, and the recorded stop that the next attempt asks for.
func TestC3OverFiles(t *testing.T) {
	b, dir := newBench(t), t.TempDir()+"/fence"
	files, err := brokerfiles.NewClient(t.Context(), dir, transport.WallClock())
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() {
		for ; ctx.Err() == nil; time.Sleep(10 * time.Millisecond) {
			if _, err := brokerfiles.Serve(ctx, dir, b.rig.Client()); err != nil && ctx.Err() == nil {
				ended <- err
				return
			}
		}
		ended <- nil
	}()
	b.attach = func(c *exclusion.Config) { c.Broker = files }
	b.open()
	b.finish(b.attempt(9))
	b.end(9)
	b.finish(b.attempt(10))
	stop()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	b.counts(2, 1, 1)
}

// hasty ends each call at the broker long before a person could carry anything.
type hasty struct{ transport.Clock }

func (h hasty) WithTimeout(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 10*time.Millisecond)
}

// A person carries the files, and every answer comes when nobody waits in a call: at C3 and at I5 it counts all the same. Each thing is asked
// once, and the guest is stopped once.
func TestC3OverASlowCarrier(t *testing.T) {
	b, dir := newBench(t), t.TempDir()+"/fence"
	files, err := brokerfiles.NewClient(t.Context(), dir, transport.WallClock())
	if err != nil {
		t.Fatal(err)
	}
	b.attach = func(c *exclusion.Config) { c.Broker, c.Clock = files, hasty{c.Clock} }
	b.open()
	c := b.attempt(9)
	carried := func(step func() error) {
		t.Helper()
		var err error
		for range 12 {
			if err = step(); err == nil {
				return
			}
			b.rig.Clock.Advance(time.Hour)
			if _, err := brokerfiles.Serve(t.Context(), dir, b.rig.Client()); err != nil {
				t.Fatal(err)
			}
		}
		t.Fatal(err)
	}
	carried(func() error { _, err := b.step(c); return err })
	b.counts(2, 1, 1) // nobody heard in time that the guard stands, so the recorded stop is asked for behind the stop
	if len(b.closed(c)) == 0 {
		t.Fatal("not closed")
	}
	carried(func() error { _, err := b.again(c); return err })
	b.counts(3, 1, 1)
}
