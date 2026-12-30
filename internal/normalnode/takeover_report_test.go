package normalnode

// The report of a node (steps S1 and S2, task ad5, T8) on simulated disks: three nodes that served over a loopback, each
// with later launches on the disk that it left.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// reported is one node with its journal root and its control directory, over all of its launches.
type reported struct {
	t             *testing.T
	auth          record.NormalAuthority
	promise       record.TransitionPromise
	disk, control *vfs.Simulator
	starts        []record.Launch
	limits        segment.OriginLimits
	cuts          bool // the node has the keys of a whole takeover
}

func attemptOver(t *testing.T, a record.NormalAuthority) record.TransitionPromise {
	t.Helper()
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	v := a.Volumes[0]
	s := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: a.Sequencer.Node, Journal: id(200)}
	return record.TransitionPromise{Transition: id(201), PredecessorAuthority: hash, RegistryRevision: a.RegistryRevision, Epoch: v.Epoch + 1, Term: 9,
		Exclusions: []record.NormalRef{{Stream: s, Sequence: 1, Creator: a.Sequencer, Kind: record.NormalGrantKind, SHA256: record.Hash{1}}}}
}

func newReported(t *testing.T, a record.NormalAuthority, disk *vfs.Simulator, before record.Launch) *reported {
	t.Helper()
	control, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	return &reported{t: t, auth: a, promise: attemptOver(t, a), disk: disk, control: control, starts: []record.Launch{before}}
}

