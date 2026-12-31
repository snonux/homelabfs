package normalnode

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"path"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// B and C trimmed below starts of their own, and B let go of what lies there. Then the power of all three goes: B has no memory, and takes the
// journals of A, which A trimmed too or not. The pair goes on from the later start with every answered write.
func TestReview8aTheFileBehindStarts(t *testing.T) {
	for i, known := range [][2]int{{1, 1}, {2, 2}, {1, 2}, {2, 1}, {2, 0}, {0, 1}, {1, 0}, {0, 2}} {
		for _, cuts := range []bool{false, true} {
			for _, trimsA := range []bool{false, true} {
				t.Run(fmt.Sprint(known, cuts, trimsA), func(t *testing.T) {
					seed := uint64(12800 + i) //nolint:gosec // small
					rng := rand.New(rand.NewPCG(seed, 3))
					world := newStarted(t, seed, known, 6, cuts, rng)
					world.stands(rng)
					ctx := t.Context()
					if at := world.agreed[0].later(world.agreed[1]); trimsA && at.Serial > 0 {
						for _, c := range world.s.loaded(at).Checkpoint.Manifest.Sources {
							if c.Stream.Origin == world.old.Sequencer.Node {
								t.Log("A trims", world.s.trimmedIn(map[string]*vfs.Simulator{segment.OriginDirectory(c.Stream): world.disks[roleA]}, roleA, c.Stream, c.Through, false))
							}
						}
					}
					for _, role := range []int{roleB, roleC} {
						for of := range roles { // the helper that made the copies syncs no directory
							s := originStream(world.old, world.nodes[of].launch.Node, world.nodes[of].r.roles.cfg.Journal)
							for dir := copyDirectory(s); ; dir = path.Dir(dir) {
								if err := world.disks[role].SyncDir(ctx, dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
									t.Fatal(err)
								}
								if dir == "." {
									break
								}
							}
						}
					}
					for n, role := range []int{roleB, roleC} {
						world.boot(role)
						c := &world.nodes[role].r.roles.cfg
						c.Journal = id(byte(230 + n)) // each launch has one of its own
						c.runs.starts = &startsConfig{store: world.s.p[role].starts, takeovers: world.s.d}
						if _, err := world.journalsOf(role).Journal(ctx, originStream(world.old, world.nodes[role].launch.Node, c.Journal)); err != nil {
							t.Fatal(err)
						}
					}
					if !world.looksAt(roleB, world.old).runs.lost {
						t.Fatal("nothing is lost")
					}
					saved, err := SaveSequencerJournals(ctx, filepath.Join(t.TempDir(), "authority"), world.old, world.disks[roleA], world.journalsOf(roleA).limits)
					if err != nil {
						t.Fatal(err)
					}
					if err := world.takes(saved.File); err != nil {
						t.Fatal("B: ", err)
					}
					if d := world.looksAt(roleB, world.old); d.runs.lost || d.unknown != nil {
						t.Fatal("the plan:", d.runs, d.unknown)
					}
					began := time.Now()
					x := world.asks7c()
					if err := errors.Join(x.toS5(), x.toM4()); err != nil {
						t.Fatal(err)
					}
					e, _, err := x.node[0].seals.readEvidence(ctx)
					if err != nil {
						t.Fatal(err)
					}
					start, err := x.begins(roleB, e)
					if err != nil {
						t.Fatal(err)
					}
					if err := world.answered(start); err != nil {
						t.Error(err)
					}
					t.Log(saved.Frames, saved.Ends[0].Sequence, time.Since(began))
				})
			}
		}
	}
}
