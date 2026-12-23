package normalnode

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

func manyLimits(frames, instances int) segment.OriginLimits {
	return segment.OriginLimits{Instance: segment.Limits{Segments: frames, Bytes: 1 << 20}, Instances: instances}
}

// takesWork reports whether n takes new work within so many rounds.
func (m *fullModel) takesWork(n *fullNode, rounds int) bool {
	for range rounds {
		if m.write(n) {
			return true
		}
		m.round()
	}
	return m.write(n)
}

// restartsUntilNamed lets one peer restart again and again, each time with a
// new journal, with rounds and little work between, until a node says that it
// has no room for more streams. It fails when new work stops at a node that
// does not say so, and returns the number of restarts.
func (m *fullModel) restartsUntilNamed(most int) int {
	m.t.Helper()
	looping, others := m.nodes[1], []*fullNode{m.nodes[0], m.nodes[2]}
	m.write(looping)
	for range 3 {
		m.round()
	}
	for k := 1; k <= most; k++ {
		left := others[0].src.Reserve().StreamsLeft
		m.newJournal(looping)
		m.write(looping)
		for range 4 {
			m.round()
		}
		for _, n := range others {
			s := n.src.Reserve()
			if s.NoCheckpoints {
				if left > 1 || s.StreamsLeft != 0 || !s.Full || !s.TooManyJournals || s.Earlier != k {
					m.t.Fatalf("restart %d: %d streams left before it, now %+v", k, left, s)
				}
				return k
			}
			if !m.takesWork(n, 60) {
				m.t.Fatalf("restart %d: new work at node %d stopped without a name: %+v", k, n.id[15], n.src.Reserve())
			}
		}
	}
	return most + 1
}

// However often a peer restarts within an epoch, new work stops only where the
// reserve names it, also with the smallest limits, and the streams that still
// fit are counted down to that (task hc5, N9 and N12).
func TestManyJournalsStopByName(t *testing.T) {
	for _, c := range []struct{ frames, instances, atLeast int }{
		{33, 2, 1}, {17, 3, 1}, {16, 5, 1}, {48, 5, 15}, {64, 4, 15}, {128, 3, 15},
		{8, 16, 12}, {16, 16, 28}, {12, 16, 20}, {16, 12, 18}, {24, 8, 15},
	} {
		t.Run(fmt.Sprintf("%dx%d", c.frames, c.instances), func(t *testing.T) {
			t.Parallel()
			k := newFullModel(t, manyLimits(c.frames, c.instances)).restartsUntilNamed(60)
			if k < c.atLeast || k > 60 {
				t.Fatalf("stopped at restart %d", k)
			}
			t.Logf("named at restart %d", k)
		})
	}
}

// A node with more copies than its limits hold still begins a new journal, as
// the daemon does at every start. It takes no new work, but it writes its
// checkpoints, so the other nodes are trimmed on (task hc5, N10).
func TestNewJournalWithTooManyCopies(t *testing.T) {
	m := newFullModel(t, manyLimits(16, 5))
	m.write(m.nodes[1])
	m.round()
	for range 14 {
		m.newJournal(m.nodes[1])
		m.write(m.nodes[1])
		for range 4 {
			m.round()
		}
	}
	a, busy := m.nodes[0], m.nodes[1]
	m.newJournal(a)
	m.round() // Flush fails the test when it finds no room for the first frame
	if s := a.src.Reserve(); nextSeq(a.src) == 1 || !s.NoCheckpoints || !s.TooManyJournals || s.StreamsLeft != 0 {
		t.Fatalf("next %d, %+v", nextSeq(a.src), s)
	}
	before := busy.trims
	for range 20 {
		m.fill(busy)
		m.round()
	}
	if busy.trims < before+5 || !m.takesWork(busy, 20) {
		t.Fatalf("the busy node: %d trims, %+v", busy.trims-before, busy.src.Reserve())
	}
	m.limits.Instances = 24
	for _, n := range m.nodes {
		m.restart(n)
	}
	m.drain("a higher bound")
}

// settle lets everyone work without new input. A node takes new work then, or
// says that its limits do not hold the streams; it reports whether one does.
func (m *fullModel) settle(why string) bool {
	m.t.Helper()
	named := false
	for _, n := range m.nodes {
		n.away = false
	}
	for _, n := range m.nodes {
		if !m.takesWork(n, 40) {
			if s := n.src.Reserve(); !s.NoCheckpoints || s.StreamsLeft != 0 {
				m.t.Fatalf("%s: node %d stopped without a name: %+v", why, n.id[15], s)
			}
			named = true
		}
	}
	return named
}

// Random work, absences and new journals near small limits: a node that stops
// says why.
func TestRandomJournalsStopByName(t *testing.T) {
	for _, l := range []segment.OriginLimits{manyLimits(8, 9), manyLimits(16, 6), manyLimits(16, 12), manyLimits(33, 3)} {
		for seed := range uint64(8) {
			t.Run(fmt.Sprintf("%dx%d,%d", l.Instance.Segments, l.Instances, seed), func(t *testing.T) {
				t.Parallel()
				r, m, begun := rand.New(rand.NewPCG(seed, 7)), newFullModel(t, l), 0
				for step := range 400 {
					n, to := m.nodes[r.IntN(3)], m.nodes[r.IntN(3)]
					switch k := r.IntN(100); {
					case k < 45:
						for range 1 + r.IntN(12) {
							m.write(n)
						}
					case k < 65 && n != to:
						m.deliver(n, to, 1+r.IntN(25))
					case k < 80:
						m.flush(n)
					case k < 92 && !n.away:
						m.trim(n)
					case k < 94:
						n.away = !n.away
					case k < 98 && begun < 2:
						begun++
						m.newJournal(n)
					}
					if step%50 == 49 {
						if m.settle(fmt.Sprintf("step %d", step)) {
							return
						}
						begun = 0
					}
				}
			})
		}
	}
}
