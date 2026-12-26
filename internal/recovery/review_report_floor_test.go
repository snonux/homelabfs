package recovery

import (
	"bytes"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The inspected disk ends with a lifetime report from an earlier attempt.
// The new plan also ends in reports. Only the first report is on disk.
func reviewFloorHistory(t *testing.T) (*Machine, record.Launch) {
	t.Helper()
	m := orderMachine()
	earlier := record.Launch{Node: m.cfg.Successor.Node, Incarnation: record.UUID{30}}
	first := record.Launch{Node: earlier.Node, Incarnation: record.UUID{29}}
	scan := reviewReportScan(t, m.scans[0].Stream, first, 44)
	reports, err := BuildReports(scan, ReportInput{
		Authority: m.hash, Previous: first, Successor: earlier,
		Attempt: record.UUID{31}, Exclusion: record.Hash{32},
	})
	if err != nil || len(reports) != 1 {
		t.Fatalf("first report: %d %v", len(reports), err)
	}
	saved := reports[0]
	rec, err := record.DecodeNormal(saved.Raw)
	if err != nil {
		t.Fatal(err)
	}
	scan.Frames = append(scan.Frames, Frame{Raw: saved.Raw, Ref: saved.Ref, Record: rec})
	scan.Inspection.VerifiedThrough, scan.Inspection.Last = 2, &saved.Ref
	scan.Inspection.Torn = &record.TornTail{Stream: scan.Stream, Sequence: 3, Length: 1, SHA256: record.Hash{33}}
	m.scans = []Scan{scan}
	if err := m.buildReports(); err != nil {
		t.Fatal(err)
	}
	if len(m.reports[earlier]) != 1 || len(m.reports[m.cfg.Previous]) != 1 {
		t.Fatal("expected one report per open launch")
	}
	return m, earlier
}

func TestReviewReportFloorRetry(t *testing.T) {
	m, earlier := reviewFloorHistory(t)
	copyOfFirst := slices.Clone(m.reports[m.cfg.Previous][0].Raw)
	s := m.submission(earlier)
	if len(s.Reports[0].Prior) != 1 || !bytes.Equal(s.Reports[0].Prior[0], copyOfFirst) {
		t.Fatal("missing proposed predecessor")
	}
	s.Reports[0].Prior[0][0] ^= 1
	s.Reports[0].Prior[0] = nil
	again := m.submission(earlier)
	if !bytes.Equal(again.Reports[0].Prior[0], copyOfFirst) ||
		!bytes.Equal(m.submission(m.cfg.Previous).Reports[0].Raw, copyOfFirst) {
		t.Fatal("returned predecessor changed the stored plan")
	}

	stream := m.scans[0].Stream
	known := []segment.DurableAssertion{{Stream: stream, Through: 2}, {Stream: stream, Through: 1}}
	if why := checkReportFloors(known, again.Reports); why != "" {
		t.Fatalf("on-disk report at position two should count: %s", why)
	}
	known[0].Through = 3
	if why := checkReportFloors(known, again.Reports); why != "short-asserted-durable" {
		t.Fatalf("first proposal counted as durable or lower assertion won: %q", why)
	}
}
