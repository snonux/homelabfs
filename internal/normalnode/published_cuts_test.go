package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// These tests are docs/spec/Transactions/07-one-order-visible-cuts.md (r15 slice 4d-4e):
// which cuts A's published log has, in which order a cut gets its marks, and what counts
// after a power cut at each step.

// read is a READDIR of the root by C through A's read server, as a reader of the cut does
// it. atLeast is the cut that the reader names, or nil.
func (r *runWorld) read(atLeast *record.SelectedRef) (record.ReadReply, error) {
	r.t.Helper()
	a := r.nodes[roleA].r
	a.mu.Lock()
	reads, hash := a.reads, a.hash
	a.mu.Unlock()
	if reads == nil {
		return record.ReadReply{}, ErrNotReady
	}
	v := r.authority.Volumes[0].Volume
	q := record.ReadRequest{Kind: 3, Read: sim.UUID(r.seed, "read"), Volume: v, View: r.view, Object: record.ObjectID{Home: v, Allocation: sim.UUID(1, "root")}, AtLeast: atLeast}
	out, err := reads.Serve(r.t.Context(), record.NormalControl{Header: record.ControlHeader{Authority: hash, Closure: r.authority.Closure,
		Sender: r.nodes[roleC].launch, Receiver: r.nodes[roleA].launch, Session: sim.UUID(r.seed, "reader")}, Payload: q})
	if err != nil {
		return record.ReadReply{}, err
	}
	reply := out.Payload.(record.ReadReply)
	if reply.Code != 0 {
		r.t.Fatalf("the READDIR of the root has code %d", reply.Code)
	}
	return reply, nil
}

// listed are the names of a READDIR reply, as runWorld.names gives those of the view.
func listed(reply record.ReadReply) string {
	var out []string
	for _, name := range []string{"one", "two", "three"} {
		for _, e := range reply.Entries {
			if e.Name == name {
				out = append(out, name)
			}
		}
	}
	return strings.Join(out, " ")
}

// chainCut is a slot that A selected, as its journal has it.
type chainCut struct {
	cut record.SelectedRef
	// counts: part 7, item 2 gives it a cut, as an ordinary write or a COMMITTED COMPLETE.
	counts bool
	what   string
}

// journal reads A's journal of the installed authority: the payload of each frame, and the
// frames in their order.
func (r *runWorld) journal() (payloads map[record.NormalRef]any, order []record.NormalRef) {
	r.t.Helper()
	src, err := ownSource(r.closure().source)
	if err != nil {
		r.t.Fatal(err)
	}
	cursor, err := src.Cursor(r.t.Context(), nil)
	if err != nil {
		r.t.Fatal(err)
	}
	payloads = map[record.NormalRef]any{}
	for {
		raw, _, err := cursor.Next(r.t.Context())
		if errors.Is(err, io.EOF) {
			return payloads, order
		}
		if err != nil {
			r.t.Fatal(err)
		}
		rec, err := record.DecodeNormal(raw)
		if err != nil {
			r.t.Fatal(err)
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			r.t.Fatal(err)
		}
		payloads[ref], order = rec.Payload, append(order, ref)
	}
}

// chainCuts is every certificate in A's journal, and what its grant is. No product code of
// the published log reads the journal.
func (r *runWorld) chainCuts() (out []chainCut) {
	r.t.Helper()
	payloads, order := r.journal()
	for _, ref := range order {
		s, ok := payloads[ref].(record.SlotSelection)
		if !ok {
			continue
		}
		c := chainCut{cut: record.SelectedRef{Slot: s.Slot, Certificate: ref}, what: fmt.Sprintf("%T", payloads[s.Grant])}
		switch g := payloads[s.Grant].(type) {
		case record.NormalGrant:
			c.counts = s.Outcome == 1
		case record.TxnComplete:
			c.counts = g.Outcome.Outcome == record.TxnCommitted
			c.what += fmt.Sprintf(" with outcome %d", g.Outcome.Outcome)
		default:
			if _, phase := record.PhaseGrant(g); !phase {
				r.t.Fatalf("slot %d has the grant %T", s.Slot.Serial, g)
			}
		}
		out = append(out, c)
	}
	return out
}

