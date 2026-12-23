package nfsfront

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// Task 3d5: Config.UnpinnedReads.

// frames is the position of the volume's journal: every pin and release is one
// frame and one operation of its history. A new segment adds two.
func (r *rig) frames() uint64 { return r.vol.Service.Status().SourcePosition.Sequence }

func smallFile(i int) (name string, data []byte) {
	return fmt.Sprintf("s%05d", i), bytes.Repeat([]byte(fmt.Sprintf("%06d.", i)), 146) // 1,022 bytes
}

// copyRig is a volume with n small files, just started.
func copyRig(t *testing.T, n int, unpinned bool) *rig {
	t.Helper()
	r := &rig{t: t, dir: filepath.Join(t.TempDir(), "vol"), unpinnedReads: unpinned, open: func(dir string) (*nfsdev.Volume, error) {
		return nfsdev.OpenWithBudget(context.Background(), dir, nfsbudget.Default())
	}}
	if err := initVolume(r.dir); err != nil {
		t.Fatal(err)
	}
	r.start()
	t.Cleanup(r.stop)
	c := r.dial()
	root := c.mnt("/")
	for i := range n {
		name, data := smallFile(i)
		st, fh := c.create(root, name, createGuarded, 0o644)
		if st == nfs3OK {
			st, _, _, _ = c.write(fh, 0, data, stableFileSync)
		}
		if st != nfs3OK {
			t.Fatalf("file %d: %d", i, st)
		}
	}
	_ = c.conn.Close() // a stop waits for open connections
	r.restart()
	return r
}

// copyOut lists the root and reads every file, as a copy to a new volume does,
// and stops the front end's references with a restart. It returns the frames
// the copy journaled and the time of its calls.
func copyOut(t *testing.T, r *rig, n int) (uint64, time.Duration) {
	t.Helper()
	c := r.dial()
	root := c.mnt("/")
	before, start := r.frames(), time.Now()
	files := c.list(true, root, 32<<10)
	if len(files) != n {
		t.Fatalf("%d files listed, want %d", len(files), n)
	}
	for i := range n {
		name, data := smallFile(i)
		st, fh := c.lookup(root, name)
		if st != nfs3OK {
			t.Fatalf("LOOKUP %s: %d", name, st)
		}
		if st, got, _ := c.read(fh, 0, 4096); st != nfs3OK || !bytes.Equal(got, data) {
			t.Fatalf("READ %s: %d, %d bytes", name, st, len(got))
		}
	}
	took := time.Since(start)
	_ = c.conn.Close()
	r.restart() // drops the references that were kept, and journals their releases
	return r.frames() - before, took
}

// TestCopyWithoutPins: a full copy of small files journals a pin and a release
// for each by default, and nothing with UnpinnedReads. The suite copies 100
// files; HFS_COPY_FILES=2000 is the measurement of docs/spec/Durability part 4.
func TestCopyWithoutPins(t *testing.T) {
	n := 100
	if v := os.Getenv("HFS_COPY_FILES"); v != "" {
		if _, err := fmt.Sscan(v, &n); err != nil {
			t.Fatal(err)
		}
	}
	for _, unpinned := range []bool{false, true} {
		r := copyRig(t, n, unpinned)
		frames, took := copyOut(t, r, n)
		again, tookAgain := copyOut(t, r, n)
		t.Logf("unpinned=%v: copy of %d files: %d frames in %v; again after a restart: %d frames in %v", unpinned, n, frames, took.Round(time.Millisecond), again, tookAgain.Round(time.Millisecond))
		if unpinned && frames+again != 0 {
			t.Errorf("copies without pins journaled %d and %d frames", frames, again)
		}
		// With 2,000 files the second copy fills the history up to the pins'
		// share, and the last files are then read without one (task xc5).
		if !unpinned && (frames < uint64(2*n) || again == 0) {
			t.Errorf("copies journaled %d and %d frames by default, want at least %d by the first", frames, again, 2*n)
		}
		r.stop()
	}
}

// flagGate records the lookups and opens that reach the service.
type flagGate struct {
	fsapi.Filesystem
	mu   sync.Mutex
	seen []fsapi.Command
}

func (g *flagGate) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	g.mu.Lock()
	if c.Operation == fsapi.Lookup || c.Operation == fsapi.Open || c.Unpinned {
		g.seen = append(g.seen, c)
	}
	g.mu.Unlock()
	return g.Filesystem.Dispatch(ctx, r, c)
}

// Only LOOKUP and READ ask for a reference without a pin, and by default
// nothing does. A file that is written, removed while it is known, and read
// again answers the same with and without.
func TestUnpinnedReadsAskOnlyForReads(t *testing.T) {
	for _, unpinned := range []bool{false, true} {
		t.Run(fmt.Sprintf("unpinned=%v", unpinned), func(t *testing.T) {
			g := &flagGate{}
			r := &rig{t: t, dir: filepath.Join(t.TempDir(), "vol"), limits: nfsdev.DefaultLimits(), unpinnedReads: unpinned, wrap: func(fs fsapi.Filesystem) fsapi.Filesystem { g.Filesystem = fs; return g }}
			if err := initVolume(r.dir); err != nil {
				t.Fatal(err)
			}
			r.start()
			t.Cleanup(r.stop)
			c := r.dial()
			root := c.mnt("/")
			st, fh := c.create(root, "f", createGuarded, 0o644)
			if st != nfs3OK {
				t.Fatal(st)
			}
			_ = c.conn.Close()
			r.restart()
			c = r.dial()
			defer func() { _ = c.conn.Close() }()
			if st, _ := c.lookup(root, "f"); st != nfs3OK {
				t.Fatal(st)
			}
			if st, _, _, _ := c.write(fh, 0, []byte("abc"), stableFileSync); st != nfs3OK {
				t.Fatal(st)
			}
			if st, got, _ := c.read(fh, 0, 10); st != nfs3OK || string(got) != "abc" {
				t.Fatalf("READ: %d %q", st, got)
			}
			if st := c.dirop(procRemove, root, "f"); st != nfs3OK {
				t.Fatal(st)
			}
			if st, _, _ := c.read(fh, 0, 10); st != nfs3ErrStale {
				t.Fatalf("READ of the removed file: %d, want STALE", st)
			}
			g.mu.Lock()
			defer g.mu.Unlock()
			reads, writes := 0, 0
			for _, s := range g.seen {
				reading := s.Operation == fsapi.Lookup || s.Operation == fsapi.Open && s.Flags.Access == fsapi.ReadOnly
				if s.Unpinned != (unpinned && reading) {
					t.Errorf("operation %v access %v asks for no pin: %v", s.Operation, s.Flags.Access, s.Unpinned)
				}
				if reading {
					reads++
				} else {
					writes++
				}
			}
			if reads < 2 || writes == 0 {
				t.Fatalf("fixture: %d reading and %d writing references", reads, writes)
			}
		})
	}
}
