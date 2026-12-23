package normalnode

// Placement summary exchange (task q15, W6;
// docs/spec/Preferred-owner-W6-wiring.md). On a node with the placement
// counters and a SessionCarrier, one loop sends this node's summary to the
// installed sequencer A once a minute, on their READY session, and A
// acknowledges each; on A the loop opens a collection round per minute, adds
// A's own summary in process and closes the round 90 s later. Rounds are kept
// for the operator only, each with what the policy makes of it
// (placement_policy.go): nothing acts on one. A summary that is lost, refused
// or late makes its
// round INCOMPLETE and nothing else.

import (
	"context"
	"crypto/sha256"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/count"
	"git.buetow.org/homelabfs/internal/placement/policy"
	"git.buetow.org/homelabfs/internal/transport"
)

const (
	placementTick       = time.Second // how often the loop looks at the clock
	placementRoundsKept = 3           // closed rounds the operator sees
	// A reporter sends on a session only after it saw it READY on so many
	// ticks. A handles this node's READY, which came before the summary on
	// another connection, on its own worker; until then it closes the session
	// on a summary.
	placementSteady = 4
	// An A of older software closes the session on a summary; one with the key
	// off drops it. Only A's acknowledgement tells that it takes summaries,
	// for as long as the install lasts: A's launch is part of it. After
	// placementRefusals summaries without one the reporter stops, and then
	// tries a single one every placementRetry. A has placementAnswer from the
	// end of the send; the next summary waits for that.
	placementAnswer   = 30 * time.Second
	placementRefusals = 2
	placementRetry    = time.Hour
)

// placementRound is one closed round; decision is nil when the policy could
// not evaluate it.
type placementRound struct {
	count.Round
	decision *placementDecision
}

// placementExchange is one lifetime's reporter and, on A, collector. Its lock
// is taken before the counters' and Replication's, and never held over a send.
type placementExchange struct {
	counters *placementCounters
	carrier  *SessionCarrier

	lifecycle sync.Mutex
	ctx       context.Context // of every send; ends only in Close
	cancel    context.CancelFunc
	done      chan struct{}  // the loop's end; nil without a loop
	acks      sync.WaitGroup // acknowledgements being sent

	mu      sync.Mutex
	bound   placementBinding // zero without an admitting authority
	lastErr error            // of the reporter or of a rejected summary

	reporter placementReporter // for bound.sequencer
	closed   bool
	acking   map[record.UUID]bool // hosts with an acknowledgement being sent

	// Collector, on A only.
	collector *count.Collector
	opened    uint64   // newest round's window
	open      []uint64 // unfinished rounds' windows, oldest first
	rounds    []placementRound
	rejected  uint64
	activated time.Duration // when this lifetime first saw the install
	state     policy.State
	prove     func(record.UUID, *policy.Eligibility) // shows further facts about a host; nil shows none
}

// placementReporter is what a reporter knows about one install's A.
type placementReporter struct {
	seen       fsapi.UUID  // the READY session of the tick before
	steady     int         // ticks in a row that saw it
	tried      uint64      // newest window a summary was built for
	sentWindow uint64      // newest window written to a session
	sent       record.Hash // newest summary built
	pending    bool        // sent is out and not acknowledged
	sentAt     time.Duration
	accepted   bool // A acknowledged a summary
	refusals   int  // summaries without an acknowledgement, before accepted
	refused    bool // placementRefusals reached: one try every placementRetry
	retryAt    time.Duration
}

func newPlacementExchange(p *placementCounters, carrier *SessionCarrier) *placementExchange {
	x := &placementExchange{counters: p, carrier: carrier, acking: map[record.UUID]bool{}}
	x.ctx, x.cancel = context.WithCancel(context.Background())
	if carrier != nil {
		p.repl.auth.AdmitPlacementSummaries()
		carrier.placement = x.take
	}
	return x
}

// startPlacementExchange starts the exchange of a node that has counters and
// a carrier. On Node.Close the endpoint and any service attached later (the
// snapshot service) stop before it, and the carrier after it.
func (n *Node) startPlacementExchange() {
	if n.placement == nil || n.carrier == nil {
		return
	}
	n.exchange = newPlacementExchange(n.placement, n.carrier)
	n.exchange.start(placementTick)
	n.services = append(n.services, n.exchange)
}

