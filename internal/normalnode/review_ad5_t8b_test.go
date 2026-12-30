package normalnode

// Attacks of the independent review of T8b (docs/reviews/REVIEW-ad5-t8b.md). A test with F and a number in its name fails
// until that finding is cured.

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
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
	_, err := p.exchange(b, c)
	if err != nil {
		return // cured: the controller hears of it
	}
	_, _, atB := p.nodes[b.starts[0].Node].pair(t.Context(), survey.Said{})
	_, _, atC := p.nodes[c.starts[0].Node].pair(t.Context(), survey.Said{})
	t.Fatalf("S1 and S2 pass. The survey at B: %v; at C: %v", atB, atC)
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
	before, _, err := r.pair(t.Context(), survey.Said{}) // a power cut here leaves this disk
	if err != nil {
		t.Log(err)
		return // cured
	}
	if _, err := p.exchange(b, c); err != nil {
		t.Fatal(err)
	}
	after, _, err := r.pair(t.Context(), survey.Said{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("the survey of C before it had all frames of A was one too, with %d of %d frames of A", framesOfNode(before, nodes[roleA]), framesOfNode(after, nodes[roleA]))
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

// F2 too: the copies of A differ in the middle, or grow behind S2. Both nodes have a survey, and not the same one.
func TestReviewT8bF2TheTwoSurveysDiffer(t *testing.T) {
	for name, set := range map[string]func(p *pairOf, a, b, c *reported){
		"in the middle": func(p *pairOf, a, b, c *reported) {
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
		},
		"a late frame": func(p *pairOf, a, b, c *reported) {
			p.copiesOf(a, b, 4)
			if _, err := p.exchange(b, c); err != nil {
				t.Fatal(err)
			}
			p.copiesOf(a, b, 5) // as one that lay in a connection of A when A was fenced
		},
	} {
		t.Run(name, func(t *testing.T) {
			nodes, _ := servedClosure(t, 53)
			b, c := nodes[roleB], nodes[roleC]
			p := pairOfNodes(t, b, c)
			set(p, nodes[roleA], b, c)
			if name == "in the middle" {
				if _, err := p.exchange(b, c); err != nil {
					t.Log(err)
					return // cured
				}
			}
			atB, _, noB := p.nodes[b.starts[0].Node].pair(t.Context(), survey.Said{})
			atC, _, noC := p.nodes[c.starts[0].Node].pair(t.Context(), survey.Said{})
			if noB == nil && noC == nil && !reflect.DeepEqual(atB, atC) {
				t.Fatal("two surveys, and nobody is told")
			}
		})
	}
}

// F3: each node can report, and what S2 brought makes the disk larger than a report reads. S1 and S2 pass, and neither
// this attempt nor a later one has a survey.
func TestReviewT8bF3WhatS2BringsIsTooMuch(t *testing.T) {
	nodes, _ := servedClosure(t, 54)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	work := func(n *reported) (size int64) {
		d, err := n.launch(nil).read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return maxHistory - d.left
	}
	most := max(work(b), work(c))
	for _, r := range p.nodes {
		r.most = most
	}
	if _, err := p.exchange(b, c); err != nil {
		return // cured: told before the frames are written, or at the end of S2
	}
	_, _, err := p.nodes[c.starts[0].Node].pair(t.Context(), survey.Said{})
	next := c.launch(nil)
	next.most = most
	_, again := next.seal(t.Context())
	if err != nil {
		t.Fatalf("S1 and S2 pass with %d bytes a node. The survey: %v. The next launch: %v", most, err, again)
	}
}

// F4: the plan and D1 ask whether this node could report at all, before C1 closes the authority for good. T8b takes no
// report of more than maxKeptFrames starts, and they still count to 4,096.
func TestReviewT8bF4ThePlanTakesMoreStartsThanS2(t *testing.T) {
	nodes, _ := servedClosure(t, 55)
	b := nodes[roleB]
	if err := b.control.Mkdir(t.Context(), "incarnations", 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range maxKeptFrames + 1 {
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
		t.Fatalf("%d starts are fine for the plan, and S1 and S2 take %d: the volume stays closed behind C1", maxKeptFrames+1, maxKeptFrames)
	}
}
