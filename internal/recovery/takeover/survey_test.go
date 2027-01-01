package takeover

// The steps S1 to S5 over two nodes that seal and keep as a real one does (task ad5, T8b). internal/normalnode has the
// same messages over real disks.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

const atI4 = "WAITING(serve-not-built)"

// paper is what a node has for a survey: the frames of each journal from the first one on.
type paper struct {
	self    record.Launch
	lives   []record.Launch
	mark    string
	noRAM   bool                                               // it lost what it had in RAM
	sealed  map[record.UUID]survey.Set                         // by attempt
	keeps   map[record.UUID]map[record.Hash][]record.NormalRef // by attempt and digest of what it keeps
	keptSet map[record.UUID]survey.Set                         // by attempt, the report that keeps is of
	frames  map[record.OriginStream][][]byte
	cuts    []record.SourceCut // of its checkpoint
	began   []record.BegunFrame
	start   *record.AgreedStart
	writes  int
	atS5    record.ReportSaid
	stores  map[record.Hash]record.NormalAuthority // beside the authority that it runs under
	serves  *record.Hash                           // the successor that it serves
}

// desk is a world whose controllers go to I4.
type desk struct {
	*world
	b      *broker
	papers map[record.UUID]*paper
	sent   int // asks
	before func(*ReportCall) error
	after  func(ReportCall, *record.ReportPart) error
	asks4  [][]record.Launch // what S4 had to prove
	proves bool
	most   uint64              // what a report reads
	said   []record.ReportSaid // to the nodes at S5
	// chose are the choices that the nodes got, and choice what a node makes of one instead. Nil changes nothing.
	chose  []record.ReportChoice
	choice func(at *paper, what uint8, says *record.ReportChosen)
	// install is what a node makes of what it says to I2 and I3. Nil changes nothing.
	install func(at *paper, what uint8, says *record.ReportInstalled)
	serve   bool     // the nodes can serve a successor
	order   []string // what they kept and served, each once
	active  func(at *paper, what uint8, q *record.ReportActive, says *record.ReportServing) error
}

func streamOf(l record.Launch) record.OriginStream { return frame(l, 1, 1).Stream }

func surveyed3(t *testing.T) *desk {
	t.Helper()
	w, b := fenced(t)
	b.class = transition.ClassFence // as the real C3
	d := &desk{world: w, b: b, papers: map[record.UUID]*paper{}, proves: true}
	for n, has := range map[byte]int{nodeB: 5, nodeC: 3} {
		self := w.nodes[id(n)].facts.By
		p := &paper{self: self, lives: []record.Launch{self}, sealed: map[record.UUID]survey.Set{}, keeps: map[record.UUID]map[record.Hash][]record.NormalRef{}, frames: map[record.OriginStream][][]byte{}}
		p.frames[streamOf(self)] = d.journal(self, int(n)+1)
		p.frames[streamOf(launch(nodeA, lifeA))] = d.journal(launch(nodeA, lifeA), has)
		d.papers[id(n)] = p
	}
	w.close.Survey = &SurveyConfig{Ask: d.report, Equivalents: func(_ context.Context, s Survey) (out []selection.Equivalent, err error) {
		d.asks4 = append(d.asks4, s.Missing)
		if d.proves {
			for _, l := range s.Missing {
				out = append(out, selection.Equivalent{Missing: l, Proof: selection.FrontierSurvey})
			}
		}
		return out, nil
	}}
	return d
}

// journal is n frames of by. What they say is of no account here.
func (d *desk) journal(by record.Launch, n int) (out [][]byte) {
	d.t.Helper()
	for i := range n {
		out = append(out, d.filler(by, uint64(i+1), 0))
	}
	return out
}

func (d *desk) filler(by record.Launch, sequence, says uint64) []byte {
	p := record.TransitionPromise{Transition: id(9), PredecessorAuthority: record.Hash{8}, RegistryRevision: 1, Epoch: 1, Term: 1, Exclusions: []record.NormalRef{frame(by, record.NormalSelectionKind, 1)}}
	return d.encode(by, sequence, record.OriginCloseReport{Origin: by, Reporter: by, Promise: p, State: 1, IssuedThrough: says})
}

func (d *desk) encode(by record.Launch, sequence uint64, payload any) []byte {
	d.t.Helper()
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: streamOf(by), Sequence: sequence, Operation: id(8), Creator: by, Observed: record.Time{Seconds: 1}, Payload: payload})
	if err != nil {
		d.t.Fatal(err)
	}
	return raw
}

