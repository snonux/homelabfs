package takeover

// S5 and what S2 refuses before it brings anything (docs/reviews/REVIEW-ad5-t8b.md, F1 to F3; task ad5).

import (
	"crypto/sha256"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// work is a frame that no recovery writes.
func (d *desk) work(by record.Launch, sequence uint64) []byte {
	return d.encode(by, sequence, record.OriginSeal{Segment: id(70), First: sequence - 1, Last: sequence - 1, Bytes: 1, SHA256: record.Hash{1}})
}

// counted counts the asks of each kind, before what else the test does.
func (d *desk) counted() map[uint8]int {
	asks, before := map[uint8]int{}, d.before
	d.before = func(q *ReportCall) error {
		if asks[q.Ask.What]++; before != nil {
			return before(q)
		}
		return nil
	}
	return asks
}

// What the disks of the two nodes show against each other ends the attempt by name, and what a person does comes first in what a
// status shows. S2 looks before it brings a node
// anything, and B is the first.
func TestWhatTheTwoDisksShow(t *testing.T) {
	a, b, c := launch(nodeA, lifeA), launch(nodeB, lifeB), launch(nodeC, lifeC)
	ends := func(d *desk, of record.Launch) uint64 { return uint64(len(d.papers[of.Node].frames[streamOf(of)])) }
	more := func(d *desk, at, of record.Launch, has uint64) {
		d.papers[at.Node].frames[streamOf(of)] = append(d.journal(of, int(has)), d.work(of, has+1))
	}
	for name, x := range map[string]struct {
		set    func(*desk)
		want   string
		says   string
		stored bool
	}{
		"C has more of B's journal": {func(d *desk) { more(d, c, b, ends(d, b)) }, "QUARANTINED(conflict:" + b.Incarnation.String() + ")", "that disk was set back, keep both", true},
		"B has more of C's journal": {func(d *desk) { more(d, b, c, ends(d, c)) }, "QUARANTINED(conflict:" + c.Incarnation.String() + ")", "that disk was set back, keep both", false},
		"a checkpoint at C has more of B's journal": {func(d *desk) {
			d.papers[c.Node].cuts = []record.SourceCut{{Stream: streamOf(b), Anchor: 1, Through: 9}}
		}, "QUARANTINED(conflict:" + b.Incarnation.String() + ")", "that disk was set back, keep both", true},
		"C has the beginning of a frame that B lacks": {func(d *desk) {
			d.papers[c.Node].began = []record.BegunFrame{{Stream: streamOf(b), Sequence: ends(d, b) + 1, Kind: record.NormalChoiceKind}}
		}, "QUARANTINED(conflict:" + b.Incarnation.String() + ")", "that disk was set back, keep both", true},
		"C has the beginning of a frame of a journal that B does not name": {func(d *desk) {
			gone := streamOf(b)
			gone.Journal = id(77)
			d.papers[c.Node].began = []record.BegunFrame{{Stream: gone, Sequence: 1, Kind: record.NormalFragmentKind}}
		}, "QUARANTINED(conflict:" + id(77).String() + ")", "that disk was set back, keep both", true},
		"two agreed starts at one slot": {func(d *desk) {
			d.papers[b.Node].start, d.papers[c.Node].start = &record.AgreedStart{Serial: 4, Digest: record.Hash{1}}, &record.AgreedStart{Serial: 4, Digest: record.Hash{2}}
		}, "QUARANTINED(conflict:starts)", "different agreed starts", true},
		"more than a report reads": {func(d *desk) { d.most = 100 }, "NEEDS_OPERATOR(report-too-large:" + b.Incarnation.String() + ")", "both nodes together have", false},
		"another frame of A in the middle": {func(d *desk) {
			d.papers[c.Node].frames[streamOf(a)] = d.journal(a, 5)
			d.papers[c.Node].frames[streamOf(a)][2] = d.filler(a, 3, 7)
		}, "NEEDS_OPERATOR(surveys-differ)", "give the command again", true},
		"a late frame of A": {func(d *desk) {
			d.before = func(q *ReportCall) error {
				if at := d.papers[b.Node]; q.Ask.What == record.ReportSurvey && len(at.frames[streamOf(a)]) == 5 {
					at.frames[streamOf(a)] = d.journal(a, 6)
				}
				return nil
			}
		}, "NEEDS_OPERATOR(surveys-differ)", "give the command again", true},
	} {
		t.Run(name, func(t *testing.T) {
			d := surveyed3(t)
			x.set(d)
			asks := d.counted()
			s := d.atC()
			at := s.start(d.command())
			if got := s.stops(at); got != x.want || !strings.Contains(at.detail, x.says) {
				t.Fatalf("%s: %s", got, at.detail)
			}
			if stored := asks[record.ReportStore] > 0; stored != x.stored {
				t.Fatalf("%d batches were brought", asks[record.ReportStore])
			}
		})
	}
}

// What is in a copy behind the report of its node and is no work says nothing: this very report, for one, comes with catch-up.
func TestAReportInACopyIsNoConflict(t *testing.T) {
	d := surveyed3(t)
	b := launch(nodeB, lifeB)
	n := len(d.papers[id(nodeB)].frames[streamOf(b)])
	d.papers[id(nodeC)].frames[streamOf(b)] = append(d.journal(b, n), d.filler(b, uint64(n)+1, 1))
	d.papers[id(nodeC)].cuts = []record.SourceCut{{Stream: streamOf(b), Anchor: 1, Through: uint64(n)}}
	s := d.atC()
	a := s.start(d.command())
	if got := s.stops(a); got == atI4 || strings.HasPrefix(got, "QUARANTINED") {
		t.Fatal(got, a.detail) // the frame differs from B's own one, which I2 finds in this fake
	}
}

// So does the beginning of such a frame, one of a frame that is there, one of A's journals, and one without a kind where only a recovery writes.
func TestABeginningThatIsNoConflict(t *testing.T) {
	d := surveyed3(t)
	b := streamOf(launch(nodeB, lifeB))
	n, newer := uint64(len(d.papers[id(nodeB)].frames[b])), b
	newer.Journal = id(77)
	d.papers[id(nodeC)].began = []record.BegunFrame{{Stream: b, Sequence: n + 1, Kind: record.NormalForwardedReportKind}, {Stream: b, Sequence: n, Kind: record.NormalChoiceKind},
		{Stream: b, Sequence: n + 2}, {Stream: newer, Sequence: 1}, {Stream: streamOf(launch(nodeA, lifeA)), Sequence: 99, Kind: record.NormalChoiceKind}}
	s := d.atC()
	if a := s.start(d.command()); s.run(a) != atI4 {
		t.Fatal(a.detail)
	}
}

// Both nodes are told the later one of the two agreed starts, and one that only one of them knows too.
func TestBothNodesBeginAtTheLaterStart(t *testing.T) {
	one, two := &record.AgreedStart{Serial: 4, Digest: record.Hash{1}}, &record.AgreedStart{Serial: 7, Digest: record.Hash{2}}
	for _, x := range [][3]*record.AgreedStart{{one, two, two}, {two, one, two}, {nil, one, one}, {one, nil, one}, {}} {
		d := surveyed3(t)
		d.papers[id(nodeB)].start, d.papers[id(nodeC)].start = x[0], x[1]
		s := d.atC()
		if a := s.start(d.command()); s.run(a) != atI4 || len(d.said) < 2 {
			t.Fatal(a.detail)
		}
		for _, said := range d.said {
			if (said.Start == nil) != (x[2] == nil) || said.Start != nil && *said.Start != *x[2] {
				t.Fatalf("a node is told %+v, and not %+v", said.Start, x[2])
			}
		}
	}
}

// The evidence of S5 has the digest once for both nodes. Each time that S5 is done each is asked under a new name, so
// neither answers with what it had made for another time.
func TestTheEvidenceOfS5(t *testing.T) {
	d := surveyed3(t)
	s := d.atC()
	a := s.start(d.command())
	if got := s.run(a); got != atI4 {
		t.Fatal(got, a.detail)
	}
	var digest []transition.Evidence
	for _, r := range a.log.Records() {
		if r.Type == transition.TypeComplete && r.Step == codeS5 {
			digest = slices.DeleteFunc(slices.Clone(r.Evidence), func(e transition.Evidence) bool { return e.Class != transition.ClassAcknowledge })
		}
	}
	if len(digest) != 1 || digest[0].Digest == (record.Hash{}) {
		t.Fatalf("%+v", digest)
	}
	looks := func() (out []record.UUID) {
		for _, said := range d.said {
			out = append(out, said.Look)
		}
		return out
	}
	first := looks()
	if len(first) != 2 || first[0] == first[1] {
		t.Fatalf("the two nodes were asked under %v", first)
	}
	again, err := a.surveyCloses(t.Context())
	if err != nil || !slices.ContainsFunc(again, func(e transition.Evidence) bool { return sameEvidence(e, digest[0]) }) {
		t.Fatal(again, err)
	}
	if all := looks(); len(all) != 4 || all[2] == all[3] || slices.Contains(first, all[2]) || slices.Contains(first, all[3]) {
		t.Fatalf("asked again under %v", all)
	}
}

// A digest that is none is no agreement, also if both nodes say the same.
func TestADigestThatIsNone(t *testing.T) {
	for _, says := range [][]byte{nil, make([]byte, 32), make([]byte, 31)} {
		d := surveyed3(t)
		d.after = func(q ReportCall, a *record.ReportPart) error {
			if q.Ask.What == record.ReportSurvey {
				a.Bytes, a.Total, a.Digest = says, uint64(len(says)), sha256.Sum256(says)
			}
			return nil
		}
		s := d.atC()
		a := s.start(d.command())
		if got := s.stops(a); !strings.HasPrefix(got, "NEEDS_OPERATOR(report-invalid:") {
			t.Fatalf("%d bytes: %s (%s)", len(says), got, a.detail)
		}
	}
}

// The frames of a report are let go once both nodes have it, and a step that is done again asks for them once more.
func TestTheControllerLetsTheFramesGo(t *testing.T) {
	d := surveyed3(t)
	s := d.atC()
	a := s.start(d.command())
	if got := s.run(a); got != atI4 {
		t.Fatal(got, a.detail)
	}
	for node, set := range a.survey.sets {
		if len(set.Frames) != 0 || len(set.Refs) == 0 {
			t.Fatalf("of node %s it has %d frames and %d names", node, len(set.Frames), len(set.Refs))
		}
	}
	delete(a.survey.kept, id(nodeB))
	if _, err := a.keptAt(t.Context(), id(nodeB)); err != nil || len(a.survey.sets[id(nodeC)].Frames) != 0 {
		t.Fatal(err)
	}
	// Another report than the one that S1 has in its evidence is none.
	delete(a.survey.kept, id(nodeB))
	p := d.papers[id(nodeC)]
	p.lives = append(p.lives, launch(nodeC, 99))
	clear(p.sealed)
	if _, err := a.keptAt(t.Context(), id(nodeB)); err == nil || !strings.Contains(err.Error(), "another report than before") {
		t.Fatal(err)
	}
}

// D1 adds up what both nodes have, of each journal the longer copy. What each of them has alone may fit.
func TestTheTwoNodesTogetherHaveTooMuch(t *testing.T) {
	a, b, c := streamOf(launch(nodeA, lifeA)), streamOf(launch(nodeB, lifeB)), streamOf(launch(nodeC, lifeC))
	const third = record.MaxReportWork / 3
	at := func(w ...uint64) []record.JournalWork {
		return []record.JournalWork{{Stream: a, Bytes: w[0]}, {Stream: b, Bytes: w[1]}, {Stream: c, Bytes: w[2]}}
	}
	for _, x := range []struct {
		atB, atC []record.JournalWork
		fits     bool
	}{
		{at(third, third, third), at(third, third, third), true},
		{at(third, 2*third, 0), at(third, 0, third+2), false},
		{at(record.MaxReportWork, 0, 0), at(1, 0, 0), true},
		{at(record.MaxReportWork, 0, 0), at(0, 0, 1), false},
	} {
		w := newWorld(t)
		w.nodes[id(nodeB)].facts.Work, w.nodes[id(nodeC)].facts.Work = x.atB, x.atC
		s := w.atB()
		_, l, err := s.look(t.Context(), w.command(), record.UUID{})
		if err != nil {
			t.Fatal(err)
		}
		if found := slices.ContainsFunc(l, func(l Line) bool { return l.Name == BlockReport }); found == x.fits {
			t.Fatalf("B %v, C %v: %+v", x.atB, x.atC, l)
		}
	}
	// Once both have answered a step of this attempt, or of the one whose place it takes, only what is under way is left of the margin.
	mine, before, full := id(70), id(71), uint64(record.MaxReportWork+record.ReportWorkMargin-record.ReportWorkUnderWay)
	for _, x := range []struct {
		atB, atC []record.UUID
		work     uint64
		fits     bool
	}{
		{[]record.UUID{mine}, []record.UUID{mine}, full, true},
		{[]record.UUID{mine}, []record.UUID{mine}, full + 1, false},
		{[]record.UUID{before}, []record.UUID{mine, before}, full, true},
		{[]record.UUID{mine}, []record.UUID{before}, full, false},
		{[]record.UUID{id(72)}, []record.UUID{id(72)}, full, false}, // it can be of an authority before this one
		{nil, nil, full, false},
	} {
		var l lines
		l.together([]record.UUID{mine, before}, Facts{Answered: x.atB, Work: at(x.work, 0, 0)}, Facts{Answered: x.atC})
		if len(l) == 0 != x.fits {
			t.Fatalf("B answered %v, C %v, %d bytes: %+v", x.atB, x.atC, x.work, l)
		}
	}
	f := Facts{By: launch(nodeC, lifeC), Registry: 1, Work: at(1, 2, 3)}
	got, err := factsOf(f.Message(id(1)))
	if err != nil || !slices.Equal(got.Work, f.Work) {
		t.Fatal(got.Work, err)
	}
	for range record.MaxFactsJournals {
		f.Work = append(f.Work, record.JournalWork{Stream: a, Bytes: 1})
	}
	if got = f.bounded(); len(got.Work) != record.MaxFactsJournals || len(got.Blocks) != 1 || got.Blocks[0].Name != BlockReport {
		t.Fatal(len(got.Work), got.Blocks)
	}
}
