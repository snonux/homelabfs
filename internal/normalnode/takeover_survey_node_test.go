package normalnode

// S5 at one node, and what the cures of T8b changed at a node (docs/reviews/REVIEW-ad5-t8b.md, F2, F4, F6 and F7; task ad5).

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// saidFile is where r keeps what the checkpoint of the other node says.
func (p *pairOf) saidFile(of *reported) string {
	return fmt.Sprintf("%s/%s/%s%s", sealDirectory, p.promise.Transition, p.self(of).Incarnation, saidSuffix)
}

// What the checkpoint of the other node says is in no report. It is kept with S5, outlives the power, and is in the digest and
// in the survey of both nodes (open point 3 of T8b).
func TestTheCheckpointOfTheOtherNodeIsKept(t *testing.T) {
	nodes, _ := servedClosure(t, 61)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	sets, err := p.exchange(b, c)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := p.agrees(b, c)
	if err != nil {
		t.Fatal(err)
	}
	// C says now of its checkpoint that A's journal went to frame 2.
	last := endsOf(sets[1])[0]
	cut := record.SourceCut{Stream: last.Stream, Anchor: 1, Through: last.Sequence, Last: &last}
	atB, said := p.nodes[b.starts[0].Node], record.ReportSaid{Look: id(1), Selected: 1, Checkpoint: []record.SourceCut{cut}}
	if _, err := atB.surveyOf(t.Context(), said); !errors.Is(err, ErrOtherReport) || reportFailure(err).State != record.ReportPerson {
		t.Fatalf("another word of the same checkpoint: %v", err)
	}
	if err := b.control.Unlink(t.Context(), p.saidFile(c)); err != nil {
		t.Fatal(err)
	}
	with, err := atB.surveyOf(t.Context(), said)
	if err != nil || with == plain {
		t.Fatal("the digest does not have it", err)
	}
	b.crash()
	both, err := b.launchAgain().pair(t.Context(), with)
	if err != nil {
		t.Fatal(err)
	}
	disks := both.Disks
	i := slices.IndexFunc(disks, func(d survey.Disk) bool { return d.Reporter.Node == c.starts[0].Node })
	if d := disks[i]; d.Selected != 1 || len(d.Statements) != 1 || d.Statements[0].Through != last.Sequence || *d.Statements[0].Frame != last {
		t.Fatalf("%+v", d.Statements)
	}
}

