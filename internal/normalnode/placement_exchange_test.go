package normalnode

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/count"
	"git.buetow.org/homelabfs/internal/transport"
)

// exchangeWorld is the carrier world with counters and an exchange on the
// given roles, one fake clock, and no timer: the test ticks.
type exchangeWorld struct {
	*simWorld
	n     *memNet
	clock *placementClock
	x     [roles]*placementExchange
}

func newExchangeWorld(t *testing.T, seed uint64, on ...int) *exchangeWorld {
	t.Helper()
	w, n := newCarrierWorld(t, seed, false)
	e := &exchangeWorld{simWorld: w, n: n, clock: &placementClock{}}
	e.clock.set(100, 0)
	for _, i := range on {
		p, err := newPlacementCounters(w.nodes[i].r, &PlacementOptions{Clock: e.clock.Now})
		if err != nil {
			t.Fatal(err)
		}
		e.x[i] = newPlacementExchange(p, n.carriers[i])
	}
	w.install()
	e.tick() // the counters see their authority at the start of bucket 100
	n.open(roleA, roleB)
	n.open(roleA, roleC)
	return e
}

func allRoles(t *testing.T, seed uint64) *exchangeWorld {
	return newExchangeWorld(t, seed, roleA, roleB, roleC)
}

// tick runs every exchange, A first, as often as a reporter must see a session
// READY, and waits for the acknowledgements.
func (e *exchangeWorld) tick() {
	for range placementSteady {
		for _, i := range []int{roleA, roleB, roleC} {
			if e.x[i] != nil {
				e.x[i].tick(e.t.Context())
			}
		}
		e.n.settle()
		for _, x := range e.x {
			if x != nil {
				x.acks.Wait()
			}
		}
		e.n.settle()
	}
}

// older makes A close the session on a summary, as software before W6 does.
func (e *exchangeWorld) older() {
	a := e.nodes[roleA].r
	e.n.carriers[roleA].placement = func(c record.NormalControl, _ []byte) { a.CloseSession(c.Header.Session) }
}

// refusedMinutes runs the buckets and opens every session again that A closed;
// it returns how many.
func (e *exchangeWorld) refusedMinutes(from, upTo uint64) (lost int) {
	a, c := e.nodes[roleA], e.nodes[roleC]
	for b := from; b <= upTo; b++ {
		e.at(b)
		if !a.r.readySession(c.launch).Valid() { // the sockets end at C too
			c.r.CloseSession(c.r.readySession(a.launch))
			lost++
			e.n.open(roleA, roleC)
			e.tick()
		}
	}
	return lost
}

// at moves the clock to the start of bucket b and ticks.
func (e *exchangeWorld) at(b uint64) {
	e.clock.set(b, 0)
	e.tick()
}

func (e *exchangeWorld) demand(role, n int) {
	for range n {
		e.x[role].counters.charge(new(placementOriginal), e.authority.Volumes[0].Volume)
	}
}

func (e *exchangeWorld) rounds() []placementRound {
	e.x[roleA].mu.Lock()
	defer e.x[roleA].mu.Unlock()
	return slices.Clone(e.x[roleA].rounds)
}

// round is A's closed round for window end last.
func (e *exchangeWorld) round(last uint64) count.Round {
	e.t.Helper()
	for _, r := range e.rounds() {
		if r.Last == last {
			return r.Round
		}
	}
	e.t.Fatalf("no closed round %d in %+v", last, e.rounds())
	return count.Round{}
}

func (e *exchangeWorld) requests(r count.Round, role int) uint64 {
	for _, c := range r.Counts {
		if c.Node == e.nodes[role].launch.Node {
			return c.Requests
		}
	}
	e.t.Fatalf("role %d has no count", role)
	return 0
}

func (e *exchangeWorld) cause(r count.Round, role int) count.Cause {
	return r.Causes[e.nodes[role].launch.Node]
}

// summaries are the kind-20 envelopes sent so far.
func (e *exchangeWorld) summaries() (out []sentWire) {
	e.n.mu.Lock()
	defer e.n.mu.Unlock()
	for _, w := range e.n.wires {
		if c, err := record.DecodeControl(w.frame.Body); err == nil {
			if _, ok := c.Payload.(record.PlacementSummary); ok {
				out = append(out, w)
			}
		}
	}
	return out
}

