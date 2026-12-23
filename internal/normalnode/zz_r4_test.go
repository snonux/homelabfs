package normalnode

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// earlierJournal delivers the one frame of an earlier journal of from to every
// other node: what a daemon that takes a fresh journal per lifetime leaves.
func (m *fullModel) earlierJournal(from *fullNode, journal byte) {
	m.t.Helper()
	s := deliveryStream(from.id)
	s.Journal = id(journal)
	b, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: 1, Operation: id(80), Creator: record.Launch{Node: from.id, Incarnation: id(journal)},
		Payload: record.OriginOpen{Segment: id(70), MaximumBytes: 1024}})
	if err != nil {
		m.t.Fatal(err)
	}
	for _, n := range m.nodes {
		if n == from {
			continue
		}
		if rep, err := n.rcv.Ingest(context.Background(), from.id, b); err != nil || rep.Action != receiver.Appended {
			m.t.Fatalf("earlier journal: %+v %v", rep, err)
		}
	}
}

// One peer had k earlier journals, each with a checkpoint in the other nodes'
// streams. Then streams fill, and nobody writes anything new.
func TestR4EarlierJournals(t *testing.T) {
	for _, instances := range []int{5, 16} {
		for _, full := range []int{1, 3} {
			for _, k := range []int{0, 1, 2, 3, 4, 5, 6, 8} {
				l := fullLimits
				l.Instances = instances
				m := newFullModel(t, l)
				m.round()
				for j := range k {
					m.earlierJournal(m.nodes[1], byte(100+j))
				}
				m.round()
				for _, n := range m.nodes[:full] {
					for m.write(n) {
					}
				}
				stuck := m.stuck(40)
				var trims []int
				for _, n := range m.nodes {
					trims = append(trims, n.trims)
				}
				t.Logf("%d instances, %d full, %d earlier journals: stuck %v, trims %v", instances, full, k, stuck, trims)
				if len(stuck) > 0 {
					t.Logf("    %+v", m.nodes[0].src.Reserve())
					for _, n := range m.nodes {
						m.restart(n)
					}
					t.Logf("    after a restart of all: stuck %v", m.stuck(40))
				}
			}
		}
	}
}

var _ = segment.ErrNoRoom