// report is the way to the nodes: over the codec, with what a test does to it.
func (d *desk) report(ctx context.Context, q ReportCall) (record.ReportPart, error) {
	d.sent++
	if d.before != nil {
		if err := d.before(&q); err != nil {
			return record.ReportPart{}, err
		}
	}
	h := record.ControlHeader{Authority: q.Authority, Closure: q.Closure, Session: id(98), Sender: launch(nodeA, 1), Receiver: d.papers[q.Ask.To.Node].self}
	there := d.travels(record.NormalControl{Header: h, Payload: q.Ask})
	part := d.papers[q.Ask.To.Node].answers(d, there.Payload.(record.ReportAsk))
	h.Sender, h.Receiver = h.Receiver, h.Sender
	back := d.travels(record.NormalControl{Header: h, Payload: part})
	if d.after != nil {
		part = back.Payload.(record.ReportPart)
		if err := d.after(q, &part); err != nil {
			return part, err
		}
		back.Payload = part
	}
	return record.CheckReport(there, back)
}

func (d *desk) travels(m record.NormalControl) record.NormalControl {
	d.t.Helper()
	raw, err := record.EncodeControl(m)
	if err == nil {
		m, err = record.DecodeControl(raw)
	}
	if err != nil {
		d.t.Fatalf("the codec does not take %+v: %v", m.Payload, err)
	}
	return m
}

func (p *paper) answers(d *desk, q record.ReportAsk) record.ReportPart {
	out := record.ReportPart{Ask: q.Ask, By: p.self, State: record.ReportNotSaid, Detail: "another launch"}
	if q.To != p.self {
		return out
	}
	raw, err := p.does(d, q)
	if err != nil {
		out.Detail = err.Error()
		return out
	}
	out.State, out.Detail, out.Digest, out.Total, out.Offset = record.ReportTold, "", sha256.Sum256(raw), uint64(len(raw)), q.Offset
	out.Bytes = raw[q.Offset:]
	return out
}

func (p *paper) does(d *desk, q record.ReportAsk) ([]byte, error) {
	switch q.What {
	case record.ReportSeal:
		s, err := p.seals(d, q)
		return framed(s.Frames), err
	case record.ReportKeep:
		if _, ok := p.sealed[q.Attempt]; !ok {
			return nil, errors.New("it has not sealed its own")
		}
		return p.keep(d, q)
	case record.ReportHolds:
		var h record.ReportHoldings
		for s, frames := range p.frames {
			if s.Origin != p.self.Node {
				h.Copies = append(h.Copies, d.ref(frames[len(frames)-1]))
			}
		}
		h.Checkpoint, h.Began, h.Most, h.Start = p.cuts, p.began, cmp.Or(d.most, 1<<30), p.start
		for s, frames := range p.frames {
			if n := uint64(len(framed(frames))); n > 0 {
				h.Work = append(h.Work, record.JournalWork{Stream: s, Bytes: n})
			}
		}
		return record.EncodeReportHoldings(h)
	case record.ReportRead:
		from := 0
		if q.After != nil {
			from = int(q.After.Sequence)
		}
		return framed(p.frames[*q.Stream][from : from+1]), nil // one at a time
	}
	if q.What == record.ReportSurvey {
		return p.surveys(d, q)
	}
	if q.What >= record.ReportActivated {
		return p.activates(d, q)
	}
	if q.What >= record.ReportManifest {
		return p.installs(d, q)
	}
	if q.What >= record.ReportSelect {
		return p.chooses(d, q)
	}
	frames, err := framesOf(q.Bytes)
	for _, f := range frames {
		have := p.frames[*q.Stream]
		switch at := int(d.ref(f).Sequence); {
		case at <= len(have) && !slices.Equal(have[at-1], f):
			return nil, errors.New("the copy has another frame there")
		case at <= len(have):
			continue
		case at > len(have)+1:
			return nil, errors.New("a hole")
		}
		p.frames[*q.Stream] = append(have, f)
		p.writes++
	}
	return []byte{1}, err
}

func (d *desk) ref(raw []byte) record.NormalRef {
	d.t.Helper()
	ref, err := record.NormalReference(raw)
	if err != nil {
		d.t.Fatal(err)
	}
	return ref
}

