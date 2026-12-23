package normalnode

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Ordinary running: a round every 8 frames, and one peer that takes a fresh
// journal every `every` rounds. The third node is away for a while, so the
// stream fills, and then comes back.
func TestR4JournalsWhileRunning(t *testing.T) {
	for _, instances := range []int{5, 16} {
		for _, awayFirst := range []bool{false, true} {
			for _, k := range []int{3, 4, 6, 10} {
				l := fullLimits
				l.Instances = instances
				m := newFullModel(t, l)
				m.round()
				m.nodes[2].away = awayFirst
				for j := range k {
					m.earlierJournal(m.nodes[1], byte(100+j))
					for i := range 8 {
						if !m.write(m.nodes[0]) {
							break
						}
						if i == 7 {
							m.round()
						}
					}
				}
				for range 60 {
					for range 8 {
						m.write(m.nodes[0])
					}
					m.round()
				}
				m.nodes[2].away = false
				t.Logf("%d instances, third away %v, %d journals: stuck %v, busy trims %d, %+v", instances, awayFirst, k, m.stuck(40), m.nodes[0].trims, m.nodes[0].src.Reserve())
			}
		}
	}
}

func r4Authority(s []*fullNode) record.NormalAuthority {
	a := deliveryAuthority()
	a.Admitted = nil
	for _, n := range s {
		a.Admitted = append(a.Admitted, n.id)
	}
	a.Volumes[0].Replicas = a.Admitted
	return a
}

// install makes s the set S of every node in it, as an install does.
func (m *fullModel) install(s []*fullNode) {
	m.t.Helper()
	a := r4Authority(s)
	m.nodes = s
	for _, n := range s {
		rcv, err := receiver.Open(context.Background(), receiver.Config{Backend: n.disk, Self: n.self, Authority: a, Volume: id(13),
			Own: n.src, OwnStream: deliveryStream(n.id), OwnLimits: m.limits, Interval: time.Second,
			Now: func() time.Time { m.clock = m.clock.Add(time.Hour); return m.clock }})
		if err != nil {
			m.t.Fatal(err)
		}
		n.rcv = rcv
		n.src.ExpectPeers(peersOf(a, n.id))
	}
}

func fiveNodes(t *testing.T, l segment.OriginLimits) (*fullModel, []*fullNode) {
	m := newFullModel(t, l)
	for _, n := range []byte{5, 6} {
		node := &fullNode{id: id(n), stream: deliveryStream(id(n)), self: record.Launch{Node: id(n), Incarnation: id(99)}, disk: newDisk(t, id(n))}
		if err := node.disk.Mkdir(context.Background(), gcIntents, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := node.disk.SyncDir(context.Background(), "."); err != nil {
			t.Fatal(err)
		}
		m.nodes = append(m.nodes, node)
		var err error
		if node.src, err = segment.OpenRollingOriginSource(context.Background(), node.disk, deliveryStream(node.id), l); err != nil {
			t.Fatal(err)
		}
		if err := node.src.ReserveRelease(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	}
	m.install(m.nodes)
	return m, m.nodes
}

func (m *fullModel) state() (out []string) {
	for _, n := range m.nodes {
		st := n.src.Reserve()
		out = append(out, fmt.Sprintf("%d:trims%d full%v peers%d+%d ck%d", n.id[15], n.trims, st.Full, st.Peers, st.Unlisted, st.Checkpoints))
	}
	return out
}

// Two nodes fill, then 1 to 3 more join at once, also full or empty.
func TestR4Join(t *testing.T) {
	for _, joiners := range []int{1, 2, 3} {
		for _, joinFull := range []bool{false, true} {
			for _, rounds := range []int{0, 1} {
				m, all := fiveNodes(t, fullLimits)
				m.install(all[:2:2])
				for range rounds {
					m.round()
				}
				m.fillAll(m.nodes...)
				if joinFull {
					m.fillAll(all[2 : 2+joiners]...)
				}
				m.install(all[: 2+joiners : 2+joiners])
				before := m.state()
				t.Logf("%d join, full %v, %d rounds before: stuck %v, %v -> %v", joiners, joinFull, rounds, m.stuck(40), before, m.state())
			}
		}
	}
}

// All five fill, use up room, then nodes leave for good one by one.
func TestR4Leave(t *testing.T) {
	for _, used := range []bool{false, true} {
		m, all := fiveNodes(t, fullLimits)
		m.install(all)
		m.round()
		for left := 4; left >= 2; left-- {
			m.fillAll(m.nodes...)
			if used { // the leaver's room is used: its frames are checkpointed, no trim
				for _, n := range m.nodes {
					for _, to := range m.nodes {
						if n != to {
							m.deliver(n, to, -1)
						}
					}
				}
				for range 3 {
					for _, n := range m.nodes {
						m.flush(n)
					}
				}
			}
			m.install(all[:left:left])
			before := m.state()
			t.Logf("room used %v, %d left in S: stuck %v, %v -> %v", used, left, m.stuck(40), before, m.state())
		}
	}
}

// S changes at random while streams fill; nobody trims while a node is out, so
// it can come back without a resync. At the end all are in S.
func TestR4RandomPeers(t *testing.T) {
	bad := 0
	for seed := range uint64(24) {
		r := rand.New(rand.NewPCG(seed, 9))
		m, all := fiveNodes(t, fullLimits)
		m.install(all)
		for step := range 160 {
			switch k := r.IntN(20); {
			case k < 9:
				for range 1 + r.IntN(8) {
					m.write(m.nodes[r.IntN(len(m.nodes))])
				}
			case k < 13:
				if n, to := m.nodes[r.IntN(len(m.nodes))], m.nodes[r.IntN(len(m.nodes))]; n != to {
					m.deliver(n, to, 1+r.IntN(20))
				}
			case k < 17:
				m.flush(m.nodes[r.IntN(len(m.nodes))])
			case k == 17:
				var s []*fullNode
				for len(s) < 2 {
					s = nil
					for _, n := range all {
						if r.IntN(3) > 0 {
							s = append(s, n)
						}
					}
				}
				m.install(s)
			}
			if step%40 == 39 {
				m.install(all)
				before := m.state()
				if s := m.stuck(40); len(s) > 0 {
					bad++
					t.Logf("seed %d step %d: stuck %v, %v -> %v", seed, step, s, before, m.state())
					break
				}
			}
		}
	}
	t.Logf("%d of 24 walks stuck", bad)
}
