package normalnode

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
)

// B takes the frames of a later start only as its pin has room, and the pin goes by the start that B noted as agreed. With C away and
// back, words lost, doubled and late, all goes on once C is back; and nobody notes a start that a node lacks.
func TestReviewThirdPinModel(t *testing.T) {
	ids := []record.UUID{{1}, {2}, {3}}
	hash := record.Hash{7}
	type node struct {
		at    uint64 // it keeps all to here
		noted uint64
	}
	dig := func(s uint64) record.Hash { return record.Hash{7, byte(s), byte(s >> 8)} }
	stood := 0
	for seed := range uint64(400) {
		rng := rand.New(rand.NewPCG(seed, 77))
		pin := uint64(1 + rng.IntN(3)) // starts that B's pin holds behind the noted one
		var a, b, c node
		all := []*node{&a, &b, &c}
		round := &startRound{hash: hash, partner: ids[1]}
		au := record.NormalAuthority{Sequencer: record.Launch{Node: ids[0]}, OwnerPartner: record.Launch{Node: ids[1]}, Admitted: ids}
		type word struct {
			to int
			q  *record.OrderStart
			p  *record.OrderStartProven
		}
		var net []word
		clock := time.Unix(0, 0)
		state := func() (x startState) {
			for s := max(a.noted, 1); s <= a.at; s++ {
				x.kept = append(x.kept, keepstore.KeptStart{Authority: hash, Serial: s, Digest: dig(s)})
			}
			if a.noted > 0 {
				x.agreed = keepstore.KeptStart{Authority: hash, Serial: a.noted, Digest: dig(a.noted)}
			}
			return x
		}
		step := func(away, makes, calm bool) {
			clock = clock.Add(startRetry)
			x := state()
			pair, agreed := round.pair(au, x)
			if agreed.Serial > 0 {
				if b.at < agreed.Serial || c.at < agreed.Serial {
					t.Fatalf("seed %d: A notes %d, B has %d and C %d", seed, agreed.Serial, b.at, c.at)
				}
				if b.noted < a.noted || c.noted < a.noted {
					t.Fatalf("seed %d: A notes %d, and %d is not noted by B (%d) and C (%d)", seed, agreed.Serial, a.noted, b.noted, c.noted)
				}
				a.noted = agreed.Serial
			} else if makes && pair.Serial == a.at && a.at-a.noted < 6 {
				a.at++
			}
			x = state()
			for i := 1; i < 3; i++ {
				if q, _ := round.question(ids[i], x, clock, time.Minute); q != nil {
					net = append(net, word{to: i, q: q})
				}
			}
			for range 6 {
				if len(net) == 0 {
					return
				}
				i := rng.IntN(len(net))
				w := net[i]
				if calm || rng.IntN(4) > 0 {
					net = slices.Delete(net, i, i+1)
				}
				if away && w.to == 2 || !calm && rng.IntN(5) == 0 {
					continue
				}
				if w.p != nil {
					round.voices[ids[w.to]].heard(*w.p)
					continue
				}
				n := all[w.to]
				if w.q.Agreed != nil {
					s := uint64(w.q.Agreed[1]) | uint64(w.q.Agreed[2])<<8
					if s > n.at {
						t.Fatalf("seed %d: node %d lacks the agreed start %d", seed, w.to, s)
					}
					n.noted = max(n.noted, s)
				}
				if w.q.Serial > n.at+1 || w.to == 1 && w.q.Serial > n.at && w.q.Serial > n.noted+pin {
					continue // the frames do not come
				}
				if w.q.Serial+1 < n.noted {
					continue // it let that one go
				}
				n.at = max(n.at, w.q.Serial)
				net = append(net, word{to: w.to, p: &record.OrderStartProven{Serial: w.q.Serial, Digest: w.q.Digest, Agreed: w.q.Agreed}})
			}
		}
		for range 6 {
			for range 40 {
				step(true, true, false)
			}
			for range rng.IntN(60) {
				step(false, true, false)
			}
		}
		for range 150 {
			step(false, false, true)
		}
		if a.noted != a.at || b.noted != a.at || c.noted != a.at {
			stood++
			if stood < 4 {
				t.Errorf("seed %d, pin %d: it stands still: A %+v, B %+v, C %+v", seed, pin, a, b, c)
			}
		}
	}
	t.Logf("%d of 400 stood still", stood)
}