// promiseOf is the promise of which the ask has the digest.
func (d *desk) promiseOf(q record.ReportAsk) (p record.TransitionPromise, err error) {
	for _, raw := range d.world.sent(q.Attempt) {
		if sha256.Sum256(raw) == q.Promise {
			return record.DecodeTransitionPromise(raw)
		}
	}
	return p, errors.New("no such promise")
}

func (p *paper) seals(d *desk, q record.ReportAsk) (survey.Set, error) {
	if s, ok := p.sealed[q.Attempt]; ok {
		return s, nil
	}
	promise, err := d.promiseOf(q)
	if err != nil {
		return survey.Set{}, err
	}
	disk := survey.Disk{Reporter: p.self, Lifetimes: p.lives, LostRAM: p.noRAM, Mark: p.mark}
	for s, frames := range p.frames {
		disk.Journals = append(disk.Journals, survey.Journal{Stream: s, Frames: frames})
	}
	r, err := survey.Seal(d.authority, promise, disk)
	if err != nil {
		return survey.Set{}, err
	}
	s, err := survey.Encode(streamOf(p.self), uint64(len(p.frames[streamOf(p.self)]))+1, record.Time{Seconds: 1}, r)
	if err == nil {
		p.sealed[q.Attempt], p.writes = s, p.writes+1
		p.frames[streamOf(p.self)] = append(slices.Clone(p.frames[streamOf(p.self)]), s.Frames...)
	}
	return s, err
}

// surveys is a digest of what this node has for S5: its own report and the one that it keeps, and each frame up to their ends.
func (p *paper) surveys(d *desk, q record.ReportAsk) ([]byte, error) {
	said, err := record.DecodeReportSaid(q.Bytes)
	if err != nil {
		return nil, err
	}
	d.said = append(d.said, said)
	digest, err := p.surveyed(q.Attempt, said)
	p.atS5 = said
	return digest[:], err
}

func (p *paper) surveyed(attempt record.UUID, said record.ReportSaid) (none record.Hash, err error) {
	var all []string
	for s, frames := range p.frames {
		if s.Origin == p.self.Node {
			through, _ := p.sealed[attempt].Through(s)
			frames = frames[:through]
		}
		// Behind the report of the other node comes what a recovery writes, at any time. It is no work (survey.EndsOfCopies).
		for through, _ := p.keptSet[attempt].Through(s); len(p.keptSet[attempt].Refs) > 0 && s.Origin == p.keptSet[attempt].Reporter().Node && uint64(len(frames)) > through; {
			at, err := record.PlaceOf(frames[len(frames)-1])
			if err != nil {
				return none, err
			}
			if !segment.RecoveryKind(at.Kind) {
				break
			}
			frames = frames[:len(frames)-1]
		}
		if len(frames) > 0 {
			all = append(all, fmt.Sprintf("%x %x", s, sha256.Sum256(framed(frames))))
		}
	}
	kept := slices.Collect(maps.Keys(p.keeps[attempt]))
	if len(kept) != 1 {
		return none, errors.New("no report of the other node")
	}
	for _, reported := range []record.Hash{kept[0], sha256.Sum256(framed(p.sealed[attempt].Frames))} {
		all = append(all, fmt.Sprintf("%x", reported))
	}
	for _, c := range append(slices.Clone(p.cuts), said.Checkpoint...) {
		all = append(all, fmt.Sprintf("%x %d", c.Stream, c.Through))
	}
	slices.Sort(all)
	return sha256.Sum256(fmt.Append(nil, all)), nil
}

