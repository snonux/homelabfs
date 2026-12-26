package recovery_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func TestLedgerRequiresExactReportBytes(t *testing.T) {
	w := newWorld(t)
	w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
	l := w.ledger(w.previous())
	if r := recovery.Reconcile(l, w.submission()); r.Hold != recovery.Running || len(r.Seal.Reports) != 1 {
		t.Fatal("empty stream still has one report", r)
	}
	for _, issue := range []string{"empty group", "changed view", "foreign epoch", "different operation"} {
		t.Run(issue, func(t *testing.T) {
			s := w.submission()
			report := &s.Reports[0]
			switch issue {
			case "empty group":
				s.Reports = nil
			case "changed view":
				report.Payload.Torn = &record.TornTail{Stream: report.Stream, Sequence: 1, Length: 1, SHA256: record.Hash{1}}
			default:
				rec, err := record.DecodeNormal(report.Raw)
				if err != nil {
					t.Fatal(err)
				}
				if issue == "foreign epoch" {
					rec.Stream.Epoch++
				} else {
					rec.Operation = uid(0xe4)
				}
				report.Stream = rec.Stream
				if report.Raw, err = record.EncodeNormal(rec); err != nil {
					t.Fatal(err)
				}
				if report.Ref, err = record.NormalReference(report.Raw); err != nil {
					t.Fatal(err)
				}
			}
			if r := recovery.Reconcile(l, s); r.Hold != recovery.Quarantined || len(r.Seal.Reports) != 0 {
				t.Fatalf("hold %v, reports %d", r.Hold, len(r.Seal.Reports))
			}
		})
	}
}
