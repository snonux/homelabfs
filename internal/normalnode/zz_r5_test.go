package normalnode

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

func r5Limits(frames uint32, instances int) segment.OriginLimits {
	l := journalLimits(instances)
	l.Instance.Segments = int(frames)
	return l
}

func (m *fullModel) brief() (out []string) {
	for _, n := range m.nodes {
		s := n.src.Reserve()
		out = append(out, fmt.Sprintf("%d:trims%d full%v earlier%d usedUp%d noCk%v many%v spent%v ck%d", n.id[15], n.trims, s.Full, s.Earlier, s.UsedUp, s.NoCheckpoints, s.TooManyJournals, s.Spent, s.Checkpoints))
	}
	return out
}

// loop is a crash loop: every lifetime begins a journal and writes one frame,
// the last one goes on.
func (m *fullModel) loop(k int, nodes ...*fullNode) {
	for range k {
		for _, n := range nodes {
			m.newJournal(n)
			m.write(n)
		}
	}
}

// A crash loop of one, two or all nodes, unseen by the others, before or after
// all are full; then the current streams fill before the next round.
func TestR5CrashLoop(t *testing.T) {
	for _, instances := range []int{5, 16} {
		for looping := 1; looping <= 3; looping++ {
			for _, othersFull := range []bool{true, false} {
				t.Run(fmt.Sprintf("%dx%dloop,full first %v", instances, looping, othersFull), func(t *testing.T) {
					t.Parallel()
					for _, k := range []int{1, 2, 3, 4, 5, 8} {
						for _, burst := range []bool{false, true} {
							m := newFullModel(t, r5Limits(48, instances))
							m.round()
							if othersFull {
								m.fillAll(m.nodes...)
							}
							m.loop(k, m.nodes[:looping]...)
							if burst {
								m.fillAll(m.nodes...)
							}
							s := m.stuck(40)
							t.Logf("k%d burst %v: stuck %v %v", k, burst, s, m.brief())
							if len(s) > 0 {
								m.restart(m.nodes[0])
								t.Logf("   one restarted: stuck %v", m.stuck(40))
							}
						}
					}
				})
			}
		}
	}
}

// Two nodes loop unseen, and the way out is what a daemon does: a restart with
// yet another journal, not the same one.
func TestR5WayOutNewJournal(t *testing.T) {
	for _, k := range []int{4, 6} {
		m := newFullModel(t, r5Limits(48, 5))
		m.round()
		m.restartFull(k, m.nodes[0], m.nodes[1])
		s := m.stuck(40)
		m.newJournal(m.nodes[0])
		t.Logf("k%d: stuck %v; restart with a new journal: stuck %v %v", k, s, m.stuck(40), m.brief())
	}
}

// A peer restarts again and again with all else running and rounds between.
// When does new work stop at the others, what do they show one restart before,
// and what does a node do that then restarts with a new journal itself?
func TestR5RestartsInOneEpoch(t *testing.T) {
	for _, l := range []segment.OriginLimits{r5Limits(33, 2), r5Limits(48, 2), r5Limits(17, 3), r5Limits(8, 5), r5Limits(16, 5), r5Limits(48, 5), r5Limits(16, 16)} {
		m := newFullModel(t, l)
		m.write(m.nodes[1])
		m.round()
		m.round()
		stop := 0
		before := ""
		for k := 1; k < 100; k++ {
			before = fmt.Sprintf("%+v", m.nodes[0].src.Reserve())
			m.newJournal(m.nodes[1])
			m.write(m.nodes[1])
			for range 4 {
				m.round()
			}
			if !m.write(m.nodes[0]) {
				if s := m.nodes[0].src.Reserve(); s.NoCheckpoints {
					stop = k
					break
				}
				if s := m.stuck(20); len(s) > 0 {
					t.Logf("   k%d: stuck without NoCheckpoints %v %v", k, s, m.brief())
					stop = k
					break
				}
			}
		}
		t.Logf("%dx%d: new work stops at restart %d; one before: %s", l.Instance.Segments, l.Instances, stop, before)
		t.Logf("   now %v", m.brief())
		for more := range 6 {
			m.newJournal(m.nodes[0])
			err := m.nodes[0].rcv.Flush(context.Background())
			took := m.write(m.nodes[0])
			t.Logf("   node 2 restarts with a new journal (%d): flush %v, first frame taken %v, next %d, %+v", more, err, took, nextSeq(m.nodes[0].src), m.nodes[0].src.Reserve().Full)
			if err != nil {
				break
			}
			m.newJournal(m.nodes[1])
			m.write(m.nodes[1])
			m.deliver(m.nodes[1], m.nodes[0], -1)
			m.deliver(m.nodes[1], m.nodes[2], -1)
		}
	}
}