func (p *paper) keep(d *desk, q record.ReportAsk) (raw []byte, err error) {
	digest := sha256.Sum256(q.Bytes)
	if digest != q.Digest {
		return nil, errors.New("not the whole that was named")
	}
	refs, ok := p.keeps[q.Attempt][digest]
	if !ok {
		frames, err := framesOf(q.Bytes)
		if err != nil {
			return nil, err
		}
		promise, err := d.promiseOf(q)
		if err != nil {
			return nil, err
		}
		s, err := survey.ReadSet(d.authority, promise, frames)
		if err != nil {
			return nil, err
		}
		for _, end := range endsOf(s) { // or a lost disk of the reporter leaves a report that names what nobody has
			if !p.has(d, end) {
				d.t.Errorf("node %s keeps a report that names frame %d of %s, which it does not have", p.self.Node, end.Sequence, end.Stream.Journal)
			}
		}
		for _, f := range frames {
			own := p.frames[streamOf(p.self)]
			kept := d.encode(p.self, uint64(len(own))+1, record.ForwardedReport{Transition: q.Attempt, Original: d.ref(f), Frame: f})
			p.frames[streamOf(p.self)], refs = append(own, kept), append(refs, d.ref(kept))
		}
		if p.keptSet == nil {
			p.keptSet = map[record.UUID]survey.Set{}
		}
		p.keptSet[q.Attempt] = s
		if p.keeps[q.Attempt] == nil {
			p.keeps[q.Attempt] = map[record.Hash][]record.NormalRef{}
		}
		p.keeps[q.Attempt][digest], p.writes = refs, p.writes+1
	}
	for _, r := range refs {
		at, err := record.EncodeNormalRef(r)
		if err != nil {
			return nil, err
		}
		raw = append(raw, at...)
	}
	return raw, nil
}

// has says whether this node has that very frame.
func (p *paper) has(d *desk, ref record.NormalRef) bool {
	frames := p.frames[ref.Stream]
	return uint64(len(frames)) >= ref.Sequence && d.ref(frames[ref.Sequence-1]) == ref
}

// again starts a node once more: with its disk, and as another launch.
func (d *desk) again(node, life byte) {
	p, old := d.papers[id(node)], d.papers[id(node)].self
	p.self, p.lives = launch(node, life), append(p.lives, launch(node, life))
	d.nodes[id(node)].facts.By = p.self
	d.b.knows = append(d.b.knows, old)
	d.b.proofs = append(d.b.proofs, proof(old, 40+life))
	p.frames[streamOf(p.self)] = nil
}

// whole: behind S5 each node keeps the report of the other one, both have the same frames of A's journal, and each has
// the other's journals up to the end that its report names.
func (d *desk) whole(where string, attempt record.UUID) {
	d.t.Helper()
	b, c := d.papers[id(nodeB)], d.papers[id(nodeC)]
	a := streamOf(launch(nodeA, lifeA))
	if !reflect.DeepEqual(b.frames[a], c.frames[a]) || len(b.frames[a]) != 5 {
		d.t.Fatalf("%s: %d frames of A at B, %d at C", where, len(b.frames[a]), len(c.frames[a]))
	}
	for _, x := range [][2]*paper{{b, c}, {c, b}} {
		at, of := x[0], x[1]
		s, ok := of.sealed[attempt]
		if !ok || at.keeps[attempt][sha256.Sum256(framed(s.Frames))] == nil {
			d.t.Fatalf("%s: node %s does not keep the report of the other one", where, at.self.Node)
		}
		for stream, frames := range of.frames {
			through, _ := s.Through(stream)
			has := at.frames[stream] // behind the report there can be what a recovery wrote
			if stream.Origin == of.self.Node && (uint64(len(has)) < through || !reflect.DeepEqual(slices.Clone(has), slices.Clone(frames[:len(has)]))) && through > 0 {
				d.t.Fatalf("%s: node %s has %d of %d frames of the other one", where, at.self.Node, len(has), through)
			}
		}
	}
}

func complete(a *Attempt) (out []string) {
	for _, r := range a.log.Records() {
		if r.Type == transition.TypeComplete && r.Step >= codeS1 {
			out = append(out, fmt.Sprintf("%d:%d", r.Step, len(r.Evidence)))
		}
	}
	return out
}