// logIsTheChain wants the published log to have exactly the cuts that part 7 gives: a read
// that names one of them is answered, and one that names any other slot of the chain is
// INVALID and gates nothing. It returns how many cuts count and how many do not. A is at
// rest.
func (r *runWorld) logIsTheChain() (counting, others int) {
	r.t.Helper()
	log := r.closure().published
	var newest *record.SelectedRef
	for _, c := range r.chainCuts() {
		got, ok := log.PublishedAt(c.cut.Slot.Serial)
		if ok != c.counts || ok && got != c.cut {
			r.t.Fatalf("slot %d (%s): the log has it %v, as %+v", c.cut.Slot.Serial, c.what, ok, got)
		}
		_, err := r.read(&c.cut)
		if c.counts {
			counting, newest = counting+1, &c.cut
			if err != nil {
				r.t.Fatalf("a reader that names the cut of slot %d (%s): %v", c.cut.Slot.Serial, c.what, err)
			}
			continue
		}
		others++
		if !errors.Is(err, fsapi.Invalid) {
			r.t.Fatalf("a reader that names slot %d (%s), which has no cut: %v", c.cut.Slot.Serial, c.what, err)
		}
		if _, err := r.read(nil); newest != nil && err != nil {
			r.t.Fatalf("the refused cut of slot %d gated its reader: %v", c.cut.Slot.Serial, err)
		}
	}
	if got, ok := log.Newest(); ok != (newest != nil) || ok && got != *newest {
		r.t.Fatalf("a manifest would name %+v (%v), and the newest cut is %+v", got, ok, newest)
	}
	return counting, others
}

// A transaction has one cut, that of its COMMITTED COMPLETE, and the log has it: the view
// shows it, so a reader hears of it and names it. No other phase slot has one, so the
// serials of the log have gaps (part 7, item 2).
func TestTheLogHasTheCutOfACommittedComplete(t *testing.T) {
	r := newRunWorld(t, 61)
	r.ready()
	before, err := r.read(nil)
	if err != nil || listed(before) != "one" {
		t.Fatalf("%v, %s", err, listed(before))
	}
	if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	reply, err := r.read(nil)
	if err != nil || listed(reply) != "two" || reply.Cut == before.Cut {
		t.Fatalf("after the rename: %v, %s", err, listed(reply))
	}
	if again, err := r.read(&reply.Cut); err != nil || again.Cut != reply.Cut {
		t.Fatalf("a reader names the cut that A's READ_REPLY gave it: %v", err)
	}
	if last := r.closure().machine.Last(); last == nil || last.Slot.Serial <= reply.Cut.Slot.Serial {
		t.Fatalf("the result's slot %+v is not behind the cut", last)
	}
	r.create("three") // the order goes on over the gap
	if counting, others := r.logIsTheChain(); counting != 3 || others < 5 {
		t.Fatalf("%d cuts count and %d slots have none", counting, others)
	}
	r.install() // the same authority again keeps the log
	if again, err := r.read(&reply.Cut); err != nil || listed(again) != "two three" {
		t.Fatalf("after a second install: %v", err)
	}
	r.carriersWell()
}

// countingNetwork counts the PUBLISHED that leave.
type countingNetwork struct {
	sequencer.Network
	published int
}

func (n *countingNetwork) Published(context.Context, record.Launch, record.Published) error {
	n.published++
	return nil
}

// The entry of a transaction's cut has the cut alone, as that of an ordinary write has until
// it is complete. For the ordinary one an acceptance of its result gets PUBLISHED again. For
// the transaction's nothing is made up from what an acceptance names: it is refused.
func TestNoPublishedIsMadeOfATransactionsCut(t *testing.T) {
	net := &countingNetwork{}
	log, err := NewPublishedLog(net)
	if err != nil {
		t.Fatal(err)
	}
	cut := func(serial uint64) record.SelectedRef {
		return record.SelectedRef{Slot: record.OrderedSlot{Authority: record.Hash{1}, Serial: serial}, Certificate: record.NormalRef{Sequence: serial, SHA256: record.Hash{byte(serial)}}}
	}
	ordinary, complete := cut(1), cut(2)
	if added, err := log.Note(complete); err != nil || !added || log.wrote() {
		t.Fatalf("%v, %v; the cut of a transaction counts as a published write: %v", added, err, log.wrote())
	}
	if added, err := log.record(ordinary); err != nil || !added || !log.wrote() {
		t.Fatal(added, err)
	}
	acceptance := func(c record.SelectedRef) record.MemoryAcceptance {
		return record.MemoryAcceptance{Slot: c.Slot, Phase: resultPhase}
	}
	if done, err := log.again(t.Context(), record.Launch{}, acceptance(ordinary), false); err != nil || !done || net.published != 1 {
		t.Fatalf("an ordinary cut: %v, %v, %d sent", done, err, net.published)
	}
	if done, err := log.again(t.Context(), record.Launch{}, acceptance(complete), false); !errors.Is(err, fsapi.Invalid) || done || net.published != 1 {
		t.Fatalf("the cut of a transaction: %v, %v, %d sent", done, err, net.published)
	}
	if got, ok := log.PublishedAt(2); !ok || got != complete {
		t.Fatal("the cut is gone")
	}
	log.TakeBack(complete)
	if _, ok := log.PublishedAt(2); ok || log.ofTransaction(2) {
		t.Fatal("the cut was not taken back")
	}
}

