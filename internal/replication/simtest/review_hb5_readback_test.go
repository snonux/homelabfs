package simtest

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A transient open error on the assembled baseline. The files are intact,
// and the next read on the same live receiver can succeed.
type readbackDisk struct {
	*vfs.Simulator
	err error
}

func (d *readbackDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag == os.O_RDONLY && strings.Contains(name, "/root-") && strings.HasSuffix(name, "/baseline") && d.err != nil {
		err := d.err
		d.err = nil
		return nil, err
	}
	return d.Simulator.Open(ctx, name, flag, mode)
}

func TestReviewReadbackRetryRestoresCopies(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 7830, vfs.Keep)
	p := f.behind()
	_, good := f.holders(p, -1)
	fault := errors.New("assembled baseline temporarily unavailable")
	f.openOn(&readbackDisk{f.disk, fault})
	if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); !errors.Is(err, fault) {
		t.Fatalf("readback did not return the open error: %v", err)
	}
	if d, ok, err := f.r.InstalledCheckpoint(f.ctx); err != nil || !ok || d != p.d {
		t.Fatalf("expected the root to be readable again: %v, %v", ok, err)
	}
	// The driver returns at this point, without another AdvanceResync.
	for _, cut := range p.m.Sources {
		if st := f.r.Status(cut.Stream); st.Through < cut.Through {
			t.Fatalf("installed query left through %d, want at least %d", st.Through, cut.Through)
		}
	}
	if ph, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err != nil || ph != receiver.PhaseReplaying {
		t.Fatalf("retry: %s, %v", ph, err)
	}
	for _, cut := range p.m.Sources {
		if st := f.r.Status(cut.Stream); st.Through < cut.Through {
			t.Fatalf("replay started below the installed base: through %d, want at least %d", st.Through, cut.Through)
		}
	}
	f.replay(p)
}

// A caller with the checkpoint already in hand sends precisely its suffix.
// No status or installed checkpoint query intervenes between attempts.
func TestReviewReadbackRetryTakesSuffix(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 7831, vfs.Keep)
	p := f.behind()
	_, good := f.holders(p, -1)
	fault := errors.New("temporary read error")
	f.openOn(&readbackDisk{f.disk, fault})
	if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); !errors.Is(err, fault) {
		t.Fatalf("readback: %v", err)
	}
	if ph, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err != nil || ph != receiver.PhaseReplaying {
		t.Fatalf("retry: %s, %v", ph, err)
	}
	for _, cut := range p.m.Sources {
		f.ingest(cut.Stream, cut.Through+1, uint64(len(f.frames[cut.Stream])))
	}
	if ph := f.phase(p); ph != receiver.PhaseCurrent {
		t.Fatalf("phase after suffix: %s", ph)
	}
}