// S1 and S2 at each node, then S3 to I5, wherever the controller is. Then the attempt ends, as nothing can
// serve here. Each step has its INTENT before the first ask of it.
func TestToI4AndNoFurther(t *testing.T) {
	for _, self := range []record.Launch{launch(nodeB, lifeB), launch(nodeC, lifeC)} {
		d := surveyed3(t)
		s := d.sit(self, newDisk(t, 1, vfs.Lose, vfs.Lose))
		a := s.start(d.command())
		d.before = func(q *ReportCall) error {
			step := map[uint8]uint16{record.ReportSeal: codeS1, record.ReportKeep: codeS2, record.ReportStore: codeS2, record.ReportRecover: codeM2, record.ReportManifest: codeI2, record.ReportStored: codeI3}[q.Ask.What]
			if step == codeM2 && q.Ask.To.Node == id(nodeC) {
				step = codeM3
			}
			if step != 0 && !slices.ContainsFunc(a.log.Records(), func(r transition.Record) bool {
				return r.Type == transition.TypeIntent && r.Step == step && r.Instance != nil && *r.Instance == q.Ask.To.Node
			}) {
				t.Errorf("ask %d at node %s before its INTENT", q.Ask.What, q.Ask.To.Node)
			}
			return nil
		}
		if got := s.run(a); got != atI4 {
			t.Fatal(got, a.detail)
		}
		if got := complete(a); !slices.Equal(got, []string{"49:1", "49:1", "50:1", "50:1", "51:1", "52:0", "53:3", "65:1", "66:1", "81:2", "82:2", "83:2", "84:1", "84:1", "97:1", "98:1", "98:1", "99:1", "99:1", "100:1", "101:2", "101:2"}) {
			t.Fatal(got)
		}
		d.whole("at the end", a.ID())
		for _, missing := range d.asks4 {
			if !slices.Equal(missing, []record.Launch{launch(nodeA, lifeA)}) {
				t.Fatalf("S4 was asked for %v", missing)
			}
		}
	}
}

// Without the option an attempt stops where it stopped before, and the option needs the exclusion.
func TestTheSurveyHasToBeAskedFor(t *testing.T) {
	d := surveyed3(t)
	config := *d.close.Survey
	d.close.Survey = nil
	s := d.atC()
	if got := s.run(s.start(d.command())); got != atC4 || d.sent != 0 {
		t.Fatal(got, d.sent)
	}
	for name, c := range map[string]*CloseConfig{
		"no exclusion":  {Selected: d.close.Selected, Survey: &config},
		"no way to ask": {Selected: d.close.Selected, Exclusion: d.close.Exclusion, Survey: &SurveyConfig{}},
	} {
		if c.whole() {
			t.Errorf("%s: it is taken", name)
		}
	}
}

// A node reads all of a long journal before it answers, and that can take minutes. The status then names the node and
// what it does, once and not at every ask, and the attempt goes on when the node answers.
func TestTheStatusNamesANodeThatIsBusy(t *testing.T) {
	d := surveyed3(t)
	var told []Stand
	s, err := d.open(t.Context(), launch(nodeB, lifeB), newDisk(t, 1, vfs.Lose, vfs.Lose), newDisk(t, 2, vfs.Lose, vfs.Lose), func(s Stand) { told = append(told, s) })
	if err != nil {
		t.Fatal(err)
	}
	busy := 20
	d.after = func(q ReportCall, part *record.ReportPart) error {
		if q.Ask.What == record.ReportHolds && q.Ask.To.Node == id(nodeC) && busy > 0 {
			busy--
			*part = record.ReportPart{Ask: q.Ask.Ask, By: part.By, State: record.ReportBusy}
		}
		return nil
	}
	a := s.start(d.command())
	if got := s.run(a); got != atI4 {
		t.Fatal(got, a.detail)
	}
	waits := slices.DeleteFunc(told, func(s Stand) bool { return s.Hold != transition.Waiting || s.Step != "S2" })
	if len(waits) != 1 || waits[0].Reason != "report:"+id(lifeC).String() || !strings.Contains(waits[0].Detail, id(nodeC).String()+" is at work") {
		t.Fatalf("the status said %+v", waits)
	}
}

// Nothing stands for the report of A until somebody proves it: the attempt waits by the name of that launch, and goes
// on with the same reports.
func TestS4WaitsForTheReportOfA(t *testing.T) {
	d := surveyed3(t)
	d.proves = false
	s := d.atC()
	a := s.start(d.command())
	want := "WAITING(report:" + launch(nodeA, lifeA).Incarnation.String() + ")"
	if got := s.waits(a); got != want {
		t.Fatal(got)
	}
	prove := d.close.Survey.Equivalents
	d.close.Survey.Equivalents = nil
	if got := s.waits(a); got != want {
		t.Fatal(got)
	}
	d.close.Survey.Equivalents = func(context.Context, Survey) ([]selection.Equivalent, error) {
		return []selection.Equivalent{{Missing: launch(nodeA, lifeA)}}, nil
	}
	if got := s.waits(a); got != want {
		t.Fatalf("an equivalent without a proof: %s", got)
	}
	writes := d.papers[id(nodeB)].writes + d.papers[id(nodeC)].writes
	d.close.Survey.Equivalents, d.proves = prove, true
	if got := s.run(a); got != atI4 || d.papers[id(nodeB)].writes+d.papers[id(nodeC)].writes != writes+12 { // of each: the recovery, the manifest and the authority, and of the other one what its journal has up to the recovery
		t.Fatal(got)
	}
}

