package segment

import (
	"context"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Tenth review of cl5 (REVIEW-cl5-10.md), question 1: is there an honest way to a full instance without its seal
// before the next frame?

const rcl10NoSeal = "an instance is full and has no seal before the next frame"

// rcl10Disk loses any choice of the names that no directory sync has followed. The simulator alone keeps the order of
// the names in one directory, which a real disk need not. liar: it says that the name of a new seal is synced and has
// it only in a buffer, which is the state that the question asks about.
type rcl10Disk struct {
	*vfstest.Cut
	liar bool
	last string
	open map[string]bool // names without a directory sync behind them
}

func (d *rcl10Disk) named(name string, err error) {
	if err == nil {
		d.last, d.open[name] = name, true
	}
}

func (d *rcl10Disk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.Cut.Open(ctx, name, flag, mode)
	if flag&os.O_CREATE != 0 {
		d.named(name, err)
	}
	return f, err
}

func (d *rcl10Disk) Rename(ctx context.Context, from, to string) error {
	err := d.Cut.Rename(ctx, from, to)
	if err == nil {
		delete(d.open, from)
	}
	d.named(to, err)
	return err
}

func (d *rcl10Disk) SyncDir(ctx context.Context, name string) error {
	if d.liar && strings.HasSuffix(d.last, ".seal") {
		return nil
	}
	err := d.Cut.SyncDir(ctx, name)
	if err == nil {
		maps.DeleteFunc(d.open, func(file string, _ bool) bool { return path.Dir(file) == name })
	}
	return err
}

// crash cuts the power. The simulator keeps every name, and what goes is chosen here.
func (d *rcl10Disk) crash(t *testing.T, rng *rand.Rand) {
	t.Helper()
	for _, name := range slices.Sorted(maps.Keys(d.open)) {
		if rng.IntN(2) == 0 {
			if err := d.Simulator.Unlink(t.Context(), name); err != nil {
				t.Fatal(err)
			}
		}
	}
	d.Crash()
}

// rcl10Write opens the stream and appends frames up to 8 by the way of an append or of a trim, until the cut.
func rcl10Write(t *testing.T, disk Backend, spooled bool) error {
	t.Helper()
	stream := originFixture().Stream
	// Like a copy: what a cut write left is set aside, and the stream goes on.
	s, _, err := OpenCutCopy(t.Context(), disk, stream, OriginLimits{Instance: Limits{Segments: 2, Bytes: 64 << 10}, Instances: 8}, nil)
	for err == nil && s.Next() <= 8 {
		if spooled {
			_, err = s.AppendSpooled(t.Context(), originFrame(t, s.Next()), "one")
		} else {
			_, err = s.Append(t.Context(), originFrame(t, s.Next()))
		}
	}
	return err
}

// rcl10Cuts cuts the power at every changing call, with every part of a write and every kind of loss, then starts again
// and cuts once more. It counts the cuts, the streams that go on to frame 8, and those that are called a lost seal.
func rcl10Cuts(t *testing.T, spooled, liar bool) (all, whole, noSeal int) {
	t.Helper()
	for seed := uint64(0); seed < 120; seed++ {
		rng := rand.New(rand.NewPCG(seed, 10))
		for left, hit := int(seed%5), true; hit; left += 5 {
			sim, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: vfs.LossMode(seed % 4), NamespaceLoss: vfs.Keep})
			if err != nil {
				t.Fatal(err)
			}
			mkdirOrigin(t, sim, originFixture().Stream)
			cut := func(at int) bool {
				disk := &rcl10Disk{Cut: &vfstest.Cut{Simulator: sim, Left: at, Part: int(seed) % 3}, liar: liar, open: map[string]bool{}}
				if err := rcl10Write(t, disk, spooled); err != nil && strings.Contains(err.Error(), rcl10NoSeal) {
					noSeal++
				}
				disk.crash(t, rng)
				all++
				return disk.Hit
			}
			hit = cut(left)
			cut(int(seed % 11 * 4))
			if err = rcl10Write(t, sim, spooled); err != nil && strings.Contains(err.Error(), rcl10NoSeal) {
				noSeal++
			} else if err == nil {
				whole++
			}
		}
	}
	return all, whole, noSeal
}

// An honest disk, also one that puts in any order what was not synced, never has that state. A disk that lies has it,
// which also shows that the look sees it.
func TestRcl10NoPowerCutLeavesAFullInstanceWithoutItsSeal(t *testing.T) {
	for _, spooled := range []bool{false, true} {
		if all, whole, bad := rcl10Cuts(t, spooled, false); bad != 0 || whole == 0 {
			t.Errorf("spooled %v: after %d of %d power cuts a healthy disk is called damaged, and %d streams go on", spooled, bad, all, whole)
		} else {
			t.Logf("spooled %v: %d power cuts, %d streams go on", spooled, all, whole)
		}
	}
	if all, _, bad := rcl10Cuts(t, false, true); bad == 0 {
		t.Errorf("%d power cuts of a disk that lies, and none is seen: this test proves nothing", all)
	} else {
		t.Logf("a disk that lies: %d of %d", bad, all)
	}
}
