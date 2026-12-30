package normalnode

// Attacks of the last review before the merge of ad5 (docs/reviews/REVIEW-ad5-lost-a.md, "Before the merge").

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// H1. The power goes within the FIRST write of a launch, and journal-repair-tail sets that end aside. No whole frame is left in that
// journal. A node that serves leaves such a journal out of its round, so the plan and D1 are clean; the report behind C1 names it and is
// UNKNOWN for good.
func TestReviewBeforeMergeH1AnEndAsideInAnEmptyJournal(t *testing.T) {
	const m = 2
	var early record.OriginStream
	c := newCatchUpWorldWith(t, 91, CatchUpOptions{Interval: time.Millisecond}, catchUpLimits, func(c *catchUpWorld) {
		disk := c.disks[m].Simulator
		early = originStream(c.w.authority, c.w.nodes[m].launch.Node, record.UUID{0xff, 0xff, 1, 2, 3, 4, 0x45, 7, 0x88, 9}) // behind the other one: see H2
		own, err := NewSharedJournals(disk, catchUpLimits).Journal(t.Context(), early)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := own.Append(t.Context(), ownFrameOf(t, early, 1, record.Launch{Node: early.Origin, Incarnation: id(98)})); err != nil {
			t.Fatal(err)
		}
		s := &small{reported: &reported{t: t, disk: disk}, work: early}
		s.limits = catchUpLimits
		s.cutTo(s.at(early, 1), 60)
		reviewT8Aside(t, s, early)
	})
	c.openAll()
	for k := range c.w.nodes {
		c.write(k, 3)
	}
	p := attemptOver(t, c.w.authority)
	r := c.reporterAt(m, p)
	c.until("what C wrote is everywhere", func() bool { return c.through(m, 0) >= 3 && c.through(m, 1) >= 3 && c.through(0, m) >= 3 })
	d := r.look(t.Context())
	if err := d.unknown; err != nil || d.stopped {
		t.Fatal(err, d.stopped)
	}
	names, err := namesIn(t.Context(), c.disks[m], segment.TornEvidenceDirectory(early))
	if err != nil || len(names) == 0 {
		t.Fatal("this test needs an end that was set aside", names, err)
	}
	var l planLines
	planFacts{self: c.w.nodes[m].launch, authority: c.w.authority, disk: d}.diskBlocks(&l)
	for _, b := range l {
		if b.Name == BlockEndAside {
			return
		}
	}
	r.lifetimes = append([]record.Launch{{Node: early.Origin, Incarnation: id(98)}}, r.lifetimes...)
	out, err := r.seal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if out.Set.Unknown() {
		t.Errorf("the plan and D1 have no word of it, and behind C1 the report is UNKNOWN for good: %s", out.Report.Disk.Mark)
	}
}

// H2. A node that serves was started once before and wrote then. Its catch-up has the earlier journals in the order of their IDs and the
// journal of this launch behind them, whatever ID that has. A report wants its journals in one order, and nobody sorts them: S1 fails,
// behind C1. The ID of a journal is random, so it does for every second node that was started twice.
func TestReviewBeforeMergeH2AnEarlierJournalWithAHigherID(t *testing.T) {
	const m = 2
	for name, journal := range map[string]record.UUID{"a lower ID": id(61), "a higher ID": {0xff, 0xff, 1, 2, 3, 4, 0x45, 7, 0x88, 9}} {
		t.Run(name, func(t *testing.T) {
			var before record.Launch
			c := newCatchUpWorldWith(t, 92, CatchUpOptions{Interval: time.Millisecond}, catchUpLimits, func(c *catchUpWorld) {
				before = record.Launch{Node: c.w.nodes[m].launch.Node, Incarnation: id(98)}
				early := originStream(c.w.authority, before.Node, journal)
				own, err := NewSharedJournals(c.disks[m].Simulator, catchUpLimits).Journal(t.Context(), early)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := own.Append(t.Context(), ownFrameOf(t, early, 1, before)); err != nil {
					t.Fatal(err)
				}
			})
			c.openAll()
			c.write(m, 3)
			c.until("what C wrote is everywhere", func() bool { return c.through(m, 0) >= 3 && c.through(m, 1) >= 3 })
			r := c.reporterAt(m, attemptOver(t, c.w.authority))
			r.lifetimes = append([]record.Launch{before}, r.lifetimes...)
			if out, err := r.seal(t.Context()); err != nil || out.Set.Unknown() {
				t.Errorf("the journal of this launch is %s, the earlier one %s, and there is no report: %v", c.own(m).Stream().Journal, journal, err)
			}
		})
	}
}
