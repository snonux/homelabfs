package normalnode

// Attacks of the independent review of the long look (task ad5; docs/reviews/REVIEW-ad5-long-look.md). The tests of the
// findings 2, 3 and 5 were turned round with their cures, and that of finding 1 holds what stays.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// slowDoor is participant.Door in front of nodes that need long for each look at the disk: the asker hears BUSY, also for the next asks
// as long as the work goes on, and nobody hears what the work would have answered. long is for how many asks one look lasts. What a door
// keeps of a failure is not in it: TestReviewLongLookFails has the real one.
type slowDoor struct {
	p     *pairOf
	long  int
	looks map[*nodeReport]int
	left  map[*nodeReport]int
	asked int
}

func slowDoorAt(p *pairOf, long int) *slowDoor {
	d := &slowDoor{p: p, long: long, looks: map[*nodeReport]int{}, left: map[*nodeReport]int{}}
	for _, r := range p.nodes {
		look := r.look
		r.look = func(ctx context.Context) planDisk { d.looks[r]++; return look(ctx) }
	}
	return d
}

func (d *slowDoor) courier() takeover.Courier {
	way := d.p.courier()
	ask := way.Ask
	way.Ask = func(ctx context.Context, q takeover.ReportCall) (record.ReportPart, error) {
		r := d.p.nodes[q.Ask.To.Node]
		busy := record.ReportPart{Ask: q.Ask.Ask, By: r.self, State: record.ReportBusy}
		if d.asked++; d.left[r] > 0 {
			d.left[r]--
			return busy, nil
		}
		before := d.looks[r]
		part, err := ask(ctx, q)
		if d.looks[r] == before || err != nil {
			return part, err
		}
		d.left[r] = d.long
		return busy, nil
	}
	return way
}

// lateFrame gives the copy at r the frame raw as the catch-up does (catchUpTransport.read), past storeFrames.
func lateFrameAt(t *testing.T, r *nodeReport, raw []byte) {
	t.Helper()
	ingest, err := r.copies(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ingest(t.Context(), ref.Stream.Origin, raw); err != nil || got.Action != receiver.Appended {
		t.Fatalf("%+v, %v", got, err)
	}
}

// Finding 1, which stays, and nodeReport.wholeFor says so: a frame of A that is written at B behind the look at B is not in what B says it
// has. C does not get it, and the attempt ends at S5: no survey is made of two different disks. Only a frame that passed the authorizer before
// the promise can come so. The command given again looks anew, and brings it.
func TestReviewLongLookLateFrame(t *testing.T) {
	nodes, _ := servedClosure(t, 43)
	b, c := nodes[roleB], nodes[roleC]
	p := pairOfNodes(t, b, c)
	p.copiesOf(nodes[roleA], b, 3)
	p.copiesOf(nodes[roleA], c, 3)
	all := nodes[roleA].frames()
	slices.Reverse(all)
	way, atB, atC := p.courier(), p.nodes[p.self(b).Node], p.self(c)
	var err error
	for i, n := range []*reported{b, c} {
		if p.sets[i], err = way.Report(t.Context(), n.auth, p.promise, p.self(n)); err != nil {
			t.Fatal(err)
		}
	}
	s2 := func(of int, from, to record.Launch) {
		t.Helper()
		if _, err := way.Keep(t.Context(), p.sets[of], to); err != nil {
			t.Fatal(err)
		}
		if err := way.Bring(t.Context(), p.sets[of], from, to); err != nil {
			t.Fatal(err)
		}
	}
	s2(1, atC, p.self(b))
	lateFrameAt(t, atB, all[3])
	s2(0, p.self(b), atC)
	_, err = p.agrees(b, c)
	if name := takeover.EndName(err); name != "NEEDS_OPERATOR(surveys-differ)" {
		t.Fatalf("S5 ends as %q, %v", name, err)
	}
	p = pairOfNodes(t, b, c)
	if _, err := p.exchange(b, c); err != nil {
		t.Fatal(err)
	}
	if _, err := p.agrees(b, c); err != nil {
		t.Fatalf("given again: %v", err)
	}
}

// realDoor puts the door of each node in front of it. limit is the time of one ask.
func (p *pairOf) realDoor(limit time.Duration) takeover.Courier {
	way := p.courier()
	doors := map[record.UUID]*participant.Door{}
	for node, r := range p.nodes {
		door, err := participant.NewDoor(func() error { return nil }, attemptsOf{r.authority}, limit)
		if err != nil {
			p.t.Fatal(err)
		}
		p.t.Cleanup(func() { _ = door.End() })
		doors[node] = door
	}
	way.Ask = func(ctx context.Context, q takeover.ReportCall) (record.ReportPart, error) {
		r := p.nodes[q.Ask.To.Node]
		return doors[r.self.Node].Report(ctx, r.self, participant.ReportRequest{From: asker, Authority: q.Authority, Closure: q.Closure, Ask: q.Ask},
			func(ctx context.Context, q participant.ReportRequest) record.ReportPart { return r.answer(ctx, q.Ask) }), nil
	}
	way.Wait = func(context.Context, time.Duration) error { time.Sleep(5 * time.Millisecond); return nil }
	return way
}

// Finding 2: what a long look ends with if it is an error goes to the next ask, once, and then the node looks again. Before the cure it was
// told to nobody: the asker heard for good only that the node is at work.
func TestReviewLongLookFails(t *testing.T) {
	for name, what := range map[string]func(takeover.Courier, *pairOf, *reported) error{
		"holds": func(way takeover.Courier, p *pairOf, b *reported) error {
			_, err := way.Says(t.Context(), p.sets[1], p.self(b))
			return err
		},
		"seal": func(way takeover.Courier, p *pairOf, b *reported) error {
			_, err := way.Report(t.Context(), b.auth, p.promise, p.self(b))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			nodes, _ := servedClosure(t, 44)
			b := nodes[roleB]
			p := pairOfNodes(t, b, nodes[roleC])
			r := p.nodes[p.self(b).Node]
			broken := errors.New("a frame that cannot be read")
			look, looks := r.look, 0
			hold := time.Duration(0)
			r.look = func(ctx context.Context) planDisk {
				looks++ // only behind the door, which lets one in at a time
				time.Sleep(hold)
				d := look(ctx)
				d.unknown = broken
				return d
			}
			if err := what(p.courier(), p, b); err == nil || !strings.Contains(err.Error(), broken.Error()) {
				t.Fatalf("a short look tells it: %v", err)
			}
			hold, looks = 60*time.Millisecond, 0
			way := p.realDoor(20 * time.Millisecond)
			for try := range 3 {
				if err := what(way, p, b); err == nil || !strings.Contains(err.Error(), broken.Error()) {
					t.Fatalf("a long look, try %d: %v", try+1, err)
				}
			}
			if looks < 3 {
				t.Fatalf("%d looks for three tries: a failure is told twice", looks)
			}
		})
	}
}