func (e *exchangeWorld) acknowledgements() (n int) {
	e.n.mu.Lock()
	defer e.n.mu.Unlock()
	for _, w := range e.n.wires {
		if c, err := record.DecodeControl(w.frame.Body); err == nil {
			if _, ok := c.Payload.(record.PlacementAck); ok {
				n++
			}
		}
	}
	return n
}

func (e *exchangeWorld) rejected() uint64 {
	e.x[roleA].mu.Lock()
	defer e.x[roleA].mu.Unlock()
	return e.x[roleA].rejected
}

// Each host sends one summary a minute on its session with A, A adds its own
// in process, and the round closes 90 s after it opened with every host's
// count. Incomplete windows stay incomplete.
func TestPlacementExchangeCollectsRounds(t *testing.T) {
	for seed := uint64(1); seed <= 3; seed++ {
		e := allRoles(t, seed)
		e.demand(roleA, 1)
		e.demand(roleB, 2)
		e.demand(roleC, 5)
		for b := uint64(101); b <= 108; b++ {
			e.at(b)
		}
		if got := len(e.summaries()); got != 2*8 { // B and C, windows 100 to 107
			t.Fatalf("%d summaries sent", got)
		}
		r := e.round(104)
		if !r.Complete || e.requests(r, roleA) != 1 || e.requests(r, roleB) != 2 || e.requests(r, roleC) != 5 || len(r.Counts) != 3 {
			t.Fatalf("round %+v", r)
		}
		if r := e.round(103); r.Complete || e.cause(r, roleC)&count.CauseFlagged == 0 {
			t.Fatalf("a window before the counters started: %+v", r)
		}
		if r := e.round(105); !r.Complete || e.requests(r, roleC) != 0 {
			t.Fatalf("round %+v", r)
		}
		if rs := e.rounds(); len(rs) > placementRoundsKept || rs[len(rs)-1].Last != 105 {
			t.Fatalf("kept %+v", rs)
		}
		for i, c := range e.n.carriers {
			if err := c.LastError(); err != nil || e.x[i].lastErr != nil {
				t.Fatalf("role %d: %v %v", i, err, e.x[i].lastErr)
			}
			if v := e.x[i].view(); v.Accepted != (i != roleA) {
				t.Fatalf("role %d: view %+v", i, v)
			}
		}
		if e.rejected() != 0 {
			t.Fatalf("%d summaries rejected", e.rejected())
		}
	}
}

// A repeated, reordered or late summary is rejected, changes no round and
// keeps its session.
func TestPlacementExchangeRepeatedReorderedLate(t *testing.T) {
	e := allRoles(t, 4)
	for b := uint64(101); b <= 106; b++ {
		e.demand(roleC, 1)
		e.at(b)
	}
	sent := e.summaries()
	again := func(w sentWire) {
		t.Helper()
		before := e.rejected()
		if err := e.n.carriers[w.to].Deliver(w.class, w.wire); err != nil {
			t.Fatal(err)
		}
		e.n.settle()
		if e.rejected() != before+1 {
			t.Fatalf("not rejected: %d", e.rejected())
		}
	}
	again(sent[len(sent)-1]) // a repeat in its own round
	again(sent[len(sent)-3]) // an older one in the round before
	again(sent[0])           // one whose round is long over
	e.at(107)
	e.at(108)
	if r := e.round(105); !r.Complete || e.requests(r, roleC) != 5 {
		t.Fatalf("round %+v", r)
	}
	// Late: B's and C's summaries of window 108 reach A after the deadline.
	e.clock.set(109, 0)
	e.x[roleA].tick(t.Context())
	links := e.n.links[e.n.b.sessions[[2]int{min(roleA, roleC), max(roleA, roleC)}]]
	for _, l := range links {
		l.mu.Lock()
		l.live = false
		l.mu.Unlock()
	}
	e.x[roleC].tick(t.Context())
	e.x[roleB].tick(t.Context())
	e.n.settle()
	e.clock.set(110, 31)
	before := e.rejected()
	for _, l := range links {
		if err := l.start(); err != nil {
			t.Fatal(err)
		}
	}
	e.n.settle()
	if e.rejected() != before+1 {
		t.Fatalf("the late summary was not rejected: %d", e.rejected()-before)
	}
	e.x[roleA].tick(t.Context())
	if r := e.round(108); r.Complete || e.cause(r, roleC) != count.CauseMissing || e.cause(r, roleB) != 0 {
		t.Fatalf("round %+v", r)
	}
	if err := e.n.carriers[roleA].LastError(); err != nil {
		t.Fatalf("a rejected summary closed its session: %v", err)
	}
}

