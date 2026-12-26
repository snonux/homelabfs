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
