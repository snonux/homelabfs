package normalnode

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

type historyDisk struct {
	fakeRestart
	frames []recovery.Frame
}

func (d historyDisk) Scan(_ context.Context, s record.OriginStream) (recovery.Scan, error) {
	return recovery.Scan{Stream: s, Frames: d.frames}, nil
}

func earlierFrame(t *testing.T, s record.OriginStream, who record.Launch, at uint64, body any) recovery.Frame {
	t.Helper()
	r := record.NormalRecord{Stream: s, Sequence: at, Operation: id(74), Creator: who, Payload: body}
	raw, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return recovery.Frame{Ref: ref, Raw: raw, Record: r}
}

func TestRestartHistoryRejectsCurrentOrUnknown(t *testing.T) {
	for _, which := range []string{"unknown", "current", "prior"} {
		t.Run(which, func(t *testing.T) {
			a := restartAuthority()
			n := proofNode(t, a)
			p, c := orderedDiscovery(t, a, n)
			prior, ok, err := n.PreviousLaunch(t.Context())
			if !ok || err != nil {
				t.Fatal(err)
			}
			who := prior
			if which == "unknown" {
				who.Incarnation = id(75)
			}
			if which == "current" {
				who.Incarnation = n.Identity().Incarnation
			}
			f := earlierFrame(t, p.streams[0], who, 1, record.OriginOpen{Segment: id(76), MaximumBytes: 2048})
			c.Disk = &historyDisk{frames: []recovery.Frame{f}}
			p.reader.err = nil
			p.answer.Continuous = false
			s, err := n.RunRestart(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			if which == "prior" {
				if !heldAtDiscovery(n, s) || p.calls != 1 {
					t.Fatalf("prior: %+v calls %d", s, p.calls)
				}
			} else if s.Hold != recovery.Quarantined || s.Phase != recovery.LocalVerify || !s.LocalEvidence || s.RecoveryReady || p.calls != 0 {
				t.Fatalf("unverified local history: %+v peer calls %d", s, p.calls)
			}
		})
	}
}

func TestRestartHistoryReports(t *testing.T) {
	s := restartStreams(restartAuthority())[0]
	old := record.Launch{Node: s.Origin, Incarnation: id(91)}
	next := record.Launch{Node: s.Origin, Incarnation: id(92)}
	d := orderedLocalDisk{order: map[record.Launch]int{old: 1, next: 2}}
	open := record.OriginOpen{Segment: id(76), MaximumBytes: 2048}
	first := earlierFrame(t, s, old, 1, open)
	report := record.LifetimeReport{Authority: record.Hash{1}, Old: old, Successor: next, Attempt: id(74), VerifiedThrough: 1, Last: &first.Ref, Exclusion: record.Hash{2}}
	check := func(name string, want bool, p record.LifetimeReport, extra ...recovery.Frame) {
		t.Helper()
		frames := []recovery.Frame{first, earlierFrame(t, s, next, 2, p)}
		err := d.checkAuthors(recovery.Scan{Stream: s, Frames: append(frames, extra...)})
		if (err == nil) != want {
			t.Errorf("%s: %v", name, err)
		}
	}
	policy := record.ReplicaPolicy{Authority: report.Authority, Volume: s.Volume, Replica: id(4), Serial: 1, Policy: record.PolicyIncremental, Reason: record.PolicyReasonOperator, Approval: record.Hash{1}}
	check("continuation", true, report, earlierFrame(t, s, next, 3, policy))
	check("old again", false, report, earlierFrame(t, s, old, 3, policy))
	wrong := report
	last := first.Ref
	last.SHA256[0] ^= 1
	wrong.Last = &last
	check("different prior bytes", false, wrong)
	wrong = report
	wrong.Old.Incarnation = id(93)
	check("unknown old", false, wrong)
	fake := first.Ref
	fake.Kind = record.NormalChoiceKind
	wrong = report
	wrong.Choices = []record.NormalRef{fake}
	check("invented choice", false, wrong)
}

func TestRestartHistoryOneBatch(t *testing.T) {
	s := restartStreams(restartAuthority())[0]
	launch := func(b byte) record.Launch { return record.Launch{Node: s.Origin, Incarnation: id(b)} }
	first, middle, last := launch(14), launch(15), launch(16)
	d := orderedLocalDisk{order: map[record.Launch]int{first: 1, middle: 2, last: 3}}
	f := earlierFrame(t, s, first, 1, record.OriginOpen{Segment: id(76), MaximumBytes: 2048})
	p := record.LifetimeReport{Authority: record.Hash{1}, Old: middle, Successor: last, Attempt: id(74), VerifiedThrough: 1, Last: &f.Ref, Exclusion: record.Hash{2}}
	g := earlierFrame(t, s, last, 2, p)
	p.Old, p.VerifiedThrough, p.Last = first, 2, &g.Ref
	for name, change := range map[string]func(*record.LifetimeReport){
		"old twice":         func(r *record.LifetimeReport) { r.Old = middle },
		"changed attempt":   func(r *record.LifetimeReport) { r.Attempt = id(99) },
		"changed proof":     func(r *record.LifetimeReport) { r.Exclusion = record.Hash{3} },
		"changed authority": func(r *record.LifetimeReport) { r.Authority = record.Hash{4} },
	} {
		r := p
		change(&r)
		h := earlierFrame(t, s, last, 3, r)
		if err := d.checkAuthors(recovery.Scan{Stream: s, Frames: []recovery.Frame{f, g, h}}); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