// An idle normal session expires (30 s in the daemon) and is dialled again, so
// each summary meets a new session. Rounds stay complete and the reporters go
// on. An envelope of an ended session is not taken any more.
func TestPlacementExchangeOverExpiringSessions(t *testing.T) {
	e := allRoles(t, 5)
	for b := uint64(101); b <= 112; b++ {
		e.demand(roleC, 1)
		e.at(b)
		e.clock.set(b, 30)
		e.tick()
		e.n.open(roleA, roleC)
		e.n.open(roleA, roleB)
		e.tick()
		if b >= 107 {
			if r := e.round(b - 2); !r.Complete || e.requests(r, roleC) != 5 {
				t.Fatalf("round %+v", r)
			}
		}
	}
	sent := e.summaries()
	last := sent[len(sent)-1]
	if err := e.n.carriers[roleA].Deliver(last.class, last.wire); !errors.Is(err, ErrNotReady) {
		t.Fatalf("an envelope of the ended session: %v", err)
	}
	for _, i := range []int{roleB, roleC} {
		if v := e.x[i].view(); v.Refused || v.Refusals != 0 || v.SentWindow != 111 {
			t.Fatalf("view %+v", v)
		}
	}
}

// A session that expires right after a summary, minute after minute, is no
// refusal: A acknowledged it.
func TestPlacementExchangeExpiryRightAfterASummary(t *testing.T) {
	e := allRoles(t, 9)
	for b := uint64(101); b <= 106; b++ {
		e.at(b)
		e.n.open(roleA, roleC)
		e.tick()
	}
	if v := e.x[roleC].view(); v.Refused || v.SentWindow != 105 {
		t.Fatalf("view %+v", v)
	}
}

// receive refuses by itself whatever is not from the current authority,
// closure, launch and session, should the checks before it ever let it in.
func TestPlacementExchangeReceiveRefusesByItself(t *testing.T) {
	e := allRoles(t, 6)
	for b := uint64(101); b <= 105; b++ {
		e.at(b)
	}
	e.clock.set(106, 0)
	e.x[roleA].tick(t.Context())
	frame, _, err := e.x[roleC].counters.summary(e.n.b.sessions[[2]int{min(roleA, roleC), max(roleA, roleC)}])
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*record.ControlHeader){
		"authority": func(h *record.ControlHeader) { h.Authority[0]++ },
		"closure":   func(h *record.ControlHeader) { h.Closure = id(99) },
		"launch":    func(h *record.ControlHeader) { h.Sender.Incarnation = id(99) },
		"receiver":  func(h *record.ControlHeader) { h.Receiver.Incarnation = id(99) },
		"session":   func(h *record.ControlHeader) { h.Session = id(99) },
	} {
		s, err := count.DecodeSummary(frame)
		if err != nil {
			t.Fatal(err)
		}
		edit(&s.Header)
		bad, err := count.EncodeSummary(s)
		if err != nil {
			t.Fatal(err)
		}
		before := e.rejected()
		e.x[roleA].receive(bad)
		if e.rejected() != before+1 {
			t.Fatalf("another %s was taken", name)
		}
	}
	e.x[roleA].receive(frame)
	if got := e.x[roleA].collector.Received(105); !slices.Contains(got, e.nodes[roleC].launch.Node) {
		t.Fatalf("the unchanged summary was refused: %v", got)
	}
	e.x[roleC].receive(frame) // not the collector: ignored
	if e.x[roleC].collector != nil {
		t.Fatal("a reporter collects")
	}
}

