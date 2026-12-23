package normalnode

import (
	"context"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// pins says how many latest checkpoints of foreign streams lie in each
// instance of n's stream.
func (m *fullModel) pins(n *fullNode) string {
	frames, data := ownFramesFrom(m.t, n.src)
	last := map[record.OriginStream]uint64{}
	for _, f := range frames {
		if f.Ref.Kind != record.NormalFrontierKind {
			continue
		}
		r, err := record.DecodeNormal(data[f.Ref.Sequence])
		if err != nil {
			m.t.Fatal(err)
		}
		last[r.Payload.(record.NormalFrontier).Stream] = f.Ref.Sequence
	}
	out := ""
	for _, in := range n.src.Instances() {
		c := 0
		for _, s := range last {
			if in.First <= s && s <= in.Last {
				c++
			}
		}
		out += fmt.Sprintf(" [%d-%d pins %d]", in.First, in.Last, c)
	}
	return fmt.Sprintf("%d streams covered, frames per instance and pins:%s", len(last), out)
}

func (m *fullModel) uncovered(n *fullNode) int {
	c := 0
	for _, from := range m.nodes {
		if from == n {
			continue
		}
		for _, src := range append(append([]*segment.OriginSource{}, from.earlier...), from.src) {
			frames, _ := ownFramesFrom(m.t, src)
			if len(frames) == 0 {
				continue
			}
			need, err := n.rcv.Need(context.Background(), frames[0].Ref.Stream)
			if err != nil {
				m.t.Fatal(err)
			}
			if need.Checkpoint == nil {
				c++
			}
		}
	}
	return c
}

// Ordinary restarts of one peer, each with a new journal, everybody there, with
// some rounds after each one and some new work at node 2. No burst, no absence.
func TestR5Ordinary(t *testing.T) {
	for _, l := range []segment.OriginLimits{r5Limits(33, 2), r5Limits(17, 3), r5Limits(16, 5), r5Limits(48, 5), r5Limits(16, 16), r5Limits(64, 4), r5Limits(128, 3), r5Limits(128, 8)} {
		for _, work := range []int{1, 8} {
			t.Run(fmt.Sprintf("%dx%d,work%d", l.Instance.Segments, l.Instances, work), func(t *testing.T) {
				t.Parallel()
				m := newFullModel(t, l)
				m.write(m.nodes[1])
				for range 3 {
					m.round()
				}
				n := m.nodes[0]
				for k := 1; k < 130; k++ {
					m.newJournal(m.nodes[1])
					m.write(m.nodes[1])
					for range work {
						m.write(n)
					}
					for range 4 {
						m.round()
					}
					if m.write(n) {
						continue
					}
					s := m.stuck(60)
					if len(s) == 0 {
						continue
					}
					st := n.src.Reserve()
					t.Logf("new work stops for good after %d restarts: stuck %v, uncovered %d, %+v", k, s, m.uncovered(n), st)
					t.Logf("   %s", m.pins(n))
					m.restart(n)
					s = m.stuck(60)
					t.Logf("   same journal, same limits: stuck %v uncovered %d %+v", s, m.uncovered(n), n.src.Reserve())
					m.newJournal(n)
					err := n.rcv.Flush(context.Background())
					t.Logf("   new journal, same limits: flush %v, first frame taken %v, next %d, full %v", err, m.write(n), nextSeq(n.src), n.src.Reserve().Full)
					return
				}
				t.Logf("no stop in 130 restarts: %+v", n.src.Reserve())
			})
		}
	}
}

// Loops of all nodes, unseen: how many must restart to free them, and with the
// same journal or a new one.
func TestR5LoopOfAllWayOut(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		for _, first := range []int{1, 2, 3} {
			m := newFullModel(t, r5Limits(48, 5))
			m.round()
			m.loop(5, m.nodes...)
			m.fillAll(m.nodes...)
			before := m.stuck(40)
			for _, n := range m.nodes[:first] {
				if fresh {
					m.newJournal(n)
				} else {
					m.restart(n)
				}
			}
			t.Logf("stuck %v; %d restarted, new journal %v: stuck %v %v", before, first, fresh, m.stuck(60), m.brief())
		}
	}
}
