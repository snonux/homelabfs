package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// diceGrants throws an answer for each read, and keeps what the pass and the whole run saw.
type diceGrants struct {
	dice     *rand.Rand
	answered map[fsapi.UUID]bool // in this pass
	above    bool                // some grant was above the authority's epoch
}

func (g *diceGrants) GetGrant(_ context.Context, v fsapi.UUID) (coord.Allocation, error) {
	g.answered[v] = false
	switch n := g.dice.IntN(20); {
	case n < 3:
		return coord.Allocation{}, errAway
	case n < 5:
		return coord.Allocation{}, fmt.Errorf("%w: no permission", coord.ErrDenied)
	case n < 7:
		return coord.Allocation{}, errors.New("damaged")
	case n < 14:
		g.answered[v] = true
		return coord.Allocation{}, coord.ErrNotFound
	default:
		epoch := uint64(1)
		if n == 19 {
			epoch, g.above = 40, true
		}
		g.answered[v] = true
		return coord.Allocation{Revision: 7, Grant: coord.Grant{Format: 1, Cluster: id(1), Volume: v, PolicyRevision: 1,
			History: cluster.History{Generation: id(11), Configuration: id(77), Epoch: epoch, CoordinatorTerm: epoch}}}, nil
	}
}

// C26, by chance: three volumes, and each read of a grant is answered in another way. A node
// installs only in a pass in which every volume was answered, and never once a grant was above
// its authority. COMPLETE is told only if the store has the floor of each volume.
func TestReviewT64NoInstallWithoutEveryFloor(t *testing.T) {
	installs, closed := 0, 0
	for seed := range uint64(40) {
		g := &diceGrants{dice: rand.New(rand.NewPCG(seed, 64)), answered: map[fsapi.UUID]bool{}}
		h := twoVolumes(t, g)
		third := h.auth.Volumes[0]
		third.Volume, third.Generation, third.Configuration = id(33), id(34), id(35)
		h.change(func(a *record.NormalAuthority) { a.Volumes = append(h.auth.Volumes, third) })
		raw, err := record.EncodeNormalAuthority(h.auth)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(h.cfg.Replication.AuthorityFile, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		n := h.start()
		for pass := range 40 {
			if n.Replication().Installed() {
				if g.above || len(g.answered) != 3 {
					t.Fatalf("seed %d, pass %d: installed, above %v, answered %v", seed, pass, g.above, g.answered)
				}
				for v, ok := range g.answered {
					if !ok {
						t.Fatalf("seed %d, pass %d: installed without volume %v", seed, pass, v)
					}
				}
				installs++
				break
			}
			held, _ := n.Held()
			if held.Floor == FloorComplete {
				for _, v := range h.auth.Volumes {
					if _, state := n.floorOf(h.auth, v); state != FloorComplete {
						t.Fatalf("seed %d, pass %d: COMPLETE, but volume %v is %s", seed, pass, v.Volume, state)
					}
				}
				if held.Reason == HeldClosed {
					closed++
					break
				}
			}
			clear(g.answered)
			time.Sleep(time.Microsecond) // past the pause
			_, _ = n.InstallAuthority()
		}
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d installed, %d closed and complete", installs, closed)
	if installs == 0 || closed == 0 {
		t.Fatal("the test shows nothing")
	}
}