// The rule for a lost A in S4. A partner that kept its RAM stands for A's own clients. One that did not leaves the attempt
// waiting by the name of these. The word that A never had any is a contradiction beside it: that B lives, and says that its
// RAM is lost only if it accepted one.
func TestS4WithoutTheSequencer(t *testing.T) {
	for _, noRAM := range []bool{false, true} {
		d := surveyed3(t)
		d.papers[id(nodeB)].noRAM = noRAM
		d.close.Survey.Equivalents = WithoutSequencer(false, nil)
		s := d.atC()
		a := s.start(d.command())
		if noRAM {
			if got := s.waits(a); got != "WAITING(own-writes:"+launch(nodeA, lifeA).Incarnation.String()+")" {
				t.Fatal(got)
			}
			d.close.Survey.Equivalents = WithoutSequencer(true, nil) // B lives and knows better
			if got := s.stops(a); got != "QUARANTINED(own-writes:"+launch(nodeA, lifeA).Incarnation.String()+")" {
				t.Fatal(got)
			}
			continue
		}
		if got := s.run(a); got != atI4 {
			t.Fatal(got)
		}
		d.gaveUp(a, selection.OwnUnaccepted)
	}
	s := Survey{Authority: record.NormalAuthority{Sequencer: launch(nodeA, lifeA)}, Missing: []record.Launch{launch(nodeC, lifeC)}}
	if proven, err := WithoutSequencer(true, nil)(t.Context(), s); !errors.Is(err, survey.ErrNotProven) || WaitReason(err) != "" || proven != nil {
		t.Fatalf("C is missing: %v, %v", proven, err)
	}
}

// gaveUp: the log has which launch S4 gave up and why, and both nodes were told the same at S5.
func (d *desk) gaveUp(a *Attempt, own selection.OwnWrites) {
	d.t.Helper()
	gone, evidence := launch(nodeA, lifeA), 0
	for _, r := range a.log.Records() {
		if r.Type != transition.TypeComplete || r.Step != codeS4 {
			continue
		}
		at := slices.Concat(gone.Node[:], gone.Incarnation[:])
		want := transition.Evidence{Class: transition.ClassAcknowledge, Digest: sha256.Sum256(slices.Concat([]byte(givenUpName), []byte{byte(own)}, at)), Locator: at}
		if len(r.Evidence) != 1 || !sameEvidence(r.Evidence[0], want) {
			d.t.Fatalf("the evidence of S4 is %+v", r.Evidence)
		}
		evidence++
	}
	if evidence == 0 || len(d.said) < 2 {
		d.t.Fatalf("%d records of S4, %d asks of S5", evidence, len(d.said))
	}
	for _, said := range d.said {
		if !slices.Equal(said.GivenUp, []record.Launch{gone}) || said.Own != uint8(own) || len(said.Copies) != 1 {
			d.t.Fatalf("a node was told %+v", said)
		}
	}
}