// launch is a new start of the node, on whatever is on its disks. wrap, or nil, is how it sees them.
func (r *reported) launch(wrap func(*vfs.Simulator) segment.Backend) *nodeReport {
	r.t.Helper()
	k := len(r.starts)
	self := record.Launch{Node: r.starts[0].Node, Incarnation: sim.UUID(7, fmt.Sprintf("report/%s/%d", r.starts[0].Node, k))}
	r.starts = append(r.starts, self)
	if wrap == nil {
		wrap = func(s *vfs.Simulator) segment.Backend { return s }
	}
	disk := wrap(r.disk)
	repl, err := NewReplication(self, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	n := &Node{repl: repl, journal: disk}
	c := &CatchUp{self: self, repl: repl, journals: NewSharedJournals(disk, r.limits)}
	c.journals.cuts.Store(r.cuts)
	n.catchUp.Store(c)
	made := &nodeReport{authority: r.auth, promise: r.promise, self: self, current: sim.UUID(8, self.Incarnation.String()), lifetimes: slices.Clone(r.starts), lostRAM: true,
		journals: c.journals, seals: reportSeals{wrap(r.control).(sealRoot), r.promise.Transition},
		look: func(ctx context.Context) planDisk { return n.planDisk(ctx, r.auth, r.promise.PredecessorAuthority) }, now: func() time.Time { return time.Unix(9, 0) }}
	made.copies = made.openCopies
	return made
}

func (r *reported) crash() {
	r.disk.Crash()
	r.control.Crash()
}

// seals is the report of a new launch, which has to come.
func (r *reported) seals() SealedReport {
	r.t.Helper()
	out, err := r.launch(nil).seal(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

// frames are all frames of the own journals.
func (r *reported) frames() (out [][]byte) {
	r.t.Helper()
	own, err := EarlierStreams(r.t.Context(), r.disk, r.auth, r.starts[0].Node, record.UUID{})
	if err != nil {
		r.t.Fatal(err)
	}
	for _, s := range own {
		src, _, err := segment.LookAtOriginSource(r.t.Context(), r.disk, s, r.limits)
		if err == nil {
			_, err = src.EachBack(r.t.Context(), func(raw []byte, _ record.NormalRef) (bool, error) {
				out = append(out, raw)
				return true, nil
			})
		}
		if err != nil {
			r.t.Fatal(err)
		}
	}
	return out
}

// servedClosure is a closure of three nodes, whose clients wrote at B and C, and which lost its power. acked are the
// slots of the writes that a client was told of.
func servedClosure(t *testing.T, seed uint64) (out [roles]*reported, acked uint64) {
	t.Helper()
	c := newClientWorld(t, seed, time.Second)
	for i := range 3 {
		for _, role := range []int{roleB, roleC} {
			r, err := c.create(role, fmt.Sprintf("n%d-%d", role, i))
			if err != nil {
				t.Fatal(err)
			}
			if code := c.code(r); code != fsapi.OK {
				t.Fatal(code)
			}
		}
	}
	acked = c.published()
	for i := range out {
		disk := c.disks[i].(*vfs.Simulator)
		disk.Crash()
		out[i] = newReported(t, c.authority, disk, c.nodes[i].launch)
	}
	return out, acked
}

func attemptOf(nodes []*reported) survey.Attempt {
	a := survey.Attempt{Authority: nodes[0].auth, Promise: nodes[0].promise}
	for _, n := range nodes {
		a.Excluded = append(a.Excluded, n.starts[:len(n.starts)-1]...)
	}
	return a
}

// Each node of a closure without power is started again and reports. Every other one keeps that, and the decision
// from the reports has each write that a client was told of.
func TestAClosureReportsAndEveryNodeKeepsIt(t *testing.T) {
	nodes, acked := servedClosure(t, 31)
	if acked < 6 {
		t.Fatalf("only %d slots", acked)
	}
	var reports []survey.Report
	var sets []survey.Set
	var makers [roles]*nodeReport
	for i, n := range nodes {
		makers[i] = n.launch(nil)
		out, err := makers[i].seal(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if out.Set.Unknown() || len(out.Set.Records) != 2 {
			t.Fatalf("node %d: %+v", i, out.Set.Records)
		}
		reports, sets = append(reports, out.Report), append(sets, out.Set)
	}
	d, err := survey.Decide(attemptOf(nodes[:]), reports)
	if err != nil || !d.Ready() || uint64(len(d.Cut)) < acked {
		t.Fatalf("%d slots of %d, %+v %v", len(d.Cut), acked, d.Blocks, err)
	}
	for _, s := range d.Cut[:acked] {
		if s.Outcome != selection.OutcomeCommit {
			t.Errorf("slot %d: %v", s.Serial, s.Outcome)
		}
	}
	for i, n := range nodes {
		for k, s := range sets {
			got, err := makers[i].forward(t.Context(), s.Frames)
			if err != nil || len(got.Refs) != len(s.Refs) || i != k && len(got.Lacks) == 0 || i == k && len(got.Lacks) != 0 {
				t.Fatalf("node %d, report of %d: %+v %v", i, k, got, err)
			}
		}
		n.crash()
		n.keeps(sets)
	}
}

// keeps wants every frame of sets on this disk, once, and a later launch to say the same and to write nothing.
func (r *reported) keeps(sets []survey.Set) {
	r.t.Helper()
	before := r.frames()
	for _, s := range sets {
		for _, want := range s.Frames {
			found := 0
			for _, raw := range before {
				f, err := record.DecodeNormal(raw)
				if err != nil {
					r.t.Fatal(err)
				}
				if p, ok := f.Payload.(record.ForwardedReport); ok && bytes.Equal(p.Frame, want) || bytes.Equal(raw, want) {
					found++
				}
			}
			if found != 1 {
				r.t.Fatalf("node %s has a frame of the report of %s %d times", r.starts[0].Node, s.Reporter().Node, found)
			}
		}
	}
	again := r.launch(nil)
	if _, err := again.seal(r.t.Context()); err != nil {
		r.t.Fatal(err)
	}
	for _, s := range sets {
		if _, err := again.forward(r.t.Context(), s.Frames); err != nil {
			r.t.Fatal(err)
		}
	}
	if after := r.frames(); len(after) != len(before) {
		r.t.Fatalf("a repeat wrote %d frames", len(after)-len(before))
	}
}

// B and C report and keep each other's report without a word of A. That decides nothing by itself: what A issued is
// proved in S4, which is no matter of T8. With that proof each write that a client was told of is there.
func TestBAndCReportWithoutA(t *testing.T) {
	nodes, acked := servedClosure(t, 32)
	living := []*reported{nodes[roleB], nodes[roleC]}
	var reports []survey.Report
	var frames [][][]byte
	for _, n := range living {
		out := n.seals()
		reports, frames = append(reports, out.Report), append(frames, out.Set.Frames)
	}
	for i, n := range living {
		if _, err := n.launch(nil).forward(t.Context(), frames[1-i]); err != nil {
			t.Fatal(err)
		}
	}
	a := attemptOf(living)
	if d, err := survey.Decide(a, reports); err != nil || d.Ready() {
		t.Fatalf("it is decided without A: %+v %v", d, err)
	}
	gone := nodes[roleA].starts[0]
	a.Excluded = append(a.Excluded, gone)
	a.Equivalents = []selection.Equivalent{{Missing: gone, IssuedThrough: acked, Proof: selection.FrontierSurvey}}
	in, err := survey.InputOf(a, reports)
	if err != nil {
		t.Fatal(err)
	}
	in.Frontier.Basis = selection.FrontierSurvey
	d := selection.Select(in)
	if !d.Ready() || uint64(len(d.Cut)) != acked {
		t.Fatalf("%d slots of %d, %+v", len(d.Cut), acked, d.Blocks)
	}
	for _, s := range d.Cut {
		if s.Outcome != selection.OutcomeCommit {
			t.Errorf("slot %d: %v", s.Serial, s.Outcome)
		}
	}
}

// A report that is no whole one, or of another attempt, is not kept, and one that contradicts what is kept neither.
func TestWhatIsNotForwarded(t *testing.T) {
	nodes, _ := servedClosure(t, 33)
	b, c := nodes[roleB], nodes[roleC]
	ofC := c.seals().Set
	r := b.launch(nil)
	if _, err := r.forward(t.Context(), ofC.Frames); !errors.Is(err, ErrReportEarly) {
		t.Fatalf("before the own report: %v", err)
	}
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := len(b.frames())
	if _, err := r.forward(t.Context(), ofC.Frames[:1]); !errors.Is(err, survey.ErrSet) {
		t.Fatalf("a part: %v", err)
	}
	if _, err := r.forward(t.Context(), ofC.Frames); err != nil {
		t.Fatal(err)
	}
	set, err := survey.Encode(ofC.Stream, ofC.First, record.Time{Seconds: 10}, survey.Report{Records: ofC.Records})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.forward(t.Context(), set.Frames); !errors.Is(err, ErrOtherReport) {
		t.Fatalf("another report of the same node: %v", err)
	}
	if got := len(b.frames()); got != before+len(ofC.Frames) {
		t.Fatalf("%d frames, not %d", got, before+len(ofC.Frames))
	}
}
