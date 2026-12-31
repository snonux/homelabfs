package normalnode

// The two nodes of a pair and a controller over the messages of S1 and S2 (task ad5, T8b), on the disks of a closure that
// served. Every message passes the codec. internal/recovery/takeover shows the steps, participant the door.

import (
	"context"
	"crypto/sha256"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/sim"
)

func sha(b []byte) record.Hash { return sha256.Sum256(b) }

// pairOf is what a controller sees of the nodes: each answers with what its launch has.
type pairOf struct {
	t       *testing.T
	nodes   map[record.UUID]*nodeReport
	promise record.TransitionPromise
	sent    int
	sets    [2]survey.Set  // of S1
	basis   survey.Basis   // of S4
	looks   takeover.Looks // of the one step that a test plays
	now     func() time.Time
	// before may change or lose an ask, and after an answer. Nil changes nothing.
	before func(*record.ReportAsk) error
	after  func(record.ReportAsk, *record.ReportPart) error
}

func pairOfNodes(t *testing.T, nodes ...*reported) *pairOf {
	p := &pairOf{t: t, nodes: map[record.UUID]*nodeReport{}, promise: nodes[0].promise, looks: takeover.Looks{}}
	for _, n := range nodes {
		p.nodes[n.starts[0].Node] = n.launch(nil)
	}
	return p
}

func (p *pairOf) courier() takeover.Courier {
	raw, err := record.EncodeTransitionPromise(p.promise)
	if err != nil {
		p.t.Fatal(err)
	}
	c := takeover.Courier{Ask: p.ask, Looks: p.looks, Now: p.now, Wait: func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		NewID: func() (record.UUID, error) { p.sent++; return sim.UUID(77, string(rune(p.sent))), nil }}
	c.Call.Authority, c.Call.Closure = p.promise.PredecessorAuthority, id(3)
	c.Call.Ask.Attempt, c.Call.Ask.Promise = p.promise.Transition, sha(raw)
	return c
}

func (p *pairOf) ask(ctx context.Context, q takeover.ReportCall) (record.ReportPart, error) {
	if p.before != nil {
		if err := p.before(&q.Ask); err != nil {
			return record.ReportPart{}, err
		}
	}
	r := p.nodes[q.Ask.To.Node]
	h := record.ControlHeader{Authority: q.Authority, Closure: q.Closure, Session: id(4), Sender: record.Launch{Node: id(5), Incarnation: id(6)}, Receiver: r.self}
	there := p.travels(record.NormalControl{Header: h, Payload: q.Ask})
	part := r.answer(ctx, there.Payload.(record.ReportAsk))
	part.Ask, part.By = q.Ask.Ask, r.self
	h.Sender, h.Receiver = h.Receiver, h.Sender
	back := p.travels(record.NormalControl{Header: h, Payload: part})
	got := back.Payload.(record.ReportPart)
	if p.after != nil {
		if err := p.after(q.Ask, &got); err != nil {
			return got, err
		}
		back.Payload = got
	}
	return record.CheckReport(there, back)
}

func (p *pairOf) travels(m record.NormalControl) record.NormalControl {
	p.t.Helper()
	raw, err := record.EncodeControl(m)
	if err == nil {
		m, err = record.DecodeControl(raw)
	}
	if err != nil {
		p.t.Fatalf("the codec does not take %+v: %v", m.Payload, err)
	}
	return m
}

func (p *pairOf) self(n *reported) record.Launch { return p.nodes[n.starts[0].Node].self }

// agrees is S5: both nodes make the survey of their disks, and the controller holds the two against each other.
func (p *pairOf) agrees(b, c *reported) (record.Hash, error) {
	way, pair := p.courier(), [2]record.Launch{p.self(b), p.self(c)}
	var says [2]record.ReportSaid
	for i, at := range pair {
		var err error
		if says[i], err = way.Says(p.t.Context(), p.sets[1-i], at); err != nil {
			return record.Hash{}, err
		}
		says[i].GivenUp, says[i].Own = p.basis.GivenUp, uint8(p.basis.Own)
	}
	return way.Agree(p.t.Context(), pair, says)
}

// made is the survey that the disk of a node makes now, before anybody agreed on it.
func made(ctx context.Context, r *nodeReport) ([]survey.Disk, []survey.Report, error) {
	b, err := r.both(ctx, func(record.Launch) (record.ReportSaid, error) { return record.ReportSaid{}, nil })
	return b.Disks, b.Reports, err
}

