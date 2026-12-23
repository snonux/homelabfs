package normalnode

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// stuck runs rounds with everybody back and returns who still has no room.
func (m *fullModel) stuck(rounds int) (out []byte) {
	for _, n := range m.nodes {
		n.away = false
	}
	for range rounds {
		m.round()
	}
	for _, n := range m.nodes {
		if !m.write(n) {
			out = append(out, n.id[15])
		}
	}
	return out
}

func (m *fullModel) fillAll(nodes ...*fullNode) {
	for _, n := range nodes {
		for m.write(n) {
		}
	}
}

// One node is away, so nobody can trim. The other two fill up and restart k
// times each. Then the third comes back.
func TestR3RestartsWhileOneIsAway(t *testing.T) {
	for _, instances := range []int{5, 16} {
		for _, k := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 10, 12, 14, 16} {
			limits := fullLimits
			limits.Instances = instances
			m := newFullModel(t, limits)
			m.round()
			m.fillAll(m.nodes...)
			for range 6 {
				m.round()
			}
			m.nodes[2].away = true
			m.fillAll(m.nodes[0], m.nodes[1])
			for range k {
				for _, n := range m.nodes[:2] {
					m.restart(n)
				}
				m.round()
			}
			left := []uint64{}
			for _, n := range m.nodes {
				left = append(left, uint64(16*instances)-frames(n))
			}
			out := m.stuck(60)
			t.Logf("%d instances, %d restarts each: free places %v, stuck after 60 rounds: %v", instances, k, left, out)
			if len(out) > 0 {
				trims := []int{}
				for _, n := range m.nodes {
					trims = append(trims, n.trims)
				}
				again := m.stuck(200)
				after := []int{}
				for _, n := range m.nodes {
					after = append(after, n.trims)
				}
				t.Logf("   200 more rounds: stuck %v, trims %v then %v, %+v", again, trims, after, m.nodes[0].src.Reserve())
				m.limits.Instances += 2
				for _, n := range m.nodes {
					m.restart(n)
				}
				t.Logf("   two more instances: stuck %v", m.stuck(20))
				break
			}
		}
	}
}

func frames(n *fullNode) (c uint64) {
	for _, in := range n.src.Instances() {
		if in.Sealed {
			c += 16
		} else {
			c += in.Last - in.First + 1
		}
	}
	return c
}

// Everybody is there, all are full, and each restarts k times between rounds.
func TestR3RestartsWhileFull(t *testing.T) {
	for _, k := range []int{1, 2, 3, 4, 6, 8, 12, 16} {
		m := newFullModel(t, fullLimits)
		m.round()
		m.fillAll(m.nodes...)
		for range k {
			for _, n := range m.nodes {
				m.restart(n)
			}
			for _, n := range m.nodes {
				m.flush(n)
			}
		}
		t.Logf("%d restarts of all three before any round: stuck %v", k, m.stuck(60))
	}
}

// The model of the slice without its bound on restarts, and with a holder that
// names a new checkpoint now and then.
func TestR3Random(t *testing.T) {
	for _, mode := range []string{"restarts", "holder", "both"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			bad, drains := 0, 0
			for seed := range uint64(12) {
				r := rand.New(rand.NewPCG(seed, 11))
				m := newFullModel(t, fullLimits)
				m.round()
				for step := range 400 {
					n, to := m.nodes[r.IntN(3)], m.nodes[r.IntN(3)]
					switch k := r.IntN(100); {
					case k < 45:
						for range 1 + r.IntN(8) {
							m.write(n)
						}
					case k < 62 && n != to:
						m.deliver(n, to, 1+r.IntN(20))
					case k < 77:
						m.flush(n)
					case k < 90 && !n.away:
						m.trim(n)
					case k < 92:
						n.away = !n.away
					case k < 96 && mode != "holder":
						m.restart(n)
					case k >= 96 && mode != "restarts":
						n.holds++
					}
					if step%100 == 99 {
						drains++
						if out := m.stuck(40); len(out) > 0 {
							bad++
							t.Logf("seed %d step %d: stuck %v", seed, step, out)
							break
						}
					}
				}
			}
			t.Logf("%s: %d of %d drains stayed full (%s)", mode, bad, drains, fmt.Sprint(fullLimits.Instances, " instances"))
		})
	}
}
