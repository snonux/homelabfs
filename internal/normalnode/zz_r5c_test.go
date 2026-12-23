package normalnode

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// How many streams until two standing nodes block each other below the capacity
// that NoCheckpoints knows? One peer restarts, all are there, four rounds after
// each restart. work < 0: both standing nodes fill up each time.
func TestR5Scaling(t *testing.T) {
	for _, l := range []segment.OriginLimits{r5Limits(8, 16), r5Limits(8, 32), r5Limits(12, 16), r5Limits(16, 12), r5Limits(16, 32), r5Limits(24, 16), r5Limits(24, 32), r5Limits(32, 16)} {
		for _, work := range []int{1, -1} {
			t.Run(fmt.Sprintf("%dx%d,work%d", l.Instance.Segments, l.Instances, work), func(t *testing.T) {
				t.Parallel()
				m := newFullModel(t, l)
				m.write(m.nodes[1])
				for range 3 {
					m.round()
				}
				a, c := m.nodes[0], m.nodes[2]
				for k := 1; k < 90; k++ {
					m.newJournal(m.nodes[1])
					m.write(m.nodes[1])
					if work < 0 {
						m.fillAll(a, c)
					} else {
						m.write(a)
					}
					for range 4 {
						m.round()
					}
					if m.write(a) && m.write(c) {
						continue
					}
					s := m.stuck(60)
					if len(s) == 0 {
						continue
					}
					again := m.stuck(200)
					t.Logf("stops after %d restarts: stuck %v, 200 more rounds %v; %v", k, s, again, m.brief())
					t.Logf("   node 2: %s", m.pins(a))
					t.Logf("   node 4: %s", m.pins(c))
					if a.src.Reserve().NoCheckpoints || c.src.Reserve().NoCheckpoints {
						return
					}
					m.newJournal(a)
					t.Logf("   node 2 restarts with a new journal: stuck %v", m.stuck(60))
					return
				}
				t.Logf("no stop in 90 restarts: %v", m.brief())
			})
		}
	}
}