func (x *placementExchange) start(every time.Duration) {
	done := make(chan struct{})
	x.lifecycle.Lock()
	x.done = done
	x.lifecycle.Unlock()
	go func() {
		defer close(done)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-x.ctx.Done():
				return
			case <-t.C:
				x.tick(x.ctx)
			}
		}
	}()
}

// Close stops the loop and the acknowledgements and waits for them. A send in
// progress is canceled, which ends its session; nothing else cancels one.
func (x *placementExchange) Close() error {
	x.lifecycle.Lock()
	defer x.lifecycle.Unlock()
	x.mu.Lock()
	x.closed = true
	x.mu.Unlock()
	x.cancel()
	if x.done != nil {
		<-x.done
	}
	x.acks.Wait()
	return nil
}

// tick does what is due now. A summary waits in the session's send queue for as
// long as the transport lets any message wait (its write timeout): a context
// that ends while a frame is queued closes the session with all that is queued
// on it. Only a reporter sends here, so a wait delays nothing but its own next
// summary.
func (x *placementExchange) tick(ctx context.Context) {
	bucket, behind := x.counters.observe()
	x.mu.Lock()
	x.followLocked()
	if x.collector != nil {
		x.collectLocked(bucket)
	}
	to, generation := x.bound.sequencer, x.bound.generation
	frame := x.reportLocked(bucket, behind)
	window := x.reporter.tried
	x.mu.Unlock()
	if frame == nil {
		return
	}
	err := x.carrier.sendControl(ctx, to, frame, transport.Live)
	x.mu.Lock()
	defer x.mu.Unlock()
	switch {
	case x.bound.generation != generation: // another install meanwhile
	case err != nil:
		x.lastErr, x.reporter.pending = err, false // not sent: says nothing about A
	default:
		_, mono := x.now()
		x.reporter.sentWindow, x.reporter.sentAt = window, mono
	}
}

// take gets each PlacementSummary and PlacementAck that the carrier took from
// its current session and the Authorizer admitted.
func (x *placementExchange) take(c record.NormalControl, frame []byte) {
	if ack, ok := c.Payload.(record.PlacementAck); ok {
		x.acknowledged(c.Header.Sender, ack.Summary)
		return
	}
	x.receive(frame)
	x.acknowledge(c.Header.Sender, sha256.Sum256(frame))
}

// acknowledge tells to that A takes summaries, whatever became of this one. It
// sends outside the carrier's worker, at most one per host at a time; one that
// is left out costs nothing, since the next summary is acknowledged too.
func (x *placementExchange) acknowledge(to record.Launch, summary record.Hash) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.closed || x.collector == nil || x.acking[to.Node] {
		return
	}
	x.acking[to.Node] = true
	x.acks.Add(1)
	go func() {
		defer x.acks.Done()
		err := x.carrier.controlTo(x.ctx, to, record.PlacementAck{Summary: summary})
		x.mu.Lock()
		defer x.mu.Unlock()
		delete(x.acking, to.Node)
		if err != nil {
			x.lastErr = err
		}
	}()
}

// acknowledged notes A's answer to the newest summary of this install.
func (x *placementExchange) acknowledged(from record.Launch, summary record.Hash) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.followLocked()
	s := &x.reporter
	if from == x.bound.sequencer && s.tried != 0 && summary == s.sent {
		s.pending, s.accepted, s.refusals, s.refused = false, true, 0, false
	}
}

// followLocked follows the installed authority. Every install, the same
// authority included, starts from nothing: no collector state, round or
// reporter state is carried over. On A it also names each host's current
// launch and READY session to the collector.
func (x *placementExchange) followLocked() {
	r := x.counters.repl
	b, ok := r.placementBinding(x.bound)
	if !ok || b.generation != x.bound.generation {
		x.bound, x.lastErr = b, nil
		x.reporter = placementReporter{}
		x.collector, x.opened, x.open, x.rounds, x.rejected = nil, 0, nil, nil, 0
		x.state = policy.State{}
		_, x.activated = x.now()
	}
	if !ok || b.sequencer != r.local {
		return
	}
	if x.collector == nil {
		hosts := make([]record.Launch, len(b.hosts))
		for i, node := range b.hosts {
			hosts[i] = r.expectedLaunch(node)
		}
		c, err := count.NewCollector(r.local, b.hash, b.closure, b.members, hosts)
		if err != nil {
			x.lastErr = err
			return
		}
		x.collector = c
	}
	for _, node := range b.hosts {
		if node == r.local.Node {
			continue
		}
		l := r.expectedLaunch(node)
		_ = x.collector.SetHost(l, r.readySession(l)) // every host is in S
	}
}