// Every install, the same authority included, drops A's collector and its
// rounds. The first round after it is incomplete (its chains have no base).
func TestPlacementExchangeForgetsOnInstall(t *testing.T) {
	e := allRoles(t, 7)
	for b := uint64(101); b <= 107; b++ {
		e.at(b)
	}
	if r := e.round(104); !r.Complete {
		t.Fatalf("round %+v", r)
	}
	old := e.x[roleA].collector
	e.install()
	e.tick()
	if e.x[roleA].collector == old || len(e.rounds()) != 0 {
		t.Fatalf("kept over an install: %+v", e.rounds())
	}
	e.n.open(roleA, roleB)
	e.n.open(roleA, roleC)
	for b := uint64(108); b <= 111; b++ {
		e.at(b)
	}
	if r := e.round(107); r.Complete || e.cause(r, roleC) != count.CauseChainGap || r.Round != 2 {
		t.Fatalf("first round %+v", r)
	}
	if r := e.round(108); !r.Complete {
		t.Fatalf("second round %+v", r)
	}
	a := e.nodes[roleA].r
	a.mu.Lock() // what a failed Install leaves
	a.generation++
	a.authority = nil
	a.mu.Unlock()
	e.x[roleA].tick(t.Context())
	if e.x[roleA].collector != nil || len(e.rounds()) != 0 {
		t.Fatal("a collector without an authority")
	}
}

// An A of older software closes the session on a summary. After two the
// reporter stops, so the session is not lost every minute; then it tries one an
// hour. An A that acknowledges one ends that (a refusal can be a mistake: two
// sessions that ended for another reason).
func TestPlacementExchangeStopsForAPeerThatRefuses(t *testing.T) {
	e := allRoles(t, 8)
	take := e.n.carriers[roleA].placement
	e.older()
	if lost := e.refusedMinutes(101, 162); lost != placementRefusals {
		t.Fatalf("%d sessions lost in the first hour", lost)
	}
	if v := e.x[roleC].view(); !v.Refused || v.Accepted || v.Refusals != placementRefusals || v.SentWindow != 101 {
		t.Fatalf("view %+v", v)
	}
	if lost := e.refusedMinutes(163, 223); lost != 1 {
		t.Fatalf("%d sessions lost in the second hour", lost)
	}
	if v := e.x[roleC].view(); !v.Refused || v.SentWindow != 162 {
		t.Fatalf("view %+v", v)
	}
	e.n.carriers[roleA].placement = take
	if lost := e.refusedMinutes(224, 230); lost != 0 {
		t.Fatalf("%d sessions lost", lost)
	}
	if v := e.x[roleC].view(); v.Refused || !v.Accepted || v.Refusals != 0 || v.SentWindow != 229 {
		t.Fatalf("view after A took one: %+v", v)
	}
}

// What one install's A accepted says nothing about the next: it is asked
// again, and may refuse.
func TestPlacementExchangeAcceptanceEndsWithTheInstall(t *testing.T) {
	e := allRoles(t, 17)
	e.at(101)
	if v := e.x[roleC].view(); !v.Accepted {
		t.Fatalf("view %+v", v)
	}
	e.install()
	e.tick()
	if v := e.x[roleC].view(); v.Accepted {
		t.Fatalf("view after the install %+v", v)
	}
	e.older()
	e.n.open(roleA, roleB)
	e.n.open(roleA, roleC)
	if lost := e.refusedMinutes(102, 110); lost != placementRefusals {
		t.Fatalf("%d sessions lost", lost)
	}
}

// An acknowledgement counts only from A and only for the newest summary.
func TestPlacementExchangeAcknowledgementIsForTheSummary(t *testing.T) {
	e := newExchangeWorld(t, 18, roleC) // A never answers
	e.at(101)
	a, x := e.nodes[roleA].launch, e.x[roleC]
	x.acknowledged(e.nodes[roleB].launch, x.reporter.sent)
	x.acknowledged(a, record.Hash{1})
	if x.view().Accepted {
		t.Fatal("accepted")
	}
	x.acknowledged(a, x.reporter.sent)
	if !x.view().Accepted {
		t.Fatal("not accepted")
	}
}

// A clock that steps forward gives incomplete rounds, never low demand.
func TestPlacementExchangeForwardStep(t *testing.T) {
	e := allRoles(t, 10)
	for b := uint64(101); b <= 106; b++ {
		e.demand(roleC, 3)
		e.at(b)
	}
	e.clock.step(3 * time.Minute)
	e.tick()
	for b := uint64(110); b <= 118; b++ {
		e.at(b)
		for _, r := range e.rounds() {
			if r.Last >= 106 && r.Last < 114 && r.Complete {
				t.Fatalf("round %d is complete over the step", r.Last)
			}
		}
	}
	if r := e.round(115); !r.Complete {
		t.Fatalf("not complete again: %+v", r)
	}
	e.clock.step(time.Hour) // the collector drops the unfinished rounds
	e.tick()
	if v := e.x[roleA].view(); len(v.Open) != 1 || v.Open[0].Last != 177 {
		t.Fatalf("open %+v", v.Open)
	}
}

