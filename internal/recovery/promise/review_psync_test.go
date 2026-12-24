package promise

import (
	"context"
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Finding 4. One volume's directory cannot be synced: Open refuses the store for every volume. Any other
// trouble inside one volume's directory quarantines that volume alone.
func TestReviewPSyncShowsOneVolumeStopsAll(t *testing.T) {
	sim := newSim(t, vfs.Lose, 1)
	openReady(t, sim, noGrants(), vol1, vol2)
	pred := authority(4, vol1, vol2)
	mustPromise(t, openReady(t, sim, noGrants(), vol1, vol2), pred, promiseFor(t, pred, 7, 6, 6, 1), nil, Accepted)
	l := Lineage{cluster1, gen1, vol2}
	if _, err := Open(context.Background(), &listRefused{Simulator: sim, dir: lineageDir(l)}, cfg); err != nil {
		t.Fatalf("the volume cannot be listed: %v", err)
	}
	if _, err := Open(context.Background(), &syncRefused{Simulator: sim, dir: lineageDir(l)}, cfg); err == nil {
		t.Fatal("cured; turn this test round")
	}
}

type listRefused struct {
	*vfs.Simulator
	dir string
}

func (d *listRefused) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if name == d.dir {
		return nil, errCrash
	}
	return d.Simulator.OpenDir(ctx, name)
}

// Finding 5, as finding 2 of REVIEW-ad5-t5.md. The store is put back by a plain copy, without a sync. Its files and the name of its top directory in the
// control root are not synced by Open: DUPLICATE is answered, and the power cut takes the promise away.
func TestReviewPSyncShowsACopyPutBackIsNotDurable(t *testing.T) {
	ctx := context.Background()
	pred := authority(4, vol1)
	p := promiseFor(t, pred, 7, 6, 6, 1)
	from := newSim(t, vfs.Lose, 1)
	mustPromise(t, openReady(t, from, noGrants(), vol1), pred, p, nil, Accepted)
	to := newSim(t, vfs.Lose, 2)
	copyTree(t, from, to, storeRoot)
	mustPromise(t, openReady(t, to, noGrants(), vol1), pred, p, nil, Duplicate)
	to.Crash()
	s, err := Open(ctx, to, cfg)
	if err != nil {
		return // torn and refused: safe
	}
	if _, err := s.Startup(ctx, Lineage{cluster1, gen1, vol1}, nil, noGrants()); err != nil {
		return
	}
	if err := s.Closed(pred); errors.Is(err, ErrClosed) {
		t.Fatal("cured; turn this test round")
	}
}

func copyTree(t *testing.T, from, to *vfs.Simulator, dir string) {
	t.Helper()
	ctx := context.Background()
	if err := to.Mkdir(ctx, dir, 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := from.OpenDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	entries, _ := d.ReadDir(ctx, vfs.MaxReadDir)
	for _, e := range entries {
		name := dir + "/" + e.Name
		if e.Info.Mode.IsDir() {
			copyTree(t, from, to, name)
			continue
		}
		raw := make([]byte, e.Info.Size)
		in, err := from.Open(ctx, name, os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = in.ReadAt(ctx, raw, 0)
		out, err := to.Open(ctx, name, os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := out.WriteAt(ctx, raw, 0); err != nil {
			t.Fatal(err)
		}
		_ = errors.Join(in.Close(), out.Close())
	}
}

type syncCount struct {
	*vfs.Simulator
	n int
}

func (d *syncCount) SyncDir(ctx context.Context, name string) error {
	d.n++
	return d.Simulator.SyncDir(ctx, name)
}

// The price of a start: one sync for each volume, and three for the levels above. It does not grow with the entries.
func TestReviewPSyncOpenSyncsOncePerVolume(t *testing.T) {
	sim := newSim(t, vfs.Lose, 1)
	pred := authority(4, vol1, vol2)
	mustPromise(t, openReady(t, sim, noGrants(), vol1, vol2), pred, promiseFor(t, pred, 7, 6, 6, 1), nil, Accepted)
	d := &syncCount{Simulator: sim}
	if _, err := Open(context.Background(), d, cfg); err != nil || d.n != 5 {
		t.Fatalf("%d syncs, %v", d.n, err)
	}
}
