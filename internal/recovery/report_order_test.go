package recovery

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func orderMachine() *Machine {
	id := func(v byte) record.UUID { return record.UUID{v} }
	previous := record.Launch{Node: id(1), Incarnation: id(2)}
	successor := record.Launch{Node: id(1), Incarnation: id(3)}
	s := record.OriginStream{Cluster: id(4), Volume: id(5), Generation: id(6), Configuration: id(7), Epoch: 1, Origin: id(1), Journal: id(8)}
	c := Config{Previous: previous, Successor: successor, Attempt: id(9), Observed: func() record.Time { return record.Time{Seconds: 1} }}
	return &Machine{cfg: c, hash: record.Hash{10}, exclusion: record.Hash{11}, scans: []Scan{{Stream: s}}}
}

func TestReportOrderNoPartialRetry(t *testing.T) {
	m := orderMachine()
	if err := m.buildReports(); err != nil || len(m.reports[m.cfg.Previous]) != 1 {
		t.Fatalf("fixture %v", err)
	}
	m = orderMachine()
	m.scans = append(m.scans, Scan{})
	for range 2 {
		if err := m.buildReports(); err == nil {
			t.Fatal("invalid last stream accepted")
		}
		if m.reports != nil {
			t.Fatal("failed build exposed partial reports to the next reconciliation step")
		}
	}
}

func TestReportOrderIndependentStreams(t *testing.T) {
	m := orderMachine()
	recent := m.cfg.Previous
	older := recent
	older.Incarnation = record.UUID{1}
	m.cfg.PriorOrder = map[record.Launch]int{older: 1, recent: 2}
	if !m.cfg.validPriorOrder() {
		t.Fatal("valid order refused")
	}
	s := m.scans[0].Stream
	other := s
	other.Journal = record.UUID{23}
	m.reports = map[record.Launch][]Report{
		older:  {{Stream: s, Ref: record.NormalRef{Stream: s, Sequence: 2}}},
		recent: {{Stream: other, Ref: record.NormalRef{Stream: other, Sequence: 300}}},
	}
	if got := m.olds(); len(got) != 2 || got[0] != recent || got[1] != older {
		t.Fatalf("ordered by unrelated journal positions: %v", got)
	}
	for _, bad := range []map[record.Launch]int{
		{}, {older: 1}, {recent: 2}, {older: 2, recent: 1}, {older: 2, recent: 2}, {m.cfg.Successor: 1, recent: 2},
	} {
		m.cfg.PriorOrder = bad
		if m.cfg.validPriorOrder() {
			t.Errorf("accepted %v", bad)
		}
	}
}
