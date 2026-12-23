package normalnode

import "testing"

// The own stream is new (a fresh journal per lifetime) and the copies of k
// earlier journals of one peer are there. It fills before the first round, or
// right after it. Then more instances.
func TestR4FreshOwnStream(t *testing.T) {
	for _, roundFirst := range []bool{false, true} {
		for _, k := range []int{2, 3, 4, 5, 8, 12} {
			m := newFullModel(t, fullLimits)
			for j := range k {
				m.earlierJournal(m.nodes[1], byte(100+j))
			}
			if roundFirst {
				m.round()
			}
			m.fillAll(m.nodes[0])
			s := m.stuck(40)
			t.Logf("round first %v, %d earlier journals: stuck %v, trims %d, %+v", roundFirst, k, s, m.nodes[0].trims, m.nodes[0].src.Reserve())
			for _, more := range []int{2, 4, 8} {
				if len(s) == 0 {
					break
				}
				m.limits.Instances += more
				for _, n := range m.nodes {
					m.restart(n)
				}
				s = m.stuck(40)
				t.Logf("    %d instances: stuck %v, trims %d", m.limits.Instances, s, m.nodes[0].trims)
			}
		}
	}
}