// expectedLaunch is node's current launch; without one, its incarnation is
// zero, which no summary carries.
func (r *Replication) expectedLaunch(node fsapi.UUID) record.Launch {
	if l, ok := r.auth.Expected(node); ok {
		return l
	}
	return record.Launch{Node: node}
}

// readySession returns the READY session with the exact launch peer, or zero.
func (r *Replication) readySession(peer record.Launch) fsapi.UUID {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, s := range r.sessions {
		if s.peer == peer && s.ready {
			return id
		}
	}
	return fsapi.UUID{}
}

// now reads the counters' clock.
func (x *placementExchange) now() (record.Time, time.Duration) {
	t, mono := x.counters.clock()
	return record.Time{Seconds: t.Unix(), Nanoseconds: uint32(t.Nanosecond())}, mono
}

// collectLocked closes the rounds whose deadline passed, opens the round of
// the last whole minute and offers A's own summary to it. A minute the loop
// or the clock skipped gets no round.
func (x *placementExchange) collectLocked(bucket uint64) {
	wall, mono := x.now()
	x.open = slices.DeleteFunc(x.open, func(last uint64) bool {
		r, err := x.collector.Close(last, mono)
		if err != nil {
			return last+count.LiveBuckets <= x.opened // the collector dropped it
		}
		x.rounds = append(x.rounds, placementRound{r, x.decideLocked(r, mono)})
		return true
	})
	x.rounds = x.rounds[max(0, len(x.rounds)-placementRoundsKept):]
	last := bucket - 1
	if last <= x.opened || x.collector.Open(last, wall, mono) != nil {
		return // Open also refuses while the wall clock is behind the bucket
	}
	x.opened, x.open = last, append(x.open, last)
	frame, _, err := x.counters.summary(fsapi.UUID{})
	if err == nil {
		_, err = x.collector.Offer(frame, wall, mono)
	}
	if err != nil {
		x.lastErr = err
	}
}

// receive offers one summary that the carrier took from its current session
// and the Authorizer admitted, after what was due on A before it. The
// collector checks its authority, closure, launches, session, serial and round
// again; a rejected summary only counts as rejected.
func (x *placementExchange) receive(frame []byte) {
	bucket, _ := x.counters.observe()
	x.mu.Lock()
	defer x.mu.Unlock()
	x.followLocked()
	if x.collector == nil {
		return
	}
	x.collectLocked(bucket)
	wall, mono := x.now()
	if _, err := x.collector.Offer(frame, wall, mono); err != nil {
		x.rejected++
		x.lastErr = err
	}
}

// reportLocked returns the summary to send to A now, or nil. It builds one
// per window.
func (x *placementExchange) reportLocked(bucket uint64, behind bool) []byte {
	b, r, s := x.bound, x.counters.repl, &x.reporter
	if b.generation == 0 || b.sequencer == r.local || x.carrier == nil {
		return nil
	}
	session := r.readySession(b.sequencer)
	if session != s.seen {
		s.seen, s.steady = session, 0
	}
	s.steady++
	last := bucket - 1
	if last <= s.tried {
		return nil
	}
	_, mono := x.now()
	if s.pending && !s.accepted {
		if mono-s.sentAt < placementAnswer {
			return nil
		}
		s.pending = false
		s.refusals++
		if s.refusals >= placementRefusals {
			s.refused, s.retryAt = true, mono+placementRetry
		}
	}
	if s.refused && mono < s.retryAt || behind || !session.Valid() || s.steady < placementSteady {
		return nil
	}
	s.tried = last
	frame, _, err := x.counters.summary(session)
	if err != nil {
		x.lastErr = err
		return nil
	}
	s.sent, s.pending = sha256.Sum256(frame), true
	return frame
}
