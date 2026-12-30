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