// What ends an attempt or lets it wait, by its name.
func TestTheEndsOfTheSurvey(t *testing.T) {
	b, c := id(nodeB).String(), id(nodeC).String()
	says := func(what, state uint8) func(*desk) {
		return func(d *desk) {
			d.after = func(q ReportCall, a *record.ReportPart) error {
				if q.Ask.What == what && q.Ask.To.Node == id(nodeB) {
					*a = record.ReportPart{Ask: a.Ask, By: a.By, State: state}
				}
				return nil
			}
		}
	}
	for name, x := range map[string]struct {
		set  func(*desk)
		want string
	}{
		"a mark":       {func(d *desk) { d.papers[id(nodeB)].mark = "an end was set aside" }, "NEEDS_OPERATOR(report-unknown:" + b + ")"},
		"too large":    {says(record.ReportSeal, record.ReportTooLarge), "NEEDS_OPERATOR(report-too-large:" + launch(nodeB, lifeB).Incarnation.String() + ")"},
		"refused":      {says(record.ReportSeal, record.ReportRefused), "NEEDS_OPERATOR(refused-by:" + b + ")"},
		"a person":     {says(record.ReportKeep, record.ReportPerson), "NEEDS_OPERATOR(refused-by:" + b + ")"},
		"cannot say":   {says(record.ReportSeal, record.ReportNotSaid), "WAITING(report:" + launch(nodeB, lifeB).Incarnation.String() + ")"},
		"always busy":  {says(record.ReportSeal, record.ReportBusy), "WAITING(report:" + launch(nodeB, lifeB).Incarnation.String() + ")"},
		"cannot store": {says(record.ReportStore, record.ReportNotSaid), "WAITING(frames:" + b + ")"},
		"another launch": {func(d *desk) {
			d.before = func(q *ReportCall) error {
				if q.Ask.What == record.ReportKeep && q.Ask.To.Node == id(nodeB) {
					d.papers[id(nodeB)].self = launch(nodeB, 91)
				}
				return nil
			}
		}, "NEEDS_OPERATOR(other-launch:" + b + ")"},
		"no report": {func(d *desk) {
			d.after = func(q ReportCall, a *record.ReportPart) error {
				if q.Ask.What == record.ReportSeal && q.Ask.To.Node == id(nodeC) {
					a.Bytes = framed(d.journal(launch(nodeC, lifeC), 1))
					a.Digest, a.Total = sha256.Sum256(a.Bytes), uint64(len(a.Bytes))
				}
				return nil
			}
		}, "NEEDS_OPERATOR(report-invalid:" + c + ")"},
		"two histories": {func(d *desk) {
			s := streamOf(launch(nodeA, lifeA))
			of := d.papers[id(nodeC)].frames
			of[s] = append(of[s], d.journal(launch(nodeA, lifeA), 5)[3])
			b := d.papers[id(nodeB)].frames
			b[s] = append(b[s][:3], d.filler(launch(nodeA, lifeA), 4, 7))
		}, "QUARANTINED(conflict:" + launch(nodeA, lifeA).Incarnation.String() + ")"},
	} {
		t.Run(name, func(t *testing.T) {
			d := surveyed3(t)
			x.set(d)
			s := d.atC()
			a := s.start(d.command())
			if got := s.stops(a); got != x.want {
				t.Fatal(got, a.detail)
			}
		})
	}
}

// stops runs a until it is over or waits.
func (s *seat) stops(a *Attempt) string {
	s.w.t.Helper()
	ctx, leave := context.WithCancel(s.w.t.Context())
	defer leave()
	s.clock.onWait = func(int) {
		if a.told != "" && a.detail != "" { // without a detail a node is busy, and the step still asks it
			s.clock.stuck = true
			leave()
		}
	}
	defer func() { s.clock.onWait, s.clock.stuck = nil, false }()
	at, _ := a.Run(ctx)
	return at.Name()
}

// A launch that a report tells of and that C3 never closed can still write.
func TestS3NeedsTheEndOfEachLaunch(t *testing.T) {
	d := surveyed3(t)
	d.papers[id(nodeB)].lives = append(d.papers[id(nodeB)].lives, launch(nodeB, 77))
	s := d.atC()
	a := s.start(d.command())
	if got := s.waits(a); got != "WAITING(exclusion:"+launch(nodeB, 77).Incarnation.String()+")" {
		t.Fatal(got)
	}
}

// Whatever becomes of one message, at any place: the attempt comes to I4, and both nodes have everything, with one recovery each.
func TestAMessageOfTheSurveyFails(t *testing.T) {
	lost := errors.New("lost")
	for name, set := range map[string]func(d *desk, at int){
		"the ask is lost": func(d *desk, at int) {
			d.before = func(*ReportCall) error {
				if d.sent == at {
					return lost
				}
				return nil
			}
		},
		"the answer is lost": func(d *desk, at int) {
			d.after = func(ReportCall, *record.ReportPart) error {
				if d.sent == at {
					return lost
				}
				return nil
			}
		},
		"the ask comes twice": func(d *desk, at int) {
			d.before = func(q *ReportCall) error {
				if d.sent == at {
					d.papers[q.Ask.To.Node].answers(d, q.Ask)
				}
				return nil
			}
		},
		"the bytes are other ones": func(d *desk, at int) {
			d.after = func(_ ReportCall, a *record.ReportPart) error {
				if d.sent == at && len(a.Bytes) > 0 {
					a.Bytes[len(a.Bytes)/2] ^= 1
				}
				return nil
			}
		},
		"the answer is that of the ask before": func(d *desk, at int) {
			var last record.ReportPart
			d.after = func(_ ReportCall, a *record.ReportPart) error {
				this := *a
				if d.sent == at {
					*a = last
				}
				last = this
				return nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			for at := 1; ; at++ {
				d := surveyed3(t)
				set(d, at)
				s := d.atC()
				a := s.start(d.command())
				if got := s.run(a); got != atI4 {
					t.Fatalf("message %d: %s (%s)", at, got, a.detail)
				}
				if d.sent < at {
					if at < 15 {
						t.Fatalf("only %d messages", at)
					}
					return
				}
				d.whole(fmt.Sprintf("message %d", at), a.ID())
				d.recoveredOnce(fmt.Sprintf("message %d", at), a)
			}
		})
	}
}

