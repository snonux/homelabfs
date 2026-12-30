package normalnode

// Attacks of the independent review of T8b (docs/reviews/REVIEW-ad5-t8b.md). A test with F and a number in its name failed
// until that finding was cured, and says now what the cure does.

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/sim"
)

// oneMore is a frame of the same journal behind the last of frames.
func oneMore(t *testing.T, last []byte) []byte {
	t.Helper()
	f, err := record.DecodeNormal(last)
	if err == nil {
		f.Sequence++
		last, err = record.EncodeNormal(f)
	}
	if err != nil {
		t.Fatal(err)
	}
	return last
}

func refOf(t *testing.T, raw []byte) record.NormalRef {
	t.Helper()
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// F1: B has a frame of C's journal that C's disk has not any more: C lost a write that B confirmed. S1 and S2 pass, and
// C has a survey without it.
func TestReviewT8bF1TheOtherNodeHasMoreOfAJournalThanItsOwner(t *testing.T) {
	nodes, _ := servedClosure(t, 51)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	frames := c.frames()
	slices.Reverse(frames)
	r := p.nodes[b.starts[0].Node]
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	more := append(frames, oneMore(t, frames[len(frames)-1]))
	if err := r.storeFrames(t.Context(), refOf(t, more[0]).Stream, more); err != nil {
		t.Fatal(err)
	}
	before := len(c.frames())
	_, err := p.exchange(b, c)
	journal := refOf(t, more[0]).Stream.Journal.String()
	if err == nil || takeover.WaitReason(err) != "" || !strings.Contains(err.Error(), "journal "+journal) || !strings.Contains(err.Error(), "that disk was set back") {
		t.Fatalf("it has to be a conflict of journal %s, by name: %v", journal, err)
	}
	if n := len(c.frames()) - before; n != len(c.starts) {
		t.Fatalf("C got %d frames, and not its own report alone", n)
	}
	if _, err := p.agrees(b, c); err == nil {
		t.Fatal("and S5 passes")
	}
}

// F2: nothing on a disk says how far A's journal has to go. A node that keeps the report and has the frames of the other
// node, and not yet those of A, gives a survey with a shorter A.
func TestReviewT8bF2AShorterCopyOfAIsASurvey(t *testing.T) {
	nodes, _ := servedClosure(t, 52)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	p.copiesOf(nodes[roleA], b, 5)
	p.copiesOf(nodes[roleA], c, 3)
	way := p.courier()
	for _, n := range []*reported{b, c} {
		if _, err := way.Report(t.Context(), n.auth, p.promise, p.self(n)); err != nil {
			t.Fatal(err)
		}
	}
	ofB, err := way.Report(t.Context(), b.auth, p.promise, p.self(b))
	if err == nil {
		_, err = way.Keep(t.Context(), ofB, p.self(c))
	}
	if err != nil {
		t.Fatal(err)
	}
	bs := b.frames()
	slices.Reverse(bs)
	r := p.nodes[c.starts[0].Node]
	for _, last := range endsOf(ofB) { // the first part of what Bring does
		var of [][]byte
		for _, raw := range bs {
			if ref := refOf(t, raw); ref.Stream == last.Stream && ref.Sequence <= last.Sequence {
				of = append(of, raw)
			}
		}
		if err := r.storeFrames(t.Context(), last.Stream, of); err != nil {
			t.Fatal(err)
		}
	}
	nothing := func(record.Launch) (record.ReportSaid, error) { return record.ReportSaid{}, nil }
	before, err := r.both(t.Context(), nothing) // a power cut here leaves this disk
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.pair(t.Context(), before.digest); !errors.Is(err, ErrReportEarly) {
		t.Fatalf("nobody agreed on it: %v", err)
	}
	if _, err := p.exchange(b, c); err != nil {
		t.Fatal(err)
	}
	agreed, err := p.agrees(b, c)
	if err != nil {
		t.Fatal(err)
	}
	after, err := r.pair(t.Context(), agreed)
	if err != nil {
		t.Fatal(err)
	}
	if few, all := framesOfNode(before.Disks, nodes[roleA]), framesOfNode(after.Disks, nodes[roleA]); few != 3 || all != 5 || before.digest == agreed {
		t.Fatalf("%d and %d frames of A, and the same digest: %t", few, all, before.digest == agreed)
	}
	// The other way round: a node with the shorter disk that is told what both agreed on.
	if _, err := r.pair(t.Context(), before.digest); !errors.Is(err, ErrOtherSurvey) {
		t.Fatalf("a survey of another disk is used: %v", err)
	}
}

func framesOfNode(disks []survey.Disk, of *reported) (n int) {
	for _, j := range disks[0].Journals {
		if j.Stream.Origin == of.starts[0].Node {
			n += len(j.Frames)
		}
	}
	return n
}

// F2 too: the copies of A differ in the middle, or one grows behind S2. Each node has a survey, and not the same one. S5 finds it.
func TestReviewT8bF2TheTwoSurveysDiffer(t *testing.T) {
	for name, late := range map[string]bool{"in the middle": false, "a late frame": true} {
		t.Run(name, func(t *testing.T) {
			nodes, _ := servedClosure(t, 53)
			a, b, c := nodes[roleA], nodes[roleB], nodes[roleC]
			p := pairOfNodes(t, b, c)
			if late {
				p.copiesOf(a, b, 4)
			} else {
				p.copiesOf(a, b, 5)
				p.copiesOf(a, c, 5, func(frames [][]byte) {
					f, err := record.DecodeNormal(frames[2])
					if err == nil {
						f.Observed.Seconds++
						frames[2], err = record.EncodeNormal(f)
					}
					if err != nil {
						t.Fatal(err)
					}
				})
			}
			if _, err := p.exchange(b, c); err != nil {
				t.Fatal(err)
			}
			if late {
				p.copiesOf(a, b, 5) // as one that lay in a connection of A when A was fenced
			}
			atB, _, noB := made(t.Context(), p.nodes[b.starts[0].Node])
			atC, _, noC := made(t.Context(), p.nodes[c.starts[0].Node])
			if noB != nil || noC != nil || reflect.DeepEqual(atB, atC) {
				t.Fatalf("this test needs two surveys: %v, %v", noB, noC)
			}
			if _, err := p.agrees(b, c); err == nil || takeover.WaitReason(err) != "" || !strings.HasPrefix(err.Error(), "give the command again") {
				t.Fatalf("two surveys, and S5 says: %v", err)
			}
			if !late {
				return
			}
			// What it says helps: the next exchange brings the late frame.
			if _, err := p.exchange(b, c); err != nil {
				t.Fatal(err)
			}
			if _, err := p.agrees(b, c); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A frame that comes in behind S5 at one node: that node uses its disk no more, and the other one does.
func TestReviewT8bF2AFrameBehindS5(t *testing.T) {
	nodes, _ := servedClosure(t, 53)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	p.copiesOf(nodes[roleA], b, 4)
	if _, err := p.exchange(b, c); err != nil {
		t.Fatal(err)
	}
	agreed, err := p.agrees(b, c)
	if err != nil {
		t.Fatal(err)
	}
	p.copiesOf(nodes[roleA], b, 5)
	if _, err := p.nodes[b.starts[0].Node].pair(t.Context(), agreed); !errors.Is(err, ErrOtherSurvey) {
		t.Fatalf("B: %v", err)
	}
	if _, err := p.nodes[c.starts[0].Node].pair(t.Context(), agreed); err != nil {
		t.Fatalf("C: %v", err)
	}
}

// F3: each node can report, and what S2 would bring makes the disk larger than a report reads. That is told before a frame is
// written, so the next attempt can report too.
func TestReviewT8bF3WhatS2BringsIsTooMuch(t *testing.T) {
	nodes, _ := servedClosure(t, 54)
	b, c := nodes[roleB], nodes[roleC]
	work := func(n *reported) int64 { return n.launch(nil).look(t.Context()).work }
	atB, atC := work(b), work(c)
	most := max(atB, atC)
	p := pairOfNodes(t, b, c)
	for _, r := range p.nodes {
		r.most, r.mostReports = most, maxSealed
	}
	stored := 0
	p.before = func(q *record.ReportAsk) error {
		if q.What == record.ReportStore {
			stored++
		}
		return nil
	}
	_, err := p.exchange(b, c)
	if err == nil || takeover.WaitReason(err) != "" || !strings.Contains(err.Error(), "both nodes together have") || stored != 0 {
		t.Fatalf("%d frames were brought: %v", stored, err)
	}
	if work(b) != atB || work(c) != atC {
		t.Fatalf("B has %d bytes and had %d, C %d and %d", work(b), atB, work(c), atC)
	}
	for _, r := range pairOfNodes(t, b, c).nodes {
		r.most, r.mostReports = most, maxSealed
		if _, err := r.seal(t.Context()); err != nil {
			t.Fatalf("the next launch: %v", err)
		}
	}
}

// F4: the plan and D1 ask whether this node could report at all, before C1 closes the authority for good. T8b takes no
// report of more than record.MaxReportStarts starts, and they still count to 4,096.
func TestReviewT8bF4ThePlanTakesMoreStartsThanS2(t *testing.T) {
	nodes, _ := servedClosure(t, 55)
	b := nodes[roleB]
	if err := b.control.Mkdir(t.Context(), "incarnations", 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range record.MaxReportStarts + 1 {
		f, err := b.control.Open(t.Context(), fmt.Sprintf("incarnations/%s.json", sim.UUID(9, fmt.Sprint(i))), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
		if err == nil {
			err = f.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	repl, err := NewReplication(b.starts[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	n := &Node{repl: repl, journal: b.disk, takeover: &takeoverStart{root: b.control}}
	n.catchUp.Store(&CatchUp{self: b.starts[0], repl: repl, journals: NewSharedJournals(b.disk, b.limits)})
	d := n.planDisk(t.Context(), b.auth, b.promise.PredecessorAuthority)
	if d.unknown != nil || d.hangs != nil {
		t.Fatal(d.unknown, d.hangs)
	}
	if err := d.reports(); err == nil {
		t.Fatalf("%d starts are fine for the plan, and S1 and S2 take %d: the volume stays closed behind C1", record.MaxReportStarts+1, record.MaxReportStarts)
	}
	// G4: some are left for the starts between the plan and the report, which a stopped node may use up.
	d.begun = record.MaxReportStarts - planStartsLeft
	if err := d.reports(); err != nil {
		t.Fatal(err)
	}
	d.begun++
	if err := d.reports(); err == nil {
		t.Fatal("no start is left behind the plan")
	}
	d.stopped, d.begun = true, record.MaxReportStarts-startsUnderWay
	if err := d.reports(); err != nil {
		t.Fatal(err)
	}
	// K3: it can be started again between D5 and its report, and then has one more.
	d.begun++
	if err := d.reports(); err == nil {
		t.Fatal("no start is left behind D5")
	}
	d.closed, d.begun = true, record.MaxReportStarts
	if err := d.reports(); err != nil {
		t.Fatalf("behind the close a refusal keeps nobody from anything: %v", err)
	}
}
