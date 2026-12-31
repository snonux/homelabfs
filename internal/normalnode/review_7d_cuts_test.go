package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"path"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A node of the pair loses its power at a sync of I2 or I3, and the attempt is given up. The successor of the next one, which both nodes
// serve, has every answered write once, and nothing of the attempt before.
func TestReview7dAPowerCutInI3AndTheNextAttempt(t *testing.T) {
	for _, role := range []int{roleB, roleC} {
		t.Run(fmt.Sprint(role), func(t *testing.T) {
			t.Parallel()
			cuts := 0
			for at := 1; ; at += 6 {
				m := newMix(t, 9861, []vfs.LossMode{vfs.Lose, vfs.Keep}[at%2])
				if !m.begin() {
					t.Fatal("dark")
				}
				m.works(rand.New(rand.NewPCG(uint64(at%4), 31)), 7)
				m.over(t)
				stream, frames := m.ofA7b()
				last := selectionsIn(t, frames)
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
				if err := errors.Join(x.toS5(), x.toM4()); err != nil {
					t.Fatal(err)
				}
				disk.mu.Lock()
				disk.at = disk.syncs + at
				disk.mu.Unlock()
				if _, err := x.toI3(); disk.on(false) == nil {
					if err != nil {
						t.Fatalf("sync %d: without a cut: %v", at, err)
					}
					break
				}
				cuts++
				root.Crash()
				m.configs[role].Journal = id(220)
				m.boot(role)
				m.journalsOf(role).cuts.Store(true)
				p.Transition, p.Epoch, p.Term = id(202), p.Epoch+1, p.Term+1
				m.promise = p
				again := m.asks7c()
				if err := errors.Join(again.toS5(), again.toM4()); err != nil {
					_, why := again.node[i].read(t.Context())
					t.Fatalf("sync %d: the next attempt: %v\nits disk: %v", at, err, why)
				}
				asks, err := again.toI3()
				if err != nil {
					t.Fatalf("sync %d: %v", at, err)
				}
				for n := range 2 {
					k, _, err := again.node[n].inherits(t.Context(), asks[n])
					if err == nil {
						err = m.answered(k.runs.start)
					}
					if err != nil {
						t.Fatalf("sync %d, node %d: %v", at, n, err)
					}
				}
				if _, err := again.serves(asks); err != nil {
					t.Fatalf("sync %d: %v", at, err)
				}
				if !m.work(3) {
					t.Fatal("dark")
				}
				m.after(3)
			}
			if t.Logf("%d cuts", cuts); cuts == 0 {
				t.Error("no sync was met")
			}
		})
	}
}
