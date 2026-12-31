package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A node of the pair loses its power at any sync of S1 to M4, of its journals or of its control directory, and comes back as another
// launch. The next attempt ends well with every answered write, unless B's set was not whole: then it waits for A's own writes.
func TestReview7cAPowerCutAtEachSyncOfAnAttempt(t *testing.T) {
	all := os.Getenv("HOMELABFS_ALL_CUTS") != ""
	for _, role := range []int{roleB, roleC} {
		for _, control := range []bool{false, true} {
			t.Run(fmt.Sprintf("node %d, control %t", role, control), func(t *testing.T) {
				t.Parallel()
				step := 11
				if control {
					step = 4 // it has few syncs
				}
				if all {
					step = 1
				}
				cuts, waits, behindM2 := 0, 0, 0
				for at := 1 + role; ; at += step {
					m := newMix(t, 9860, []vfs.LossMode{vfs.Lose, vfs.Keep}[at/2%2])
					if !m.begin() {
						t.Fatal("dark")
					}
					m.works(rand.New(rand.NewPCG(uint64(at%4), 31)), 7)
					m.over(t)
					stream, frames := m.ofA7b()
					last := selectionsIn(t, frames)
					if len(last) == 0 {
						t.Fatal("A selected nothing")
					}
					p := m.promise
					p.Exclusions = []record.NormalRef{refOf7c(t, frames[last[len(last)/2]])}
					x := m.stepsOf(p, [2]int{len(frames), len(frames) / 2}, stream, frames)
					for _, r := range []int{roleB, roleC} { // the receiver syncs each directory that it makes
						for at := receiver.CopyDirectory(stream); at != "."; at = path.Dir(at) {
							if err := m.disks[r].SyncDir(t.Context(), path.Dir(at)); err != nil {
								t.Fatal(err)
							}
						}
					}
					i, disk, root := 0, m.power[role], m.control
					if role == roleC {
						i, root = 1, m.keeping.ofC
					}
					ctl := &power{Simulator: root}
					x.node[i].seals.root = ctl
					first, second := disk, ctl
					if control {
						first, second = ctl, disk
					}
					first.mu.Lock()
					first.at, first.each = first.syncs+at, func(int) {
						if first.gone {
							second.cut()
						}
					}
					first.mu.Unlock()
					err := x.toS5()
					if err == nil {
						err = x.toM4()
					}
					if first.on(false) == nil {
						if err != nil {
							t.Fatalf("sync %d: without a cut: %v", at, err)
						}
						break
					}
					cuts++
					if _, no := root.Stat(t.Context(), x.node[i].seals.evidence()); no == nil {
						behindM2++
					}
					second.cut()
					root.Crash()
					m.configs[role].Journal = id(220)
					m.boot(role)
					m.journalsOf(role).cuts.Store(true)
					p.Transition, p.Epoch, p.Term = id(202), p.Epoch+1, p.Term+1
					m.promise = p
					again := m.asks7c()
					err = again.toS5()
					if err == nil {
						err = again.toM4()
					}
					if errors.Is(err, survey.ErrOwnWrites) && role == roleB {
						if d, bad := again.node[0].read(t.Context()); bad != nil {
							t.Fatal(bad)
						} else if word, bad := survey.KeptWordOf(m.old, d.disk.Journals); bad != nil || word.Whole {
							t.Fatalf("sync %d: it waits, and the set is there: %+v, %v", at, word, bad)
						}
						waits++
						continue
					}
					if err != nil {
						_, why := again.node[i].read(t.Context())
						t.Errorf("sync %d: the next attempt: %v\nits disk: %v", at, err, why)
						continue
					}
					for n := range 2 {
						kept, err := again.node[n].seals.evidenceOf(t.Context(), again.q.Agreed.Ledger)
						if err != nil {
							t.Fatal(err)
						}
						start, err := m.begins([]int{roleB, roleC}[n], kept)
						if err != nil {
							t.Fatalf("sync %d: %v", at, err)
						}
						if digest, err := start.digest(); err != nil || digest != again.q.Agreed.History {
							t.Fatalf("sync %d: another history: %v", at, err)
						}
						if err := m.answered(start); err != nil {
							t.Fatalf("sync %d: %v", at, err)
						}
					}
				}
				t.Logf("%d cuts, %d of them wait for A's own writes, %d with the evidence there", cuts, waits, behindM2)
			})
		}
	}
}
