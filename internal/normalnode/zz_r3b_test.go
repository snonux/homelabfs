package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

func (m *fullModel) counts() (trims []int, st []segment.ReserveState) {
	for _, n := range m.nodes {
		trims, st = append(trims, n.trims), append(st, n.src.Reserve())
	}
	return trims, st
}

// The streams fill up before the first checkpoint about each other was
// written. No restart, one lease holder's checkpoint. The first `full` nodes
// fill, for several bounds.
func TestR3bFullBeforeFirstCheckpoint(t *testing.T) {
	for _, instances := range []int{5, 8, 16} {
		for _, full := range []int{1, 2, 3} {
			limits := fullLimits
			limits.Instances = instances
			m := newFullModel(t, limits)
			m.fillAll(m.nodes[:full]...)
			out := m.stuck(30)
			trims, st := m.counts()
			t.Logf("%d instances, %d full first: stuck %v, trims %v, %+v", instances, full, out, trims, st[0])
			if len(out) == 0 {
				continue
			}
			for _, n := range m.nodes {
				m.restart(n)
			}
			t.Logf("   after a restart of all: stuck %v", m.stuck(30))
			m.limits.Instances += 2
			for _, n := range m.nodes {
				m.restart(n)
			}
			t.Logf("   after two more instances: stuck %v", m.stuck(30))
		}
	}
}

// Two nodes know the third, but not each other: they were cut off from each
// other since their streams began.
func TestR3bPairWithoutCheckpoint(t *testing.T) {
	m := newFullModel(t, fullLimits)
	a, b, c := m.nodes[0], m.nodes[1], m.nodes[2]
	for range 3 {
		for _, n := range []*fullNode{a, b} {
			m.write(n)
			m.deliver(n, c, -1)
			m.write(c)
			m.deliver(c, n, -1)
			m.flush(n)
			m.flush(c)
		}
	}
	m.fillAll(a, b)
	out := m.stuck(30)
	trims, st := m.counts()
	t.Logf("cut off from each other: stuck %v, trims %v, %+v", out, trims, st)
}

// The peers were heard of (an empty stream's zero checkpoint) before filling.
func TestR3bZeroCheckpointFirst(t *testing.T) {
	m := newFullModel(t, fullLimits)
	for _, n := range m.nodes {
		for _, to := range m.nodes {
			if n != to {
				m.deliver(n, to, 0)
			}
		}
	}
	for _, n := range m.nodes {
		m.flush(n)
	}
	m.fillAll(m.nodes...)
	out := m.stuck(30)
	trims, _ := m.counts()
	t.Logf("zero checkpoints first: stuck %v, trims %v", out, trims)
}