// Nothing is built or sent for a session that is not READY; the window waits
// for one that is.
func TestPlacementExchangeWaitsForReady(t *testing.T) {
	e := allRoles(t, 15)
	r := e.nodes[roleC].r
	ready := func(on bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, s := range r.sessions {
			s.ready = on
		}
	}
	ready(false)
	sent := len(e.summaries())
	e.at(101)
	if v := e.x[roleC].view(); v.SentWindow != 0 || v.LastError != "" || len(e.summaries()) != sent+1 { // B's
		t.Fatalf("view %+v, %d sent", v, len(e.summaries())-sent)
	}
	ready(true)
	for range placementSteady - 1 {
		e.x[roleC].tick(t.Context())
	}
	if v := e.x[roleC].view(); v.SentWindow != 0 {
		t.Fatal("sent on a session just seen READY")
	}
	e.x[roleC].tick(t.Context())
	if v := e.x[roleC].view(); v.SentWindow != 100 {
		t.Fatalf("view %+v", v)
	}
}

// A summary that could not be sent says nothing about A: sessions lost with
// it are no refusals. The error is shown.
func TestPlacementExchangeFailedSendIsNoRefusal(t *testing.T) {
	e := allRoles(t, 16)
	carrier := e.n.carriers[roleC]
	for b := uint64(101); b <= 104; b++ {
		carrier.mu.Lock()
		l := carrier.links[e.nodes[roleA].launch.Node]
		l.link = brokenLink{l.link}
		carrier.mu.Unlock()
		e.at(b)
		e.n.open(roleA, roleC)
		e.tick()
	}
	if v := e.x[roleC].view(); v.Refused || v.Refusals != 0 || !strings.Contains(v.LastError, "broken") {
		t.Fatalf("view %+v", v)
	}
}

type brokenLink struct{ Link }

func (brokenLink) Send(context.Context, transport.Class, []byte) error { return errors.New("broken") }

// view names what the operator needs, and never shows a missing count as 0.
func TestPlacementExchangeView(t *testing.T) {
	e := newExchangeWorld(t, 11, roleA, roleB) // C reports nothing
	for b := uint64(101); b <= 107; b++ {
		e.demand(roleB, 1)
		e.at(b)
	}
	v := e.x[roleA].view()
	if !v.Enabled || v.Role != "collector" || v.Closure != e.authority.Closure.String() || len(v.Open) != 2 || len(v.Open[1].Received) != 2 || v.Open[1].Last != 106 {
		t.Fatalf("A's view %+v", v)
	}
	r := v.Rounds[len(v.Rounds)-1]
	if r.Last != 104 || r.Complete || len(r.Hosts) != 3 {
		t.Fatalf("round %+v", r)
	}
	for _, h := range r.Hosts {
		missing := h.Node == e.nodes[roleC].launch.Node.String()
		if (h.Requests == nil) != missing || slices.Contains(h.Causes, "missing") != missing {
			t.Fatalf("host %+v", h)
		}
		if h.Node == e.nodes[roleB].launch.Node.String() && *h.Requests != 5 {
			t.Fatalf("B's count %d", *h.Requests)
		}
	}
	if v := e.x[roleB].view(); v.Role != "reporter" || !v.Accepted || v.SentWindow != 106 || len(v.Rounds) != 0 || v.Refused {
		t.Fatalf("B's view %+v", v)
	}
	if v := newPlacementExchange(e.x[roleB].counters, nil).view(); v.Role != "none" || v.Closure != "" {
		t.Fatalf("view before a tick %+v", v)
	}
}

// blockedLink holds every summary and acknowledgement until its context ends.
type blockedLink struct {
	Link
	entered chan struct{}
}

// block makes the link from one role to another a blockedLink.
func (e *exchangeWorld) block(from, to int) *blockedLink {
	c := e.n.carriers[from]
	c.mu.Lock()
	defer c.mu.Unlock()
	l := c.links[e.nodes[to].launch.Node]
	link := &blockedLink{Link: l.link, entered: make(chan struct{}, 8)}
	l.link = link
	return link
}

