//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// goneReader fails from the second Observe on: C then has A's floor and has sent no report.
type goneReader struct {
	*coord.Client
	looks int
}

func (r *goneReader) Observe(ctx context.Context, v record.UUID) (coord.Observation, error) {
	if r.looks++; r.looks > 1 {
		return coord.Observation{}, errors.New("the test ended this return")
	}
	return r.Client.Observe(ctx, v)
}

// Review of the cures of 9d5: C ends right behind A's floor, and its connection with it. A keeps
// its latch for good, so its receiver writes no checkpoint any more. A says that it is over and
// not that C is back, its journal stays as it is, nothing fails there, and A and B still stop.
func TestReviewAfterAFailedReturnAIsHeldAndStops(t *testing.T) {
	checkpoints := labRetireOptions().checkpoints
	x, m, o, c := cutLabFor(t, func(o *serveOptions) { o.checkpoints = checkpoints }, withLabGoesOn)
	o.checkpoints = checkpoints
	file := x.create(0, "file")
	x.turns(file, 0, 60)
	x.await("a floor", func() bool { return x.checkpoints(0).ProvenCut > 16 })
	x.reviewGone()
	d := orderedConnection(t, m, coord.Daemon)
	r := &goneReader{Client: d}
	o = c.of(o)
	o.grants, o.activations, o.restart = d, r, true
	o.replicaBoot = func() string { return strings.Repeat("0", 31) + "8" }
	x.startOne(2, o)
	x.await("the end of C's return", func() bool { return strings.Contains(x.logs[2].String(), "the test ended this return") })
	x.stopOne(2)
	began := time.Now()
	x.limit = 10 * o.timeout
	x.await("the end at A", func() bool { return strings.Contains(x.logs[0].String(), labOver) })
	t.Logf("A says so after %v, with a limit of %v; C looked %d times", time.Since(began), o.timeout, r.looks)
	if x.serves[0].node.Replication() == nil {
		t.Fatal("A has no replication")
	}
	count := func() (n int) {
		_ = filepath.WalkDir(filepath.Join(x.configs[0].ControlDir, "normal-journal"), func(p string, _ fs.DirEntry, err error) error {
			if err == nil && strings.HasSuffix(p, ".hfsn") {
				n++
			}
			return err
		})
		return n
	}
	before := count()
	time.Sleep(3 * time.Second)
	if now := count(); now != before {
		t.Errorf("A's journal has %d frames, then %d", before, now)
	}
	_, said, _ := strings.Cut(x.logs[0].String(), "node C is gone")
	if strings.Contains(said, "node C is back") {
		t.Errorf("A says that C is back")
	}
	for _, l := range strings.Split(said, "\n") {
		if strings.Contains(l, `"level":"ERROR"`) || strings.Contains(l, "receiver checkpoints") {
			t.Logf("A: %.300s", l)
		}
	}
	for _, m := range []int{0, 1} {
		began = time.Now()
		x.stopOne(m)
		if d := time.Since(began); d > 2*o.timeout {
			t.Errorf("daemon %d needs %v to stop", m, d)
		}
	}
}
