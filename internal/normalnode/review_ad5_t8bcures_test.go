package normalnode

// Attacks of the independent review of the cures of T8b (docs/reviews/REVIEW-ad5-t8b.md, "The cures"; task ad5).

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/vfs"
)

// G1: Receiver.Need makes the empty copy of a stream of which this node has nothing, as catch-up does once a disk has room again. If A had
// such a journal, and no frame of it came to anybody, no attempt gets behind S5 any more.
func TestReviewT8bCuresG1AnEmptyCopyHoldsTheVolume(t *testing.T) {
	nodes, _ := servedClosure(t, 71)
	a, b, c := nodes[roleA], nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	p.copiesOf(a, b, 5)
	later := refOf(t, a.frames()[0]).Stream
	later.Journal = id(99)
	r := p.nodes[b.starts[0].Node]
	if _, err := r.openCopies(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.memory().receiver.Need(t.Context(), later); err != nil {
		t.Fatal(err)
	}
	for try := range 3 {
		if _, err := p.exchange(b, c); err != nil {
			t.Fatal(err)
		}
		if _, err := p.agrees(b, c); err != nil {
			t.Errorf("try %d, and neither node lacks a frame: %v", try+1, err)
		}
		p = pairOfNodes(t, b, c)
	}
}

// G3: as F1, but the copy that is too long ends with a frame of an earlier report. The last frame alone does not show the conflict, so S2
// passes and brings everything. S5 stops it, by the name of a refusal and not by that of a disk that was set back.
func TestReviewT8bCuresG3MoreWorkBelowAnEarlierReport(t *testing.T) {
	nodes, _ := servedClosure(t, 72)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	frames := c.frames()
	slices.Reverse(frames)
	more := append(frames, oneMore(t, frames[len(frames)-1]))
	// The report of an earlier attempt, in the same journal.
	set, err := p.nodes[c.starts[0].Node].seal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f, err := record.DecodeNormal(set.Set.Frames[0])
	if err != nil {
		t.Fatal(err)
	}
	f.Stream, f.Sequence = refOf(t, more[0]).Stream, uint64(len(more)+1)
	earlier := f.Payload.(record.OriginCloseReport)
	earlier.Promise.Transition = id(180)
	f.Payload, f.Operation = earlier, id(180)
	raw, err := record.EncodeNormal(f)
	if err != nil {
		t.Fatal(err)
	}
	r := p.nodes[b.starts[0].Node]
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := r.storeFrames(t.Context(), f.Stream, append(more, raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.exchange(b, c); err != nil {
		t.Logf("S2 has it: %v", err)
		return
	}
	_, err = p.agrees(b, c)
	if err == nil {
		t.Fatal("C lost a write that B has, and S5 passes")
	}
	if takeover.WaitReason(err) != "" {
		t.Fatalf("a loss is a wait: %v", err)
	}
	if !strings.Contains(err.Error(), "set back") {
		t.Errorf("the operator is not told that the disk was set back: %v", err)
	}
}

// A launch that goes on in the journal of the launch before it reports behind that one's work. The survey, the digest and a later
// launch in the same journal are as with a journal of its own.
func TestReviewT8bCuresAReportInTheJournalOfTheLaunchBefore(t *testing.T) {
	nodes, _ := servedClosure(t, 73)
	a, b, c := nodes[roleA], nodes[roleB], nodes[roleC]
	journal := refOf(t, c.frames()[0]).Stream.Journal
	p := pairOfNodes(t, b, c)
	p.nodes[c.starts[0].Node].current = journal
	p.copiesOf(a, b, 5)
	sets, err := p.exchange(b, c)
	if err != nil {
		t.Fatal(err)
	}
	if sets[1].Stream.Journal != journal || sets[1].First < 2 {
		t.Fatalf("the report is not behind the work: %+v, %d", sets[1].Stream, sets[1].First)
	}
	agreed, err := p.agrees(b, c)
	if err != nil {
		t.Fatal(err)
	}
	c.crash()
	b.crash()
	again := c.launchAgain()
	again.current = journal
	for _, r := range []*nodeReport{again, b.launchAgain()} {
		if _, _, err := r.pair(t.Context(), agreed); err != nil {
			t.Fatal(err)
		}
	}
	// The next attempt, in the same journal too.
	next := p.promise
	next.Transition, next.Term = id(202), next.Term+1
	b.promise, c.promise = next, next
	p = pairOfNodes(t, b, c)
	p.nodes[c.starts[0].Node].current = journal
	if _, err := p.exchange(b, c); err != nil {
		t.Fatal(err)
	}
	if later, err := p.agrees(b, c); err != nil || later == agreed {
		t.Fatal(later == agreed, err)
	}
}

// G5: an end of work that journal-repair-tail set aside makes the report UNKNOWN for good. That is known before C1, as the trace of a loss
// is, and neither the plan nor D1 says it.
func TestReviewT8bCuresG5AMarkThatThePlanDoesNotShow(t *testing.T) {
	names := func(s *small) (out []string) {
		d := s.launch(nil).look(t.Context())
		if !d.all() {
			t.Fatal(d.doubt())
		}
		var l planLines
		planFacts{self: record.Launch{Node: d.self, Incarnation: id(1)}, authority: s.auth, disk: d}.diskBlocks(&l)
		for _, b := range l {
			out = append(out, b.Name)
		}
		return out
	}
	s := newSmall(t, vfs.Lose, vfs.Lose)
	for _, node := range s.auth.Admitted {
		if node != s.work.Origin {
			s.copies(originStream(s.auth, node, id(61)), 2)
		}
	}
	before := names(s)
	s.cutTo(s.at(s.work, 4), 60)
	reviewT8Aside(t, s, s.work)
	after := names(s)
	if !s.seals().Set.Unknown() {
		t.Fatal("this test needs a mark")
	}
	if slices.Equal(before, after) {
		t.Errorf("the plan has %v before and after, and S1 ends with report-unknown behind C1", after)
	}
}
