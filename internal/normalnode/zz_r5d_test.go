package normalnode

import (
	"context"
	"testing"
)

// A node has more copies than its limits hold and restarts with a new journal,
// as the daemon does. What becomes of the other nodes, which are busy? And does
// a higher bound end it?
func TestR5FreshJournalTooManyCopies(t *testing.T) {
	m := newFullModel(t, r5Limits(16, 5))
	m.write(m.nodes[1])
	m.round()
	for range 14 {
		m.newJournal(m.nodes[1])
		m.write(m.nodes[1])
		for range 4 {
			m.round()
		}
	}
	a := m.nodes[0]
	t.Logf("before the restart: %+v", a.src.Reserve())
	m.newJournal(a)
	err := a.rcv.Flush(context.Background())
	t.Logf("node 2 after it: flush %v, next %d, %+v", err, nextSeq(a.src), a.src.Reserve())
	round := func() {
		for _, n := range m.nodes {
			for _, to := range m.nodes {
				if to != n {
					m.deliver(n, to, -1)
				}
			}
		}
		for _, n := range m.nodes {
			_ = n.rcv.Flush(context.Background())
		}
		for _, n := range m.nodes {
			m.trim(n)
		}
	}
	b := m.nodes[1] // its own stream is new and has few copies to cover
	start := b.trims
	for range 40 {
		m.fillAll(b)
		round()
	}
	t.Logf("busy node 3 after 40 rounds: trims %d, takes work %v, %+v", b.trims-start, m.write(b), b.src.Reserve())
	m.limits.Instances = 12
	for _, n := range m.nodes {
		m.restart(n)
	}
	t.Logf("12 instances and a restart: stuck %v %v", m.stuck(60), m.brief())
}