// Each write of the controller fails while it lives: the same attempt comes to I4. Then the process ends at each, with
// the power: the next launch begins a new attempt, which is of new reports and comes to I4 too, unless etcd has the activation
// of the first one: then no command against the old authority is taken any more.
func TestTheSurveyAtEveryWrite(t *testing.T) {
	for _, power := range []bool{false, true} {
		late, behind := 0, 0
		for at := 60; ; at++ { // what comes before is in the tests of C4
			d := surveyed3(t)
			disk := newDisk(t, uint64(at), vfs.Tear, vfs.Random)
			s := d.sit(launch(nodeC, lifeC), disk)
			disk.Left, disk.Part = at, 1
			a, err := s.Start(t.Context(), d.command())
			if err == nil {
				_, err = a.Run(t.Context())
			}
			if !disk.Hit {
				if err != nil {
					t.Fatal(err)
				}
				break
			}
			if disk.Left = -1; a == nil {
				t.Fatalf("write %d was before the attempt", at)
			}
			if d.sent > 0 {
				late++
			}
			if !power {
				if got := s.run(a); got != atI4 {
					t.Fatalf("write %d: %s (%s)", at, got, a.detail)
				}
				d.whole(fmt.Sprintf("write %d", at), a.ID())
				d.recoveredOnce(fmt.Sprintf("write %d", at), a)
				continue
			}
			_ = s.asks.Close()
			disk.Crash()
			d.again(nodeC, 90)
			next := d.sit(launch(nodeC, 90), disk)
			cmd := d.command()
			cmd.Supersedes = []record.UUID{a.ID()}
			if by, _ := d.activated(); by == a.ID() {
				behind++
				d.over(fmt.Sprintf("write %d, the next launch", at), next, a)
				continue
			}
			b := next.start(cmd)
			if got := next.run(b); got != atI4 || b.ID() == a.ID() {
				t.Fatalf("write %d, the next launch: %s (%s)", at, got, b.detail)
			}
			d.whole(fmt.Sprintf("write %d, the next launch", at), b.ID())
			d.recoveredOnce(fmt.Sprintf("write %d, the next launch", at), b)
			_ = next.asks.Close()
		}
		if late < 15 {
			t.Fatalf("only %d writes behind C4", late)
		}
		if power && behind == 0 {
			t.Fatal("no write behind the activation")
		}
	}
}

// The other node of the pair is started again at each message. The attempt is over, by name. The next one has the new
// launch in its pair and comes to I4.
func TestANodeStartsAgainInTheSurvey(t *testing.T) {
	ended := 0
	for at := 1; ; at++ {
		d := surveyed3(t)
		d.before = func(*ReportCall) error {
			if d.sent == at {
				d.again(nodeB, 91)
			}
			return nil
		}
		s := d.atC()
		a := s.start(d.command())
		got := s.waits(a)
		if d.sent < at {
			break
		}
		if by, _ := d.activated(); by == a.ID() { // B is named in the activation: no other launch of it can take that over
			if got != "NEEDS_OPERATOR("+launchOver+id(nodeB).String()+")" && got != atI4 {
				t.Fatalf("message %d: %s (%s)", at, got, a.detail)
			}
			continue
		}
		if ended++; got != "NEEDS_OPERATOR(other-launch:"+id(nodeB).String()+")" && got != "NEEDS_OPERATOR(pair-changed)" {
			t.Fatalf("message %d: %s (%s)", at, got, a.detail)
		}
	}
	if ended < 10 {
		t.Fatalf("only %d ends", ended)
	}
}
