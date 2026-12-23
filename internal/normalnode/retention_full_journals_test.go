package normalnode

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// journalLimits have room for the checkpoints of ten streams and two peers.
func journalLimits(instances int) segment.OriginLimits {
	return segment.OriginLimits{Instance: segment.Limits{Segments: 32, Bytes: 1 << 20}, Instances: instances}
}

// journals gives n so many earlier journals of one frame each.
func (m *fullModel) journals(n *fullNode, count int) {
	for range count {
		m.write(n)
		m.newJournal(n)
	}
	m.write(n)
}

// Every stream of a peer is pinned, also those of its earlier journals, so
// each needs its own room: else a full stream could not move all pins out of its
// oldest instance and would stay full for good (review round 4, B2).
func TestFullStreamsWithEarlierJournals(t *testing.T) {
	for _, instances := range []int{5, 16} {
		for _, filled := range []int{1, 3} {
			for _, early := range []bool{false, true} {
				t.Run(fmt.Sprintf("%d instances, %d full, before the first checkpoint %v", instances, filled, early), func(t *testing.T) {
					t.Parallel()
					for k := range 9 {
						limits := journalLimits(instances)
						if early {
							limits.Instance.Segments = 48 // two peers with nine streams and more
						}
						m := newFullModel(t, limits)
						m.journals(m.nodes[1], k)
						if early { // all have journals, and copies of all, but the new streams cover none
							m.journals(m.nodes[0], k)
							m.journals(m.nodes[2], k)
						}
						m.round()
						if early {
							for _, n := range m.nodes {
								m.newJournal(n)
							}
						}
						m.fill(m.nodes[:filled]...)
						m.drain(fmt.Sprintf("%d earlier journals", k))
					}
				})
			}
		}
	}
}

// restartFull lets full nodes begin so many new journals each, and fill them,
// before the others see one of them.
func (m *fullModel) restartFull(count int, nodes ...*fullNode) {
	m.fill(m.nodes...)
	for range count {
		for _, n := range nodes {
			m.newJournal(n)
			m.fill(n)
		}
	}
}

// A peer that restarts while the others are full begins a stream that they do
// not cover yet, though they cover its earlier ones. Three such streams share
// the peer's spare room: one checkpoint each, and one that discharges.
func TestPeerRestartsWhileFull(t *testing.T) {
	for _, instances := range []int{5, 16} {
		for _, k := range []int{0, 1, 4} {
			for restarting := 1; restarting <= 2; restarting++ {
				t.Run(fmt.Sprintf("%d instances, %d earlier, %d restarting", instances, k, restarting), func(t *testing.T) {
					t.Parallel()
					for restarts := 1; restarts <= 3; restarts++ {
						m := newFullModel(t, journalLimits(instances))
						m.journals(m.nodes[1], k)
						m.round()
						m.restartFull(restarts, m.nodes[1:1+restarting]...)
						m.drain(fmt.Sprintf("%d restarts", restarts))
					}
				})
			}
		}
	}
}

// The documented limit: two full nodes with four journals each that the other
// has not seen stay full. Reserve shows the used-up room, and a restart of one
// of them, with the same limits, ends it: it then knows all copies.
func TestUnseenJournalsOfFullNodes(t *testing.T) {
	m := newFullModel(t, journalLimits(5))
	m.round()
	a, b := m.nodes[0], m.nodes[1]
	m.restartFull(4, a, b)
	for range 30 {
		m.round()
	}
	if m.write(a) || m.write(b) {
		t.Fatal("four unseen journals did no harm: the documented limit is wrong")
	}
	for _, n := range []*fullNode{a, b} {
		if st := n.src.Reserve(); !st.Full || st.UsedUp == 0 || st.NoCheckpoints {
			t.Fatalf("node %d does not show it: %+v", n.id[15], st)
		}
	}
	m.restart(a)
	m.drain("a restart of one")
}

// Random work with new journals and absences leaves nobody full for good.
func TestFullStreamModelWithNewJournals(t *testing.T) {
	for seed := range uint64(12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(seed, 6))
			m := newFullModel(t, journalLimits(6))
			restarts := 0
			for step := range 300 {
				n, to := m.nodes[r.IntN(3)], m.nodes[r.IntN(3)]
				switch k := r.IntN(100); {
				case k < 45:
					for range 1 + r.IntN(16) {
						m.write(n)
					}
				case k < 65 && n != to:
					m.deliver(n, to, 1+r.IntN(30))
				case k < 80:
					m.flush(n)
				case k < 93 && !n.away:
					m.trim(n)
				case k < 95:
					n.away = !n.away
				case k < 98 && restarts < 2:
					restarts++
					m.newJournal(n)
				}
				if step%75 == 74 {
					m.drain(fmt.Sprintf("step %d", step))
					restarts = 0
				}
			}
		})
	}
}
