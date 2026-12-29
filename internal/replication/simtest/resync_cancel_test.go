package simtest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The round of a replica ends in the middle of an install, when its first copy is changed.
// ROOT is written all the same: without it a changed copy takes no frame. Only the
// readback is cut, and the next open goes on from ROOT.
func TestACancelledInstallLeavesNoChangedCopyWithoutRoot(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 7834, vfs.Lose)
	p := f.behind()
	_, good := f.holders(p, -1)
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	rs := f.resync(p, good)
	rs.Failpoint = func(point string) error {
		if strings.HasPrefix(point, "copy:") {
			cancel()
		}
		return nil
	}
	if _, err := f.r.AdvanceResync(ctx, rs); ctx.Err() == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("no copy was changed, or another end: %v", err)
	}
	root := receiver.GatedDirectory(f.w.Authority.Cluster, f.w.volume, f.w.position().Generation) + "/ROOT"
	if _, err := f.disk.Stat(f.ctx, root); err != nil {
		t.Fatalf("a changed copy without ROOT: %v", err)
	}
	f.openOn(f.disk)
	for _, cut := range p.m.Sources {
		if st := f.r.Status(cut.Stream); st.Through < cut.Through {
			t.Fatalf("a copy goes on from %d, want at least %d", st.Through, cut.Through)
		}
	}
	f.replay(p)
}
