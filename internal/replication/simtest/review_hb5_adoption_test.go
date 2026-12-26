package simtest

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Let one copy finish adoption. The last copy temporarily fails to reopen
// its directory. Count reopen attempts only after publishing ROOT.
type adoptionDisk struct {
	*vfs.Simulator
	pointer, first, last string
	firstOpens           int
	fault                error
}

func (d *adoptionDisk) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	if _, err := d.Stat(ctx, d.pointer); err == nil {
		switch name {
		case d.first:
			d.firstOpens++
		case d.last:
			if d.fault != nil {
				return d.fault
			}
		}
	}
	return d.Simulator.Mkdir(ctx, name, mode)
}

func TestReviewAdoptRetriesOnlyUnfinishedCopies(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 7832, vfs.Keep)
	p := f.behind()
	f.write(NodeE, "extra")
	f.refresh()
	_, good := f.holders(p, -1)
	fault := errors.New("copy directory temporarily unavailable")
	cuts := p.m.Sources
	name := func(i int) string {
		return strings.Replace(segment.OriginDirectory(cuts[i].Stream), "origin-v3/", "replica-v3/", 1)
	}
	d := &adoptionDisk{Simulator: f.disk, fault: fault, first: name(0), last: name(len(cuts) - 1),
		pointer: receiver.GatedDirectory(f.w.Authority.Cluster, f.w.volume, f.w.position().Generation) + "/ROOT"}
	f.openOn(d)
	if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); !errors.Is(err, fault) {
		t.Fatalf("partial adoption: %v", err)
	}
	if _, ok, err := f.r.InstalledCheckpoint(f.ctx); ok || !errors.Is(err, fault) {
		t.Fatalf("claimed adoption with an unreadable copy: %v, %v", ok, err)
	}
	first := cuts[0]
	if uint64(len(f.frames[first.Stream])) <= first.Through {
		t.Fatal("no suffix for the adopted copy")
	}
	r, err := f.r.Ingest(f.ctx, first.Stream.Origin, f.frames[first.Stream][first.Through])
	if err != nil || r.Action != receiver.Appended {
		t.Fatalf("first copy stalled: %v %v", r.Action, err)
	}
	d.fault = nil
	if got, ok, err := f.r.InstalledCheckpoint(f.ctx); !ok || err != nil || got != p.d {
		t.Fatalf("adoption after retry: %v %v", ok, err)
	}
	if st := f.r.Status(first.Stream); st.Through != first.Through+1 || d.firstOpens != 1 {
		t.Fatalf("first copy reopened %d times, through %d, want %d", d.firstOpens, st.Through, first.Through+1)
	}
	f.replay(p)
}
