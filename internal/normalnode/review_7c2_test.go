package normalnode

import (
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// The word about B's set that a node remembers (review of the cures of 7c). Behind S2 it is that of the disk at both nodes, also after
// a repeat of S1 and S2, for the same attempt in a new process and for a second attempt in the same one.
func TestReview7c2TheWordIsThatOfTheDisk(t *testing.T) {
	for seed := range uint64(4) {
		m := newMix(t, 9940+seed, vfs.Lose)
		if !m.begin() {
			t.Fatal("dark")
		}
		rng := rand.New(rand.NewPCG(seed, 11))
		m.power[roleA].at = m.power[roleA].syncs + 30 + rng.IntN(60)
		m.works(rng, 6)
		m.over(t)
		stream, frames := m.ofA7b()
		x := m.stepsOf(m.promise, [2]int{len(frames), rng.IntN(len(frames) + 1)}, stream, frames)
		// a word that C made before S2 brought B's set does not stay
		if _, err := x.way.courier().Report(t.Context(), m.old, m.promise, x.node[1].self); err != nil {
			t.Fatal(err)
		}
		if w, err := x.node[1].keptWord(t.Context()); err != nil || w.Whole {
			t.Fatalf("seed %d: before S2 C says %+v: %v", seed, w, err)
		}
		for range 2 {
			if err := x.toS5(); err != nil {
				t.Fatal(err)
			}
			fresh := m.asks7c()
			for i, r := range x.node {
				was := r.memory().kept
				now, err := fresh.node[i].keptWord(t.Context())
				if err != nil || was == nil || was.word != now || !now.Whole {
					t.Fatalf("seed %d, node %d: remembered %+v, and the disk says %+v: %v", seed, i, was, now, err)
				}
			}
		}
		for i, r := range x.node { // another attempt asks this process: no word is there for it
			second := *r
			second.promise.Transition = id(231)
			if w, err := second.keptWord(t.Context()); err == nil {
				t.Fatalf("seed %d, node %d: %+v for an attempt that has no report here", seed, i, w)
			}
			if k := r.memory().kept; k == nil || k.attempt != r.promise.Transition {
				t.Fatalf("seed %d, node %d: an error took the word of the attempt before", seed, i)
			}
		}
	}
}