// markedDomain is a cache domain whose proof is asked for inside the view's Publish of a
// transaction: there the cut is noted and not shown yet. at is called there, once.
type markedDomain struct {
	testDomain
	at    atomic.Pointer[func() error]
	noted atomic.Pointer[record.SelectedRef] // the log's newest cut at that place
}

func (d *markedDomain) heldFor(ctx context.Context, id record.TxnID, evidence record.Hash) error {
	if at := d.at.Swap(nil); at != nil {
		if err := (*at)(); err != nil {
			return err
		}
	}
	return d.testDomain.heldFor(ctx, id, evidence)
}

// notes makes the domain look at log where the cut is noted, and then do what.
func (d *markedDomain) notes(log func() *PublishedLog, what func() error) {
	at := func() error {
		if cut, ok := log().Newest(); ok {
			d.noted.Store(&cut)
		}
		return what()
	}
	d.at.Store(&at)
}

func markedRuns(seed uint64, d *markedDomain) func(*RoleConfig) {
	return func(c *RoleConfig) {
		c.runs.domains = []runDomain{{RunDomain: RunDomain{Domain: logicalview.Domain{ID: sim.UUID(seed, "domain"), Session: sim.UUID(seed, "domain/session")}, Clean: d.clean}, Barrier: d, Held: d.heldFor}}
	}
}

// The marks of a transaction's cut come in their order (part 7, item 3): noted while the
// view does not show it, and taken back if the view refuses. Then the service has failed for
// good and the gate of the view stays shut.
func TestACutIsNotedBeforeItIsShown(t *testing.T) {
	for _, refused := range []bool{false, true} {
		t.Run(fmt.Sprintf("the view refuses %v", refused), func(t *testing.T) {
			d := &markedDomain{}
			r := newMarkedWorld(t, 62, d)
			cl := r.closure()
			d.notes(func() *PublishedLog { return cl.published }, func() error {
				if refused {
					return errors.New("the domain does not stand by its word")
				}
				return nil
			})
			out := answered(r, r.rename(1, "one", "two"))
			noted := d.noted.Load()
			if noted == nil {
				t.Fatal("the view was asked to show a cut that the log had not noted")
			}
			complete := false
			for _, c := range r.chainCuts() {
				complete = complete || c.cut == *noted && c.counts
			}
			if !complete {
				t.Fatalf("noted was %+v, which is not the COMMITTED COMPLETE", noted)
			}
			reply, err := r.read(nil)
			if !refused {
				if out.State != fsapi.Committed || err != nil || reply.Cut != *noted || listed(reply) != "two" {
					t.Fatalf("%+v; a reader gets %+v, %v", out, reply.Cut, err)
				}
				return
			}
			if out.State != fsapi.Indeterminate || err == nil || errors.Is(err, sequencer.ErrNoPublishedCut) {
				t.Fatalf("%+v; the gate of the view is open: %v", out, err)
			}
			r.tookBack(*noted)
		})
	}
}

// newMarkedWorld is a run world with the file "one" and a session, whose view has the cache
// domain d. Nothing has a cut yet.
func newMarkedWorld(t *testing.T, seed uint64, d *markedDomain) *runWorld {
	t.Helper()
	r := newRunWorldWith(t, seed, func(_ int, c *RoleConfig) {
		c.Committed = withFile{c.Committed}
		markedRuns(seed, d)(c)
	})
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	if out := r.register(); out.State != fsapi.SessionReady {
		t.Fatalf("%+v", out)
	}
	if _, ok := r.closure().published.Newest(); ok {
		t.Fatal("the session has a cut")
	}
	return r
}

// tookBack wants the first cut of the log, noted, to be forgotten after the view refused it,
// and the service to have failed for good.
func (r *runWorld) tookBack(noted record.SelectedRef) {
	r.t.Helper()
	cl := r.closure()
	if cl.runs.service.Err() == nil {
		r.t.Fatal("the service lives")
	}
	if cut, ok := cl.published.Newest(); ok {
		r.t.Fatalf("the cut %+v was not taken back", cut)
	}
	if _, err := r.read(&noted); !errors.Is(err, fsapi.Invalid) {
		r.t.Fatalf("a reader that names the cut that was taken back: %v", err)
	}
}

