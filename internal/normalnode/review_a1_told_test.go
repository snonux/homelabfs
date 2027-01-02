package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// What C tells the clients of its calls behind a takeover from trimmed journals, held against the names in the history that the successor
// begins with (review of 250b3c90e). A's word PUBLISHED to C is lost at random, so calls stay in doubt below and above the agreed starts,
// and A's power goes anywhere behind them.
func TestReviewA1ToldIsWhatTheSuccessorHas(t *testing.T) {
	var ownBelow, listed, never, doubts atomic.Int64
	knowns := [][2]int{{1, 1}, {2, 2}, {1, 2}, {2, 1}, {2, 0}, {0, 2}, {0, 1}, {0, 0}}
	t.Run("worlds", func(t *testing.T) {
		for i := range 48 {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				known := knowns[i%len(knowns)]
				seed := uint64(77100 + i) //nolint:gosec // small
				rng := rand.New(rand.NewPCG(seed, 5))
				m := &pairMix{keeping: &keeping{powerWorld: newPowerWorldWith(t, seed, vfs.Lose, shortInstances)}, own: map[record.UUID]bool{}, ofC: map[record.UUID]bool{}}
				look5cOn(m.powerWorld)
				m.authority.ManifestSHA256 = record.RunsManifest()
				if !m.begin() {
					t.Fatal("dark")
				}
				x := &startedMix{pairMix: m, s: &begunWorld{powerWorld: m.powerWorld}}
				x.s.d = newTakeoverDisks(m.powerWorld)
				x.s.p = x.s.provers(x.s.d)
				for _, p := range x.s.p {
					p.frames = x.s.ofRunning
				}
				a, c := m.nodes[roleA].launch.Node, m.nodes[roleC].launch.Node
				lossy := func(one int) {
					mod := uint64(one)                            //nolint:gosec // small
					m.net.lose.set(func(f transport.Frame) bool { // stable for each message
						r, err := record.DecodeControl(f.Body)
						if err != nil || f.Source != a || f.Destination != c {
							return false
						}
						p, is := r.Payload.(record.Published)
						return is && (p.Grant.Sequence/3+seed)%mod == 0
					})
				}
				lossy(2)
				o, err := m.nodes[roleC].r.Origin()
				if err != nil {
					t.Fatal(err)
				}
				names := map[record.UUID]string{}
				ask := func(name string) {
					id := m.asksOfC(name)
					names[id], m.ofC[id] = name, false
				}
				n := 0
				x.starts(known, func(name string) {
					n++
					ask("c " + name)
					if x.s.done < 3 {
						x.s.done++
						if !m.work(x.s.done) {
							t.Fatal("no transaction")
						}
					}
					ask("c2 " + name)
				})
				m.power[roleA].at = m.power[roleA].syncs + 1 + rng.IntN(60)
				for k := range 7 {
					if m.dark() {
						break
					}
					if rng.IntN(3) == 0 {
						m.asks(fmt.Sprintf("own %d", k))
					} else {
						ask(fmt.Sprintf("late %d", k))
					}
				}
				m.power[roleA].cut()
				m.net.settle()
				m.over(t)
				m.power[roleA].at = 0
				chosen := x.stands(rng)
				if err := errors.Join(chosen.toS5(), chosen.toM4()); err != nil {
					t.Skipf("the takeover is refused: %v", err)
				}
				e, _, err := chosen.node[0].seals.readEvidence(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				start, err := chosen.begins(roleB, e)
				if err != nil {
					t.Fatal(err)
				}
				has := namesOf(start)
				old, hash := record.Hash{8}, record.Hash{9}
				r := &Replication{authority: &record.NormalAuthority{RecoveryGeneration: m.authority.RecoveryGeneration, Volumes: m.authority.Volumes}, hash: hash, roles: &roleState{}}
				r.roles.inherited.Store(&succession{hash: hash, before: []record.Hash{old}, runs: &inheritedRuns{start: start}})
				mount := &LabMount{client: &Client{ctx: t.Context(), repl: r}}
				for id, name := range names {
					st, there := o.Status(id)
					d := &doubt{operation: id, hash: old, origin: o}
					_, inHistory, err := (&Replication{hash: hash, authority: r.authority, roles: r.roles}).earlierAnswer(t.Context(), id)
					if err != nil {
						t.Fatal(err)
					}
					told, known := mount.becameOf(fsapi.Cred{}, fsapi.Command{Operation: fsapi.Unlink}, d)
					there = there && st.State != origin.Replied
					if there {
						doubts.Add(1)
					}
					switch _, own := d.itself(); {
					case inHistory:
						listed.Add(1)
					case own:
						if there {
							ownBelow.Add(1)
						}
					default:
						never.Add(1)
					}
					if shown := slices.Contains(has, name); !known || (told.Code == fsapi.OK) != shown {
						t.Errorf("%q (state %d, in the history %v): the client hears %v, known %v, and the successor has it: %v", name, st.State, inHistory, told.Code, known, shown)
					}
				}
			})
		}
	})
	t.Logf("%d in the history, %d in doubt with C's own result below the start, %d never; %d calls were in doubt", listed.Load(), ownBelow.Load(), never.Load(), doubts.Load())
	if ownBelow.Load() == 0 || listed.Load() == 0 {
		t.Error("one of the sources was not met")
	}
}