func (l *blockedLink) Send(ctx context.Context, class transport.Class, wire []byte) error {
	f, err := transport.DecodeNormalFrame(wire, transport.MaxMessage, runtimeCapability)
	if err != nil {
		return err
	}
	if c, err := record.DecodeControl(f.Body); err == nil {
		_, summary := c.Payload.(record.PlacementSummary)
		if _, ack := c.Payload.(record.PlacementAck); summary || ack {
			l.entered <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}
	}
	return l.Link.Send(ctx, class, wire)
}

// Close ends the loop also while a send hangs, and a hanging send holds no
// lock that a request or the operator's view needs.
func TestPlacementExchangeCloseDuringASend(t *testing.T) {
	e := allRoles(t, 12)
	link := e.block(roleB, roleA)
	e.clock.set(101, 0)
	e.x[roleB].start(time.Millisecond)
	select {
	case <-link.entered:
	case <-time.After(20 * time.Second):
		t.Fatal("nothing was sent")
	}
	e.demand(roleB, 1)
	e.x[roleB].view()
	closed := make(chan error, 1)
	go func() { closed <- e.x[roleB].Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Close waited for the send")
	}
	select {
	case <-e.x[roleB].done:
	default:
		t.Fatal("Close returned before the loop ended")
	}
	if err := e.x[roleB].Close(); err != nil {
		t.Fatal(err)
	}
	e.x[roleB].tick(t.Context()) // harmless after Close
}

