package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Limits where the held-back room fills whole instances exactly.
func TestR3cExactRoom(t *testing.T) {
	for _, l := range []segment.OriginLimits{
		{Instance: segment.Limits{Segments: 7, Bytes: 1 << 20}, Instances: 3},
		{Instance: segment.Limits{Segments: 8, Bytes: 1 << 20}, Instances: 3},
		{Instance: segment.Limits{Segments: 9, Bytes: 1 << 20}, Instances: 3},
		{Instance: segment.Limits{Segments: 8, Bytes: 1 << 20}, Instances: 4},
		{Instance: segment.Limits{Segments: 12, Bytes: 1 << 20}, Instances: 3},
		{Instance: segment.Limits{Segments: 24, Bytes: 1 << 20}, Instances: 2},
		{Instance: segment.Limits{Segments: 25, Bytes: 1 << 20}, Instances: 2},
		{Instance: segment.Limits{Segments: 24, Bytes: 1 << 20}, Instances: 3},
	} {
		src, err := segment.OpenRollingOriginSource(t.Context(), newDisk(t, id(2)), deliveryStream(id(2)), l)
		if err != nil {
			t.Fatal(err)
		}
		if err := reserveFor(src, id(2)); err != nil {
			t.Logf("%d frames x %d instances: start refused: %v", l.Instance.Segments, l.Instances, err)
			continue
		}
		for _, busy := range []int{1, 3} {
			m := newFullModel(t, l)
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
			stuck := []byte(nil)
			for range 8 {
				m.fillAll(m.nodes[:busy]...)
				if stuck = m.stuck(15); len(stuck) > 0 {
					break
				}
			}
			r := m.nodes[0].src.Reserve()
			trims, _ := m.counts()
			t.Logf("%d frames x %d instances, %d busy: stuck %v, trims %v, TooSmall %v NoCheckpoints %v Checkpoints %d", l.Instance.Segments, l.Instances, busy, stuck, trims, r.TooSmall, r.NoCheckpoints, r.Checkpoints)
		}
	}
}