// exchange is S1 at both nodes and S2 at both.
func (p *pairOf) exchange(b, c *reported) (sets [2]survey.Set, err error) {
	way := p.courier()
	for i, n := range []*reported{b, c} {
		if sets[i], err = way.Report(p.t.Context(), n.auth, p.promise, p.self(n)); err != nil {
			return sets, err
		}
		p.sets[i] = sets[i]
	}
	for i, n := range []*reported{b, c} {
		other := []*reported{b, c}[1-i]
		if _, err = way.Keep(p.t.Context(), sets[1-i], p.self(n)); err == nil {
			err = way.Bring(p.t.Context(), sets[1-i], p.self(other), p.self(n))
		}
		if err != nil {
			return sets, err
		}
	}
	return sets, nil
}

// has are the frames of the disk of n, by the journal: what it has of its own that is in set, and all of its copies.
func (r *reported) has(set survey.Set) map[record.OriginStream]int {
	r.t.Helper()
	out := map[record.OriginStream]int{}
	d, err := r.launch(nil).read(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	for _, j := range d.disk.Journals {
		n := len(j.Frames)
		if j.Stream.Origin == r.starts[0].Node {
			through, _ := set.Through(j.Stream)
			n = int(through)
		}
		if n > 0 {
			out[j.Stream] = n
		}
	}
	return out
}

// Behind S2 both nodes have the report of the other one and the same frames of every journal, also over a power cut. A
// repeat writes nothing.
func TestThePairHasTheSameFrames(t *testing.T) {
	nodes, _ := servedClosure(t, 41)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	p.copiesOf(nodes[roleA], b, 5)
	p.copiesOf(nodes[roleA], c, 3)
	sets, err := p.exchange(b, c)
	if err != nil {
		t.Fatal(err)
	}
	b.crash()
	c.crash()
	ofB, ofC := b.has(sets[0]), c.has(sets[1])
	if !reflect.DeepEqual(ofB, ofC) || len(ofB) != 3 {
		t.Fatalf("B has %v and C has %v", ofB, ofC)
	}
	for _, n := range []*reported{b, c} {
		n.keeps(sets[:])
	}
	before := len(b.frames()) + len(c.frames())
	again, err := pairOfNodes(t, b, c).exchange(b, c)
	if err != nil || !slices.Equal(again[0].Refs, sets[0].Refs) || !slices.Equal(again[1].Refs, sets[1].Refs) {
		t.Fatalf("a repeat by later launches: %v", err)
	}
	if n := len(b.frames()) + len(c.frames()); n != before {
		t.Fatalf("a repeat wrote %d frames", n-before)
	}
}

// copiesOf puts the first n frames of the journal of a into the copy at another node, as catch-up did while a lived.
func (p *pairOf) copiesOf(a, at *reported, n int, edit ...func([][]byte)) {
	p.t.Helper()
	frames := a.frames()
	slices.Reverse(frames) // now from the first one on
	frames = frames[:n]
	for _, e := range edit {
		e(frames)
	}
	ref, err := record.NormalReference(frames[0])
	r := p.nodes[at.starts[0].Node]
	if err == nil {
		_, err = r.seal(p.t.Context()) // which makes the journal of this launch
	}
	if err == nil {
		err = r.storeFrames(p.t.Context(), ref.Stream, frames)
	}
	if err != nil {
		p.t.Fatal(err)
	}
}

// A look at the disk takes longer than an ask may, each time: with a long journal, at a node that was started again. The asker hears BUSY, and
// gets what that look left at its next ask. Before 2026-12-31 that one looked again, and S2 never ended.
func TestALookThatIsLongerThanAnAsk(t *testing.T) {
	for name, over := range map[string]error{"the next ask": nil, "the step begins anew": errors.New("the asker gave up")} {
		t.Run(name, func(t *testing.T) {
			nodes, _ := servedClosure(t, 43)
			b, c := nodes[roleB], nodes[roleC]
			p := pairOfNodes(t, b, c)
			p.copiesOf(nodes[roleA], b, 5)
			p.copiesOf(nodes[roleA], c, 3)
			looks, had := 0, map[*nodeReport]uintptr{}
			p.after = func(q record.ReportAsk, part *record.ReportPart) error {
				r := p.nodes[q.To.Node]
				if at := reflect.ValueOf(r.memory().sources).Pointer(); q.What == record.ReportHolds && had[r] != at {
					had[r] = at
					looks++
					*part = record.ReportPart{Ask: part.Ask, By: part.By, State: record.ReportBusy}
					return over
				}
				return nil
			}
			sets, err := p.exchange(b, c)
			for tries := 0; over != nil && errors.Is(err, over) && tries < 20; tries++ {
				sets, err = p.exchange(b, c)
			}
			if err != nil {
				t.Fatal(err)
			}
			if ofB, ofC := b.has(sets[0]), c.has(sets[1]); !reflect.DeepEqual(ofB, ofC) || len(ofB) != 3 {
				t.Fatalf("B has %v and C has %v", ofB, ofC)
			}
			if looks < 4 { // each node before and behind what came
				t.Errorf("%d looks: one from before frames came is no answer behind them", looks)
			}
		})
	}
}

// Two copies of A's journal that differ are of two histories. Nobody chooses between them.
func TestTwoCopiesThatDiffer(t *testing.T) {
	for _, n := range []int{3, 5} { // at the end of the shorter one, and before it
		nodes, _ := servedClosure(t, 44)
		b, c := nodes[roleB], nodes[roleC]
		p := pairOfNodes(t, b, c)
		p.copiesOf(nodes[roleA], b, n)
		p.copiesOf(nodes[roleA], c, 3, func(frames [][]byte) {
			f, err := record.DecodeNormal(frames[2])
			if err == nil {
				f.Observed.Seconds++
				frames[2], err = record.EncodeNormal(f)
			}
			if err != nil {
				t.Fatal(err)
			}
		})
		if _, err := p.exchange(b, c); err == nil || takeover.WaitReason(err) != "" || !strings.Contains(err.Error(), "another last frame") && !strings.Contains(err.Error(), "other bytes at that place") {
			t.Fatalf("%d frames: %v", n, err)
		}
	}
}

// Whatever becomes of one message, at any place, a repeat ends with the same reports on both disks. An answer that
// was altered is found, by the codec's check or by the digest of the whole.
func TestAMessageOfAReportThatFails(t *testing.T) {
	lost := errors.New("lost")
	for name, set := range map[string]func(p *pairOf, at int){
		"the ask is lost": func(p *pairOf, at int) {
			p.before = func(*record.ReportAsk) error {
				if p.sent == at {
					return lost
				}
				return nil
			}
		},
		"the answer is lost": func(p *pairOf, at int) {
			p.after = func(record.ReportAsk, *record.ReportPart) error {
				if p.sent == at {
					return lost
				}
				return nil
			}
		},
		"the ask comes twice": func(p *pairOf, at int) {
			p.before = func(q *record.ReportAsk) error {
				if p.sent == at {
					p.nodes[q.To.Node].answer(p.t.Context(), *q)
				}
				return nil
			}
		},
		"the bytes are other ones": func(p *pairOf, at int) {
			p.after = func(_ record.ReportAsk, a *record.ReportPart) error {
				if p.sent == at && len(a.Bytes) > 0 {
					a.Bytes[len(a.Bytes)/2] ^= 1
				}
				return nil
			}
			p.before = func(q *record.ReportAsk) error {
				if p.sent == at && len(q.Bytes) > 0 {
					q.Bytes = slices.Clone(q.Bytes)
					q.Bytes[len(q.Bytes)/2] ^= 1
				}
				return nil
			}
		},
		"the node is started again": func(p *pairOf, at int) {
			p.before = func(q *record.ReportAsk) error {
				if p.sent == at {
					p.nodes[q.To.Node].remembers = nil // its RAM. The pair is over then; here only the disk counts
				}
				return nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			for at := 1; ; at++ {
				nodes, _ := servedClosure(t, 42)
				b, c := nodes[roleB], nodes[roleC]
				p := pairOfNodes(t, b, c)
				set(p, at)
				_, first := p.exchange(b, c)
				if p.sent < at {
					if at < 10 {
						t.Fatalf("only %d messages", at)
					}
					return
				}
				p.before, p.after = nil, nil
				sets, err := p.exchange(b, c)
				if err != nil {
					t.Fatalf("message %d (%v), and then: %v", at, first, err)
				}
				if ofB, ofC := b.has(sets[0]), c.has(sets[1]); !reflect.DeepEqual(ofB, ofC) {
					t.Fatalf("message %d: B has %v and C has %v", at, ofB, ofC)
				}
				b.keeps(sets[:])
				c.keeps(sets[:])
			}
		})
	}
}

// What a node is brought is held against the stream before anything of it is written.
func TestFramesThatDoNotFit(t *testing.T) {
	nodes, _ := servedClosure(t, 43)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	if _, err := p.nodes[c.starts[0].Node].seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	r := p.nodes[c.starts[0].Node]
	frames := b.frames()
	stream := func(raw []byte) record.OriginStream {
		ref, err := record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		return ref.Stream
	}(frames[0])
	slices.Reverse(frames) // from the first one on
	altered := slices.Clone(frames[1])
	altered[len(altered)-9] ^= 1
	foreign := stream
	foreign.Epoch++
	before := len(r.look(t.Context()).streams)
	for name, x := range map[string]struct {
		s      record.OriginStream
		frames [][]byte
	}{
		"altered": {stream, [][]byte{frames[0], altered}}, "of another journal": {foreign, frames[:1]}, "with a hole": {stream, [][]byte{frames[0], frames[2]}},
		"not from the first on": {stream, frames[1:2]}, "of this node": {r.own(), c.frames()[:1]},
	} {
		if err := r.storeFrames(t.Context(), x.s, x.frames); err == nil {
			t.Errorf("%s: it is stored", name)
		}
	}
	if err := r.storeFrames(t.Context(), stream, frames); err != nil {
		t.Fatal(err)
	}
	if n := len(r.look(t.Context()).streams); n < before {
		t.Fatalf("%d streams of %d", n, before)
	}
	if err := r.storeFrames(t.Context(), stream, frames); err != nil {
		t.Fatalf("twice: %v", err)
	}
}

// A part that comes too early, late or twice changes nothing, and what is too large is refused before it takes memory.
func TestThePartsOfWhatComes(t *testing.T) {
	r := &nodeReport{}
	raw := []byte("0123456789")
	q := func(from, to int) record.ReportAsk {
		return record.ReportAsk{Attempt: id(1), Promise: record.Hash{1}, What: record.ReportKeep, Digest: sha(raw), Total: 10, Offset: uint64(from), Bytes: raw[from:to]}
	}
	for i, x := range []struct {
		from, to int
		have     uint64
	}{{4, 6, 0}, {0, 4, 4}, {0, 4, 4}, {6, 10, 4}, {4, 6, 6}} {
		if a := r.answer(t.Context(), q(x.from, x.to)); a.State != record.ReportMore || a.Offset != x.have {
			t.Fatalf("part %d: %+v", i, a)
		}
	}
	other := q(0, 4)
	other.Digest[0]++
	if a := r.answer(t.Context(), other); a.Offset != 4 || a.Digest != other.Digest {
		t.Fatalf("%+v", a)
	}
	other.Offset, other.Bytes = 4, raw[4:]
	if a := r.answer(t.Context(), other); a.State != record.ReportNotSaid || !strings.Contains(a.Detail, "not the whole") {
		t.Fatalf("a wrong digest: %+v", a)
	}
	if a := r.answer(t.Context(), q(6, 10)); a.State != record.ReportMore || a.Offset != 0 {
		t.Fatalf("behind another one: %+v", a)
	}
	s := record.OriginStream{Journal: id(9)}
	big := record.ReportAsk{Attempt: id(1), Promise: record.Hash{1}, What: record.ReportStore, Stream: &s, Digest: record.Hash{1}, Total: maxFrameBatch + 1, Bytes: raw}
	if a := r.answer(t.Context(), big); a.State != record.ReportTooLarge {
		t.Fatalf("%+v", a)
	}
}

// A whole of any size goes in parts that are full but for the last one.
func TestAWholeInParts(t *testing.T) {
	pieces := [][]byte{make([]byte, record.MaxReportPart-1), {1, 2, 3}, {}, make([]byte, 2*record.MaxReportPart)}
	pieces[3][5] = 9
	w := wholeOf("", pieces...)
	var got []byte
	for n := uint64(0); n < w.total; {
		part := w.from(n)
		if len(part) == 0 || len(part) < record.MaxReportPart && n+uint64(len(part)) != w.total {
			t.Fatalf("%d bytes at %d", len(part), n)
		}
		got, n = append(got, part...), n+uint64(len(part))
	}
	if sha(got) != w.digest || uint64(len(got)) != w.total {
		t.Fatal("the parts are not the whole")
	}
}

// A node that was started as often as a report may have frames is reported and kept, in many parts. With one start more it
// is too large, by name and before anything is kept.
func TestAReportAtItsLimit(t *testing.T) {
	for _, more := range []int{0, 1} {
		nodes, _ := servedClosure(t, 47)
		b, c := nodes[roleB], nodes[roleC]
		for len(b.starts) < record.MaxReportStarts-1+more { // and the launch that reports
			b.starts = append(b.starts, record.Launch{Node: b.starts[0].Node, Incarnation: sim.UUID(9, string(rune(len(b.starts))))})
		}
		p := pairOfNodes(t, b, c)
		asks := map[uint8]int{}
		p.before = func(q *record.ReportAsk) error { asks[q.What]++; return nil }
		before := len(c.frames())
		sets, err := p.exchange(b, c)
		if more == 0 {
			if err != nil || len(sets[0].Records) != record.MaxReportStarts || asks[record.ReportSeal] < 4 || asks[record.ReportKeep] < 4 {
				t.Fatalf("%d records in %v asks: %v", len(sets[0].Records), asks, err)
			}
			if n := len(c.frames()) - before - len(sets[1].Records); n != record.MaxReportStarts {
				t.Fatalf("%d frames are kept", n)
			}
			continue
		}
		// B's own report is made, and C has nothing but its own one, of its two launches
		if err == nil || !strings.Contains(err.Error(), "does not fit") || len(c.frames()) != before+2 {
			t.Fatalf("one more: %v, %d frames", err, len(c.frames())-before)
		}
	}
}
