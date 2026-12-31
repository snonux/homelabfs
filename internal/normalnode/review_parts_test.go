package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// badDisk fails one operation on the files whose name has part in it.
type badDisk struct {
	*vfs.Simulator
	part    string
	at, ops int
}

var errBadDisk = errors.New("an I/O error")

func (d *badDisk) step(name string) error {
	if !strings.Contains(name, d.part) {
		return nil
	}
	if d.ops++; d.ops == d.at {
		return errBadDisk
	}
	return nil
}

func (d *badDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if err := d.step(name); err != nil {
		return nil, err
	}
	f, err := d.Simulator.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	return badFile{f, d, name}, nil
}

func (d *badDisk) Stat(ctx context.Context, name string) (vfs.Info, error) {
	if err := d.step(name); err != nil {
		return vfs.Info{}, err
	}
	return d.Simulator.Stat(ctx, name)
}

type badFile struct {
	vfs.File
	d    *badDisk
	name string
}

func (f badFile) Stat(ctx context.Context) (vfs.Info, error) {
	return f.File.(vfs.Statter).Stat(ctx)
}

func (f badFile) ReadAt(ctx context.Context, p []byte, at int64) (int, error) {
	if err := f.d.step(f.name); err != nil {
		return 0, err
	}
	return f.File.ReadAt(ctx, p[:min(len(p), 4096)], at) // in small pieces
}

func (f badFile) WriteAt(ctx context.Context, p []byte, at int64) (int, error) {
	if err := f.d.step(f.name); err != nil {
		return 0, err
	}
	return f.File.WriteAt(ctx, p, at)
}

func (f badFile) Sync(ctx context.Context) error {
	if err := f.d.step(f.name); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

// One operation of the disk fails while a node brings its evidence from beside the seals into its store: a read of the one, or a write of the
// other. That is said as it is, and is no damage for which a base would be looked for. The next try of the same node takes the evidence.
func TestReviewPartsADiskThatFailsIsNoDamage(t *testing.T) {
	x, n, hash := toBeside(t)
	control := n.takeover.root
	for _, part := range []string{"beside", "arriving"} {
		for at := 1; ; at++ {
			own, err := vfs.NewSimulator(vfs.Config{})
			if err != nil {
				t.Fatal(err)
			}
			disk := &badDisk{Simulator: own, part: "arriving", at: at}
			node := x.startedAgain()
			hit := func() bool { return disk.ops >= at }
			if part == "beside" {
				seals := &badDisk{Simulator: x.control, part: x.node[0].seals.evidence(), at: at}
				node.takeover.root, disk.at = seals, 0
				hit = func() bool { return seals.ops >= at }
			}
			store, err := keepstore.OpenTakeovers(t.Context(), disk, "takeovers", keepstore.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			node.repl.roles.cfg.runs.takeovers = store
			writeRaw(t, node.takeover.successors.BasePath(hash), "no base", 0o600)
			err = node.takesBase(t.Context(), x.q.Successor, hash)
			if hit() != (err != nil) || err != nil && (!errors.Is(err, errBadDisk) || errors.Is(err, errSealDamaged) || errors.Is(err, ErrBaseFile)) {
				t.Fatalf("%s, operation %d: %v", part, at, err)
			}
			if err != nil {
				if _, ok := store.Digest(hash); ok || node.repl.roles.succeeds(hash) != nil {
					t.Fatalf("%s, operation %d: something is kept", part, at)
				}
				node.takeover.root = control
				if err := node.takesBase(t.Context(), x.q.Successor, hash); err != nil {
					t.Fatalf("%s, operation %d: the next try: %v", part, at, err)
				}
			}
			if digest, ok := store.Digest(hash); !ok || digest != x.q.Agreed.Ledger || !node.repl.roles.succeeds(hash).began() {
				t.Fatalf("%s, operation %d: %v", part, at, ok)
			}
			_ = os.Remove(node.takeover.successors.BasePath(hash))
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			if !hit() {
				if at < 4 {
					t.Errorf("%s: %d operations", part, at)
				}
				break
			}
		}
	}
}
