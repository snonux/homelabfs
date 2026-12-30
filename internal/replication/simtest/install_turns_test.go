package simtest

import (
	"context"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// slowReadback waits with each read of an installed file until open is closed, and says so once.
type slowReadback struct {
	*vfs.Simulator
	on      bool // only of the goroutine that installs
	waiting chan struct{}
	open    chan struct{}
}

func (d *slowReadback) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag == os.O_RDONLY && strings.Contains(name, "/root-") && d.on {
		select {
		case d.waiting <- struct{}{}:
		default:
		}
		<-d.open
	}
	return d.Simulator.Open(ctx, name, flag, mode)
}

// An install reads the whole checkpoint back. A flush pass, which holds this node's own stream and
// so every write of the node, does not wait for that. What is due stays due.
func TestAFlushDoesNotWaitForAnInstall(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 7970, vfs.Lose)
	p := f.behind()
	d := &slowReadback{Simulator: f.disk, waiting: make(chan struct{}, 1), open: make(chan struct{})}
	if err := f.tryOpen(d, nil); err != nil {
		t.Fatal(err)
	}
	_, good := f.holders(p, -1)
	rs := f.resync(p, good)
	rs.Failpoint = func(at string) error {
		d.on = d.on || strings.HasPrefix(at, "copy:")
		return nil
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.r.AdvanceResync(context.Background(), rs)
		done <- err
	}()
	<-d.waiting
	flushed := make(chan error, 1)
	go func() { flushed <- f.r.Flush(context.Background()) }()
	select {
	case err := <-flushed:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the pass waits for the install")
	}
	close(d.open)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	f.replay(p)
	for _, s := range f.resynced() {
		if n := f.claimed(s); n == 0 {
			t.Errorf("nothing is confirmed of %s", s.Origin)
		}
	}
}
