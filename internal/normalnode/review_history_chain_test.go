package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// An intermediate launch can count without having written a complete
// frame. BuildReports then supplies two reports when it finds a partial
// tail. The second may describe a much older launch.
func TestReviewHistoryAcrossThreeLaunches(t *testing.T) {
	s := restartStreams(restartAuthority())[0]
	first := record.Launch{Node: s.Origin, Incarnation: id(88)}
	second := record.Launch{Node: s.Origin, Incarnation: id(11)}
	third := record.Launch{Node: s.Origin, Incarnation: id(42)}
	d := orderedLocalDisk{order: map[record.Launch]int{first: 1, second: 2, third: 3}}
	f := earlierFrame(t, s, first, 1, record.OriginOpen{Segment: id(22), MaximumBytes: 2048})
	torn := record.TornTail{Stream: s, Sequence: 2, Length: 17, SHA256: record.Hash{1}}
	before := recovery.Scan{Stream: s, Frames: []recovery.Frame{f}, Inspection: segment.OriginInspection{Last: &f.Ref, VerifiedThrough: 1, Torn: &torn}}
	rs, err := recovery.BuildReports(before, recovery.ReportInput{Authority: record.Hash{3}, Attempt: id(74), Previous: second, Successor: third, Exclusion: record.Hash{5}})
	if err != nil || len(rs) != 2 || rs[0].Payload.Old != second || rs[1].Payload.Old != first {
		t.Fatalf("expected two re-seals: %d %v", len(rs), err)
	}
	frames := []recovery.Frame{f}
	for _, r := range rs {
		rec, err := record.DecodeNormal(r.Raw)
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, recovery.Frame{Raw: r.Raw, Ref: r.Ref, Record: rec})
		if err := d.checkAuthors(recovery.Scan{Stream: s, Frames: frames}); err != nil {
			t.Fatalf("prefix through %d refused: %v", len(frames), err)
		}
	}
}

// Takeover 02, G-04, requires the successor's first frame of a
// continued stream to be its report. An increasing author alone cannot
// establish a legal continuation.
func TestReviewHistoryFirstFrameOfContinuation(t *testing.T) {
	s := restartStreams(restartAuthority())[0]
	old := record.Launch{Node: s.Origin, Incarnation: id(97)}
	next := record.Launch{Node: s.Origin, Incarnation: id(32)}
	d := orderedLocalDisk{order: map[record.Launch]int{old: 1, next: 2}}
	f := earlierFrame(t, s, old, 1, record.OriginOpen{Segment: id(11), MaximumBytes: 2048})
	g := earlierFrame(t, s, next, 2, record.ReplicaPolicy{Authority: record.Hash{3}, Volume: s.Volume, Replica: id(4), Serial: 1, Policy: record.PolicyIncremental, Reason: record.PolicyReasonOperator, Approval: record.Hash{1}})
	p := record.LifetimeReport{Authority: record.Hash{3}, Old: old, Successor: next, Attempt: id(74), VerifiedThrough: 2, Last: &g.Ref, Exclusion: record.Hash{2}}
	for _, mode := range []string{"absent", "late", "late-torn"} {
		t.Run(mode, func(t *testing.T) {
			frames := []recovery.Frame{f, g}
			report := p
			if mode == "late-torn" {
				report.Torn = &record.TornTail{Stream: s, Sequence: 3, Length: 7, SHA256: record.Hash{4}}
			}
			if mode != "absent" {
				frames = append(frames, earlierFrame(t, s, next, 3, report))
			}
			if err := d.checkAuthors(recovery.Scan{Stream: s, Frames: frames}); !errors.Is(err, segment.ErrCorrupt) {
				t.Fatalf("successor wrote before report: %v", err)
			}
		})
	}
}

// The second report is for the immediate predecessor, its prefix and
// Last are exact and the report frames agree on the attempt. Only the
// first report could have replaced the torn frame.
func TestReviewHistorySecondReportTorn(t *testing.T) {
	s := restartStreams(restartAuthority())[0]
	old := record.Launch{Node: s.Origin, Incarnation: id(97)}
	gap := record.Launch{Node: s.Origin, Incarnation: id(99)}
	next := record.Launch{Node: s.Origin, Incarnation: id(32)}
	d := orderedLocalDisk{order: map[record.Launch]int{old: 1, gap: 2, next: 3}}
	f := earlierFrame(t, s, old, 1, record.OriginOpen{Segment: id(11), MaximumBytes: 2048})
	p := record.LifetimeReport{Authority: record.Hash{3}, Old: old, Successor: next, Attempt: id(74), VerifiedThrough: 1, Last: &f.Ref, Exclusion: record.Hash{2}}
	g := earlierFrame(t, s, next, 2, p)
	p.Old, p.VerifiedThrough, p.Last = gap, 2, &g.Ref
	p.Torn = &record.TornTail{Stream: s, Sequence: 3, Length: 7, SHA256: record.Hash{4}}
	last := earlierFrame(t, s, next, 3, p)
	if err := d.checkAuthors(recovery.Scan{Stream: s, Frames: []recovery.Frame{f, g, last}}); !errors.Is(err, segment.ErrCorrupt) {
		t.Fatalf("second report replaced a torn frame: %v", err)
	}
}