// newMarkedPowerWorld is a power world whose view has a cache domain.
func newMarkedPowerWorld(t *testing.T, seed uint64, d *markedDomain) *powerWorld {
	t.Helper()
	return newPowerWorldWith(t, seed, vfs.Lose, markedRuns(seed, d))
}

// seen is what a reader of the first A can have, at the latest: its RAM is asked when the
// power has gone, and no reply left it later than that.
type seen struct {
	reply record.ReadReply
	any   bool
	names string
}

func (w *powerWorld) lastRead() seen {
	w.t.Helper()
	reply, err := w.read(nil)
	if err != nil {
		return seen{}
	}
	if got, ok := w.closure().published.PublishedAt(reply.Cut.Slot.Serial); !ok || got != reply.Cut {
		w.t.Fatalf("a READ_REPLY names the cut of slot %d, which the log does not have", reply.Cut.Slot.Serial)
	}
	return seen{reply, true, listed(reply)}
}

// readsOn is the reader of the dead A under the successor, before it renamed anything more.
// The cut that it has does not count and gates nothing. A read that is answered names a cut
// of the successor, which the reader may name at once, and shows what the reader saw
// before. False: the read was refused.
func (w *powerWorld) readsOn(s seen, when string) (record.ReadReply, bool) {
	w.t.Helper()
	if s.any {
		if _, err := w.read(&s.reply.Cut); !errors.Is(err, fsapi.Invalid) {
			w.t.Fatalf("%s: a reader that names the cut of the old authority: %v", when, err)
		}
	}
	reply, err := w.read(nil)
	if errors.Is(err, sequencer.ErrReadBehind) {
		w.t.Fatalf("%s: the old cut gated its reader", when)
	}
	if err != nil {
		return reply, false
	}
	if reply.Cut.Slot.Authority != w.nodes[roleA].r.hash {
		w.t.Fatalf("%s: the successor names a cut of another authority", when)
	}
	if s.names == "two" && listed(reply) != "two" {
		w.t.Fatalf("%s: a reader saw the rename, and now reads %q", when, listed(reply))
	}
	if _, err := w.read(&reply.Cut); err != nil {
		w.t.Fatalf("%s: a reader that names the cut that the successor gave it: %v", when, err)
	}
	return reply, true
}

// counts is the life after a power cut of A, and of B too if both: what part 7, item 4 says
// of it. s is what a reader of the dead A may have seen, and decided says that the COMMIT
// was durable for sure. It reports whether the successor showed a cut of its own for the
// first rename.
func (w *powerWorld) counts(both bool, s seen, decided bool) (own bool) {
	w.t.Helper()
	w.net.lose.set(nil)
	w.cut(both)
	if !w.begin() {
		w.t.Fatal("the successor is dark")
	}
	look := func(when string) (record.ReadReply, bool) {
		w.t.Helper()
		return w.readsOn(s, when)
	}
	for resumed, deadline := false, time.Now().Add(gcWait); !resumed; { // nobody asks for anything
		if time.Now().After(deadline) {
			w.t.Fatal("the recovered sessions wait for a client that asks")
		}
		look("before the first run has ended")
		w.closure().drive(w.t.Context())
		w.net.settle()
		select {
		case <-w.closure().runs.service.Resumed():
			resumed = true
		default:
		}
	}
	_, own = look("after the first run")
	if !w.work(1) {
		w.t.Fatal("the successor is dark")
	}
	w.after(1)
	if (s.names == "two" || decided) && (w.aborts != 0 || w.told[1].State != fsapi.Committed) {
		w.t.Fatalf("the rename was decided, or seen as %q, and the successor aborted it: %+v", s.names, w.told[1])
	}
	if reply, ok := look("after the client asked again"); ok && listed(reply) != "two" {
		w.t.Fatalf("the successor shows %q", listed(reply))
	}
	w.logIsTheChain()
	if !w.work(3) {
		w.t.Fatal("the successor is dark")
	}
	w.after(3)
	if counting, _ := w.logIsTheChain(); counting < 2 {
		w.t.Fatalf("%d cuts of the successor count", counting)
	}
	return own
}

