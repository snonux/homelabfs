package normalnode

// Attacks of the independent review of the long look (task ad5; docs/reviews/REVIEW-ad5-long-look.md). A test that names a finding
// holds what the code does today, and the cure turns it round.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// slowDoor is participant.Door in front of nodes that need long for each look at the disk: the asker hears BUSY, also for the next asks
// as long as the work goes on, and nobody hears what the work would have answered. long is for how many asks one look lasts.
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

// Finding 1: a frame of A that is written at B behind the look at B is not in what B says it has. C does not get it, and the attempt
// ends at S5, where before the change C got it. Only a frame that passed the authorizer before the promise can come so.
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
		t.Fatalf("cured? S5 ends as %q, %v", name, err)
	}
}

// Finding 2: what a long look ends with is told to nobody if it is an error. The next ask looks again, and so on for good: the asker
// hears only that the node is at work.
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
			look := r.look
			r.look = func(ctx context.Context) planDisk { d := look(ctx); d.unknown = broken; return d }
			if err := what(p.courier(), p, b); err == nil || !strings.Contains(err.Error(), broken.Error()) {
				t.Fatalf("a short look tells it: %v", err)
			}
			d := slowDoorAt(p, 3)
			for range 5 {
				if err := what(d.courier(), p, b); err == nil || strings.Contains(err.Error(), broken.Error()) || !strings.Contains(err.Error(), "is at work") {
					t.Fatalf("cured? after %d looks: %v", d.looks[r], err)
				}
			}
			if d.looks[r] < 20 {
				t.Fatalf("%d looks", d.looks[r])
			}
		})
	}
}

// Every ask of S1, S2 and S5 ends if a look lasts longer than one ask, and finding 3: at S5 none does if it lasts longer than a whole
// try of the controller, as that asks for the survey under another name (Look) each time.
func TestReviewLongLookEachAsk(t *testing.T) {
	for name, x := range map[string]struct {
		long int
		ends bool
	}{"asks": {5, true}, "tries": {45, false}} {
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
			if (err == nil) != x.ends {
				t.Fatalf("S5 ends %t, cured? %v", err == nil, err)
			}
		})
	}
}

// What is kept is of one attempt, and gone with the launch. It stays in memory behind the attempt (finding 5).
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
	if r.forgetsOther(); r.memory().parts.holds == nil {
		t.Fatal("cured: it goes with its attempt")
	}
}

// Finding 3 at L1: a node reads its whole disk again for each question, and that is not in what it keeps of a choice.
func TestReviewLongLookChoice(t *testing.T) {
	for name, x := range map[string]struct {
		long int
		ends bool
	}{"asks": {5, true}, "tries": {45, false}} {
		t.Run(name, func(t *testing.T) {
			w := aWorld(t, 963)
			d := slowDoorAt(w.pairOf, x.long)
			var err error
			for range 8 {
				if _, err = d.courier().Choice(t.Context(), record.ReportSelect, w.self(w.nodes[0]), w.q); err == nil {
					break
				}
			}
			if (err == nil) != x.ends || err != nil && !strings.Contains(err.Error(), "is at work") {
				t.Fatalf("it ends %t, cured? %v", err == nil, err)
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