// The file of it is held to its attempt, and damage is told by name. It is no seal, so a repair of a journal goes on beside it.
func TestTheFileOfTheOtherCheckpoint(t *testing.T) {
	nodes, _ := servedClosure(t, 62)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	if _, err := p.exchange(b, c); err != nil {
		t.Fatal(err)
	}
	agreed, err := p.agrees(b, c)
	if err != nil {
		t.Fatal(err)
	}
	name, r := p.saidFile(c), p.nodes[b.starts[0].Node]
	raw, err := r.seals.read(t.Context(), name, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	attempt, file := p.promise.Transition.String(), name[strings.LastIndex(name, "/")+1:]
	for _, x := range []struct {
		attempt, file string
		raw           []byte
		fine          bool
	}{
		{attempt, file, raw, true}, {attempt, file + ".tmp", nil, true}, {attempt, file, raw[:len(raw)-1], false},
		{id(3).String(), file, raw, false}, {attempt, "x" + saidSuffix, raw, false},
	} {
		if frames, ok, err := ReadReportSeal(x.attempt, x.file, x.raw); ok || frames != nil || (err == nil) != x.fine {
			t.Errorf("%s/%s, %d bytes: %t, %v", x.attempt, x.file, len(x.raw), ok, err)
		}
	}
	f, err := b.control.Open(t.Context(), name, os.O_RDWR|os.O_TRUNC, 0)
	if err == nil {
		_, err = f.WriteAt(t.Context(), raw[:len(raw)-1], 0)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.pair(t.Context(), agreed); !errors.Is(err, errSaidDamaged) || reportFailure(err).State != record.ReportPerson {
		t.Fatal(err)
	}
}

// A node that served and of whose catch-up no round runs takes the frames that it lacks: no round begins any more, so to wait
// for one is to wait for good. It stops at the reserve of its disk as a serving one does.
func TestAStoppedNodeWithoutARoundTakesFrames(t *testing.T) {
	h, n, _ := servesOn(t, roleC)
	js := n.repl.roles.cfg.Journals.(*SharedJournals)
	n.journal = js.backend
	free := uint64(1 << 40)
	c := &CatchUp{self: n.repl.local, repl: n.repl, roles: n.repl.roles.cfg, journals: js}
	c.roles.room = newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: free}, nil }, simLimits)
	n.catchUp.Store(c)
	own := originStream(h.auth, id(2), n.repl.roles.cfg.Journal)
	j, err := js.Journal(t.Context(), own)
	if err == nil {
		_, err = j.Append(t.Context(), ownFrameOf(t, own, j.Next(), n.repl.local))
	}
	if err != nil {
		t.Fatal(err)
	}
	p := h.promiseBody(h.promise(5))
	h.closes(n, 0)
	r, done, err := n.reportFor(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	other := originStream(h.auth, h.auth.OwnerPartner.Node, id(61))
	frames := [][]byte{ownFrame(t, other, 1), ownFrame(t, other, 2)}
	if err := r.storeFrames(t.Context(), other, frames[:1]); err != nil {
		t.Fatal(err)
	}
	free = 0
	if err := r.storeFrames(t.Context(), other, frames[1:]); err == nil || !strings.Contains(err.Error(), "no room") {
		t.Fatalf("the disk has no room: %v", err)
	}
	free = 1 << 40
	if err := r.storeFrames(t.Context(), other, frames[1:]); err != nil {
		t.Fatal(err)
	}
}

// S1 refuses by the same number of starts as the plan, before it writes a seal that the other node could not keep.
func TestTooManyStartsForAReport(t *testing.T) {
	h, n, _ := servesOn(t, roleC)
	js := n.repl.roles.cfg.Journals.(*SharedJournals)
	n.journal = js.backend
	n.catchUp.Store(&CatchUp{self: n.repl.local, repl: n.repl, roles: n.repl.roles.cfg, journals: js})
	p := h.promiseBody(h.promise(5))
	h.closes(n, 0)
	for i := range record.MaxReportStarts {
		if err := os.WriteFile(fmt.Sprintf("%s/incarnations/%s.json", h.cfg.ControlDir, sim.UUID(9, fmt.Sprint(i))), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := n.sealReport(t.Context(), p); !errors.Is(err, survey.ErrTooLarge) {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.cfg.ControlDir + "/" + sealDirectory); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a seal was begun: %v", err)
	}
}

// What a node says that it has of each journal is what it has, and adds up to what a plan counts.
func TestTheSizesOfTheJournals(t *testing.T) {
	nodes, _ := servedClosure(t, 63)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	p.copiesOf(nodes[roleA], b, 5)
	r := p.nodes[b.starts[0].Node]
	h, err := r.holdings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sum := uint64(0)
	for _, w := range h.Work {
		sum += w.Bytes
	}
	if d := r.look(t.Context()); len(h.Work) != 2 || sum != uint64(d.work) || h.Most != record.MaxReportWork+record.ReportWorkMargin || !slices.Equal(d.works(), h.Work) {
		t.Fatalf("%+v, %d of %d, most %d", h.Work, sum, d.work, h.Most)
	}
}

// A batch counts the length that goes before each frame, or many small ones and a large one were more than the other node takes.
func TestABatchCountsTheLengths(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	r := s.launch(nil)
	for n := 1; n < 4; n++ {
		r.batch = 0
		for k := range n {
			r.batch += 4 + len(ownFrame(t, s.work, uint64(k+1)))
		}
		if got, err := r.readFrames(t.Context(), s.work, nil, 4); err != nil || len(got) != n {
			t.Fatalf("a batch of %d bytes has %d frames, not %d: %v", r.batch, len(got), n, err)
		}
	}
}