// A power cut of A before each of its syncs, alone or with B. The log is gone with it, at
// whatever step: no old cut counts, none is taken over, what a reader saw stays true, and
// the successor's own cuts are in its own log.
func TestCutsCountAfterAPowerCutAtEachSync(t *testing.T) {
	for i, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("B too %v", both), func(t *testing.T) {
			t.Parallel()
			saw, own := 0, 0
			cuts(t, 4+i, func(at int) bool {
				w := newPowerWorld(t, 98, vfs.Lose)
				w.power[roleA].at = at
				if w.begin() && w.work(1) {
					return false
				}
				s := w.lastRead()
				if s.any {
					saw++
				}
				if w.counts(both, s, false) {
					own++
				}
				return true
			})
			if t.Logf("%d times a reader had seen the rename, %d times the successor showed it itself", saw, own); saw == 0 || own == 0 {
				t.Fatal("the cuts did not come to both sides of the cut that is shown")
			}
		})
	}
}

// The same at each message between A and B.
func TestCutsCountAfterAPowerCutAtEachMessage(t *testing.T) {
	saw, own := 0, 0
	cuts(t, 5, func(at int) bool {
		w := newPowerWorld(t, 99, vfs.Lose)
		w.cutAtMessage(at)
		if w.begin() && w.work(1) {
			return false
		}
		s := w.lastRead()
		if s.any {
			saw++
		}
		if w.counts(false, s, false) {
			own++
		}
		return true
	})
	if t.Logf("%d times a reader had seen the rename, %d times the successor showed it itself", saw, own); saw == 0 || own == 0 {
		t.Fatal("the cuts did not come to both sides of the cut that is shown")
	}
}

// cutAtMark is called where the cut is noted and not shown yet, and ends A's power for mark.
func (w *powerWorld) cutAtMark(mark string) error {
	p := w.power[roleA]
	switch mark {
	case "noted":
		p.cut()
	case "shown": // at the next sync, that of the result's grant
		p.mu.Lock()
		p.at = p.syncs + 1
		p.mu.Unlock()
	default: // the power goes with the refusal: a service that failed has no later step
		p.cut()
		return errors.New("the domain does not stand by its word")
	}
	return nil
}

// A power cut at each change of a mark (part 7, items 3 and 4). COMPLETE is protected at all
// of them, so the successor finishes the transaction and never aborts it.
//
//   - noted: the power goes before the view shows the cut. Nobody saw the effect.
//   - shown: it goes at the next sync, that of the result's grant. A reader has the cut.
//   - taken back: the view refused, and the power goes there. The log forgot the cut and
//     the gate stays shut, so nobody saw the effect, and only a recovery goes on.
func TestCutsCountAfterAPowerCutAtEachMark(t *testing.T) {
	for _, mark := range []string{"noted", "shown", "taken back"} {
		for _, both := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, B too %v", mark, both), func(t *testing.T) {
				t.Parallel()
				d := &markedDomain{}
				w := newMarkedPowerWorld(t, 100, d)
				d.notes(func() *PublishedLog { return w.closure().published }, func() error { return w.cutAtMark(mark) })
				if w.begin() && w.work(1) {
					t.Fatal("the power did not go")
				}
				noted := d.noted.Load()
				if noted == nil {
					t.Fatal("the view was asked to show a cut that the log had not noted")
				}
				var s seen
				switch mark {
				case "shown":
					if s = w.lastRead(); s.names != "two" || s.reply.Cut != *noted {
						t.Fatalf("a reader of the shown cut gets %+v", s)
					}
				case "taken back":
					if _, ok := w.closure().published.Newest(); ok || w.closure().runs.service.Err() == nil {
						t.Fatalf("the cut was not taken back, or the service lives: %v", w.closure().runs.service.Err())
					}
					if s = w.lastRead(); s.any {
						t.Fatalf("a reader behind the shut gate gets %+v", s)
					}
				}
				if !w.counts(both, s, true) {
					t.Fatal("the successor did not show the decided rename under a cut of its own")
				}
			})
		}
	}
}

// A power cut of C, and one of B, changes nothing in A's log: a reader goes on with the cut
// that it has, until an install gives A another authority (part 7, item 4).
func TestThePowerOfAnotherNodeLeavesTheLog(t *testing.T) {
	w := newPowerWorld(t, 101, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	s := w.lastRead()
	if s.names != "two" {
		t.Fatalf("%+v", s)
	}
	counting, others := w.logIsTheChain()
	for _, role := range []int{roleC, roleB} {
		w.boot(role)
		if again, err := w.read(&s.reply.Cut); err != nil || again.Cut != s.reply.Cut {
			t.Fatalf("after the power cut of node %d: %v", role, err)
		}
		if c, o := w.logIsTheChain(); c != counting || o != others {
			t.Fatalf("after the power cut of node %d the log has %d cuts and leaves %d out, before %d and %d", role, c, o, counting, others)
		}
	}
}