// Every ask of S1, S2 and S5 ends if a look lasts longer than one ask, and finding 3: also if it lasts longer than a whole try of the
// controller. Before the cure that asked for the survey under another name (Look) each time, and S5 never ended.
func TestReviewLongLookEachAsk(t *testing.T) {
	for name, x := range map[string]struct {
		long int
	}{"asks": {5}, "tries": {45}} {
		t.Run(name, func(t *testing.T) {
			nodes, _ := servedClosure(t, 45)
			b, c := nodes[roleB], nodes[roleC]
			p := pairOfNodes(t, b, c)
			p.copiesOf(nodes[roleA], b, 5)
			p.copiesOf(nodes[roleA], c, 3)
			d := slowDoorAt(p, x.long)
			again := func(what string, tries int, f func(takeover.Courier) error) error {
				t.Helper()
				var err error
				for range tries {
					if err = f(d.courier()); err == nil || takeover.WaitReason(err) == "" {
						break
					}
				}
				t.Logf("%s: %d asks, looks %v, %v", what, d.asked, d.looks, err)
				return err
			}
			for i, n := range []*reported{b, c} {
				if err := again("S1", 8, func(way takeover.Courier) (err error) {
					p.sets[i], err = way.Report(t.Context(), n.auth, p.promise, p.self(n))
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			for i, n := range []*reported{b, c} {
				other := []*reported{b, c}[1-i]
				if err := again("S2", 12, func(way takeover.Courier) error {
					_, err := way.Keep(t.Context(), p.sets[1-i], p.self(n))
					if err == nil {
						err = way.Bring(t.Context(), p.sets[1-i], p.self(other), p.self(n))
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			pair := [2]record.Launch{p.self(b), p.self(c)}
			err := again("S5", 12, func(way takeover.Courier) (err error) {
				var says [2]record.ReportSaid
				for i, at := range pair {
					if says[i], err = way.Says(t.Context(), p.sets[1-i], at); err != nil {
						return err
					}
				}
				_, err = way.Agree(t.Context(), pair, says)
				return err
			})
			if err != nil {
				t.Fatalf("S5 does not end: %v", err)
			}
		})
	}
}

// What is kept is of one attempt, and gone with it (finding 5) or with the launch.
func TestReviewLongLookOtherAttempt(t *testing.T) {
	nodes, _ := servedClosure(t, 46)
	b := nodes[roleB]
	p := pairOfNodes(t, b, nodes[roleC])
	r := p.nodes[p.self(b).Node]
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	looks, look := 0, r.look
	r.look = func(ctx context.Context) planDisk { looks++; return look(ctx) }
	q := record.ReportAsk{Attempt: r.promise.Transition, Promise: record.Hash{1}, What: record.ReportHolds}
	ask := func(want int) {
		t.Helper()
		if part := r.answer(t.Context(), q); part.State != record.ReportTold || looks != want {
			t.Fatalf("%+v after %d looks, not %d", part, looks, want)
		}
	}
	ask(1)
	ask(1)
	q.Promise[0]++
	ask(2)
	q.Attempt = id(99)
	ask(3)
	q.What = record.ReportSeal // another ask does not take its place
	if part := r.answer(t.Context(), q); part.State != record.ReportTold {
		t.Fatal(part)
	}
	n := looks
	q.What = record.ReportHolds
	ask(n)
	r.promise.Transition = id(98)
	if r.forgetsOther(); r.memory().parts.holds != nil || r.memory().parts.out != nil {
		t.Fatal("it outlives its attempt")
	}
}

// Finding 3 at L1: a node reads its whole disk again for each question, and that is not in what it keeps of a choice. A step can ask one
// node for two things, so a node keeps the answer to one while the other is asked again.
func TestReviewLongLookChoice(t *testing.T) {
	for name, x := range map[string]struct {
		long int
	}{"asks": {5}, "tries": {45}} {
		t.Run(name, func(t *testing.T) {
			w := aWorld(t, 963)
			d := slowDoorAt(w.pairOf, x.long)
			var err error
			other := w.q
			other.Successor.Volumes = slices.Clone(other.Successor.Volumes)
			other.Successor.Volumes[0].Configuration = id(223)
			for range 8 {
				if _, err = d.courier().Choice(t.Context(), record.ReportSelect, w.self(w.nodes[0]), w.q); err == nil {
					_, err = d.courier().Choice(t.Context(), record.ReportSelect, w.self(w.nodes[0]), other)
				}
				if err == nil {
					break
				}
			}
			if err != nil {
				t.Fatalf("it does not end: %v", err)
			}
		})
	}
}

// The catch-up brings nothing to a node whose promise closed the authority: no frame passes its authorizer. So behind C4 only a frame
// that passed before can still be written (finding 1).
func TestReviewLongLookCatchUp(t *testing.T) {
	c := newCatchUpWorld(t, 64)
	c.openAll()
	c.write(roleA, 3)
	c.until("three frames at B", func() bool { return c.through(roleA, roleB) >= 3 })
	r := c.reporterAt(roleB, attemptOver(t, c.w.authority))
	at := func() uint64 {
		h, err := r.holdings(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range h.Copies {
			if f.Stream == c.own(roleA).Stream() {
				return f.Sequence
			}
		}
		return 0
	}
	c.write(roleA, 1)
	last := c.own(roleA).Next() - 1
	c.until("the frames before the stop at B", func() bool { return at() >= last })
	floor := &toggleFloor{}
	floor.closed.Store(true)
	if err := c.svc[roleB].repl.Authorizer().SetPromiseFloor(floor); err != nil {
		t.Fatal(err)
	}
	c.write(roleA, 4)
	for range 300 {
		c.tick()
	}
	if n := at(); n > last {
		t.Fatalf("B took frame %d behind its promise, and it had %d", n, last)
	}
}

// What a question left makes room for newer ones, and what came at S2 is not kept beside another ask: that one is asked by the same bytes
// each time, and its answer has to be from the disk.
func TestWhatANodeKeepsOfQuestions(t *testing.T) {
	var p transfers
	ask := func(what, n uint8) *incoming {
		return p.comes(record.ReportAsk{What: what, Digest: record.Hash{what, n}})
	}
	for n := range uint8(mostLeft + 2) {
		ask(record.ReportView, n).left = &whole{total: uint64(n)}
	}
	if in := ask(record.ReportView, 5); in.left == nil || in.left.total != 5 || len(p.left) != mostLeft {
		t.Fatalf("%+v, %d are kept", in, len(p.left))
	}
	if ask(record.ReportView, 0).left != nil {
		t.Fatal("the oldest one is kept for good")
	}
	for _, what := range []uint8{record.ReportKeep, record.ReportStore} {
		ask(what, 1).left = &whole{}
		if ask(what, 1).left == nil {
			t.Fatalf("ask %d that comes twice is done twice", what)
		}
		ask(record.ReportView, 0)
		if ask(what, 1).left != nil {
			t.Fatalf("ask %d is answered from memory", what)
		}
	}
}

// Behind V1 nobody asks for the report or the choice any more, and they are large (finding 5).
func TestNothingLargeStaysBehindV1(t *testing.T) {
	z := behindI4(t, 951)
	m := z.at(0).memory()
	if m.parts.out == nil || m.choice == nil {
		t.Fatalf("nothing was kept before: %t %t", m.parts.out != nil, m.choice != nil)
	}
	z.servers[0].err = errors.New("not yet")
	if _, err := z.active(record.ReportServe, 0); err == nil || m.choice == nil {
		t.Fatal("it goes before the node serves", err)
	}
	z.servers[0].err = nil
	for range 2 {
		if _, err := z.active(record.ReportServe, 0); err != nil || m.parts.out != nil || m.parts.holds != nil || m.choice != nil {
			t.Fatal(err, m.parts.out != nil, m.parts.holds != nil, m.choice != nil)
		}
	}
}