// Start builds the exchange only for a node with the counters and a session
// carrier, runs exactly one goroutine for it, and Close ends it.
func TestPlacementExchangeNeedsKeyAndCarrier(t *testing.T) {
	for _, c := range []struct{ placement, carrier bool }{{false, true}, {true, true}, {true, false}} {
		cfg, _ := setup(t)
		cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: t.TempDir() + "/absent"}
		if c.placement {
			cfg.Replication.Placement = &PlacementOptions{}
		}
		if c.carrier {
			w := newSimWorld(t, 13)
			cfg.Replication.Roles = &RoleConfig{Committed: StoreBaseline{Store: roleStore(t, w.authority)}}
			cfg.Replication.Carrier = &CarrierOptions{}
		}
		n := &Node{}
		r, err := NewReplication(record.Launch{Node: id(2), Incarnation: id(20)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		n.repl = r
		if err := n.startPlacement(cfg.Replication.Placement); err != nil {
			t.Fatal(err)
		}
		if _, err := n.startCarrier(cfg.Replication); err != nil {
			t.Fatal(err)
		}
		before, services := settledGoroutines(), len(n.services)
		n.startPlacementExchange()
		on := c.placement && c.carrier
		if (n.exchange != nil) != on || (len(n.services) == services+1) != on {
			t.Fatalf("%+v: exchange %v", c, n.exchange)
		}
		want := before
		if on {
			want++
		}
		if got := settledGoroutines(); got != want {
			t.Fatalf("%+v: goroutines %d -> %d", c, before, got)
		}
		if _, err := n.AdminPlacement(t.Context()); (err == nil) != on {
			t.Fatalf("%+v: view %v", c, err)
		}
		for i := len(n.services) - 1; i >= 0; i-- {
			if err := n.services[i].Close(); err != nil {
				t.Fatal(err)
			}
		}
		if on {
			want -= 2 // the exchange and the carrier
		} else if c.carrier {
			want--
		}
		if got := settledGoroutines(); got != want {
			t.Fatalf("%+v: %d goroutines after close, want %d", c, got, want)
		}
	}
}

// A summary that reaches A before A's own timer opens the round that is due.
func TestPlacementExchangeSummaryBeforeTheTimer(t *testing.T) {
	e := allRoles(t, 14)
	for b := uint64(101); b <= 105; b++ {
		e.at(b)
	}
	e.clock.set(106, 0)
	e.x[roleC].tick(t.Context())
	e.n.settle()
	if got := e.x[roleA].view().Open; e.rejected() != 0 || got[len(got)-1].Last != 105 || len(got[len(got)-1].Received) != 2 {
		t.Fatalf("%d rejected, open %+v", e.rejected(), got)
	}
}

// Once A acknowledged a summary, later ones without an answer are lost
// messages, not a refusal.
func TestPlacementExchangeAcceptanceLasts(t *testing.T) {
	e := allRoles(t, 19)
	e.at(101)
	e.n.carriers[roleA].placement = nil // drops them, unanswered
	for b := uint64(102); b <= 110; b++ {
		e.at(b)
	}
	if v := e.x[roleC].view(); !v.Accepted || v.Refused || v.Refusals != 0 || v.SentWindow != 109 {
		t.Fatalf("view %+v", v)
	}
}

// A sends at most one acknowledgement per host at a time and none after Close,
// which ends a hanging one and waits for it. A reporter sends none.
func TestPlacementExchangeAcknowledgementsAreBounded(t *testing.T) {
	e := allRoles(t, 20)
	link := e.block(roleA, roleC)
	a, c := e.x[roleA], e.nodes[roleC].launch
	a.acknowledge(c, record.Hash{1})
	<-link.entered
	a.acknowledge(c, record.Hash{2})
	a.mu.Lock()
	sending := len(a.acking)
	a.mu.Unlock()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	left := len(a.acking)
	a.mu.Unlock()
	if sending != 1 || left != 0 || len(link.entered) != 0 {
		t.Fatalf("%d being sent, %d after Close, %d more sent", sending, left, len(link.entered))
	}
	a.acknowledge(c, record.Hash{3})
	a.acks.Wait()
	if v := a.view(); len(a.acking) != 0 || !strings.Contains(v.LastError, "canceled") {
		t.Fatalf("view %+v", v)
	}
	a.mu.Lock()
	a.lastErr = nil
	a.mu.Unlock()
	a.acknowledge(c, record.Hash{3})
	a.acks.Wait()
	if v := a.view(); v.LastError != "" {
		t.Fatalf("sent after Close: %+v", v)
	}
	before := e.acknowledgements()
	e.x[roleC].acknowledge(e.nodes[roleA].launch, record.Hash{4})
	e.x[roleC].acks.Wait()
	if v := e.x[roleC].view(); e.acknowledgements() != before || v.LastError != "" {
		t.Fatalf("a reporter acknowledged: %+v", v)
	}
}

// installingLink installs an authority again while a summary is being sent.
type installingLink struct {
	Link
	install func()
}

func (l installingLink) Send(context.Context, transport.Class, []byte) error {
	l.install()
	return nil
}

// A send that outlives its install leaves no trace in the next one.
func TestPlacementExchangeInstallDuringASend(t *testing.T) {
	e := allRoles(t, 21)
	e.at(101)
	x, c, sent := e.x[roleC], e.n.carriers[roleC], 0
	c.mu.Lock()
	l := c.links[e.nodes[roleA].launch.Node]
	l.link = installingLink{l.link, func() {
		sent++
		e.install()
		x.acknowledged(record.Launch{}, record.Hash{}) // follows the install
	}}
	c.mu.Unlock()
	e.clock.set(102, 0)
	x.tick(t.Context())
	if v := x.view(); sent != 1 || v.SentWindow != 0 || v.Accepted {
		t.Fatalf("%d sent, view %+v", sent, v)
	}
}

// slowLink takes a summary only at second 59 of its minute.
type slowLink struct {
	Link
	sent func()
}

func (l slowLink) Send(context.Context, transport.Class, []byte) error {
	l.sent()
	return nil
}

// A's time to answer starts when the send ended, not when the minute began: a
// summary that waited in the queue until second 59 is not judged a second later.
func TestPlacementExchangeAnswerTimeStartsAfterTheSend(t *testing.T) {
	e := newExchangeWorld(t, 22, roleC)
	x, c, sent := e.x[roleC], e.n.carriers[roleC], 0
	bucket := uint64(101)
	c.mu.Lock()
	l := c.links[e.nodes[roleA].launch.Node]
	l.link = slowLink{l.link, func() { sent++; e.clock.set(bucket, 59) }}
	c.mu.Unlock()
	base := x.view().Refusals
	e.clock.set(bucket, 0)
	e.tick()
	first := sent
	for _, step := range []struct {
		second, refusals, sent int
	}{{0, base, first}, {28, base, first}, {29, base + 1, first + 1}} {
		bucket = 102
		e.clock.set(bucket, int64(step.second))
		x.tick(t.Context())
		if v := x.view(); v.Refusals != step.refusals || sent != step.sent || first == 0 {
			t.Fatalf("second %d: %d sent (first %d), view %+v", step.second, sent, first, v)
		}
	}
}