// The count of restarts of peers that the source allows, by limits.
func TestR5Capacity(t *testing.T) {
	for _, l := range []segment.OriginLimits{{}, {Instances: 2}, {Instances: 16}, r5Limits(33, 2), r5Limits(17, 3), r5Limits(16, 5), r5Limits(48, 5), r5Limits(16, 16)} {
		src, err := segment.OpenRollingOriginSource(context.Background(), newDisk(t, id(2)), deliveryStream(id(2)), l)
		if err != nil {
			t.Fatal(err)
		}
		if err := reserveFor(src, id(2)); err != nil {
			t.Fatal(err)
		}
		lo, hi := 0, 4000000
		if l.Instances == 0 {
			hi = 300000
		}
		if l.Instances == 16 && l.Instance.Segments == 0 {
			hi = 30000
		} else if l.Instances != 0 {
			hi = 3000
		}
		full := func(n int) segment.ReserveState {
			var c []record.OriginStream
			for i := range n + 2 {
				s := deliveryStream(id(byte(3 + i%2)))
				s.Journal[0], s.Journal[1], s.Journal[2] = byte(i>>16), byte(i>>8), byte(i)
				if s.Journal == (record.UUID{}) {
					s.Journal[5] = 1
				}
				c = append(c, s)
			}
			f, _ := segment.OpenRollingOriginSource(context.Background(), newDisk(t, id(2)), deliveryStream(id(2)), l)
			if err := reserveFor(f, id(2)); err != nil {
				t.Fatal(err)
			}
			f.ExpectCopies(c)
			return f.Reserve()
		}
		for lo < hi {
			mid := (lo + hi + 1) / 2
			if full(mid).NoCheckpoints {
				hi = mid - 1
			} else {
				lo = mid
			}
		}
		last := full(lo)
		t.Logf("limits %dx%d (max %d): %d restarts of peers in all; the last good state %+v", l.Instance.Segments, l.Instances, segment.MaxOriginInstances, lo, last)
	}
}

// Random journals near the limit: small instances, many streams, bursts,
// absences, plain and new-journal restarts of one node at a time (at most two
// between drains).
func TestR5Random(t *testing.T) {
	for _, l := range []segment.OriginLimits{r5Limits(8, 9), r5Limits(16, 6), r5Limits(16, 12), r5Limits(33, 3)} {
		t.Run(fmt.Sprintf("%dx%d", l.Instance.Segments, l.Instances), func(t *testing.T) {
			t.Parallel()
			drains, bad, closed := 0, 0, 0
			for seed := range uint64(30) {
				r := rand.New(rand.NewPCG(seed, 51))
				m := newFullModel(t, l)
				budget := 2
			walk:
				for step := range 400 {
					n, to := m.nodes[r.IntN(3)], m.nodes[r.IntN(3)]
					switch k := r.IntN(100); {
					case k < 45:
						for range 1 + r.IntN(12) {
							m.write(n)
						}
					case k < 63 && n != to:
						m.deliver(n, to, 1+r.IntN(25))
					case k < 80:
						m.flush(n)
					case k < 92 && !n.away:
						m.trim(n)
					case k < 94:
						n.away = !n.away
					case k < 97 && budget > 0:
						budget--
						m.newJournal(n)
					case k == 97 && budget > 0:
						budget = 0
						m.restart(n)
					}
					if step%50 == 49 {
						for _, x := range m.nodes {
							if x.src.Reserve().NoCheckpoints {
								closed++
								break walk
							}
						}
						drains++
						budget = 2
						if s := m.stuck(40); len(s) > 0 {
							for _, x := range m.nodes {
								if x.src.Reserve().NoCheckpoints {
									closed++
									break walk
								}
							}
							bad++
							t.Logf("seed %d step %d: stuck %v %v", seed, step, s, m.brief())
							break walk
						}
					}
				}
			}
			t.Logf("%d drains, %d stuck without a named reason, %d walks ended by NoCheckpoints", drains, bad, closed)
		})
	}
}
