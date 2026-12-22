package normalnode

// Placement summary exchange (task q15, W6;
// docs/spec/Preferred-owner-W6-wiring.md). On a node with the placement
// counters and a SessionCarrier, one loop sends this node's summary to the
// installed sequencer A once a minute, on their READY session; on A it opens
// a collection round per minute, adds A's own summary in process and closes
// the round 90 s later. Rounds are kept for the operator only, each with what
// the policy makes of it (placement_policy.go): nothing acts on one. A summary that is lost, refused or late makes its
// round INCOMPLETE and nothing else.

import (
	"context"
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
	placementTick        = time.Second     // how often the loop looks at the clock
	placementSendTimeout = 5 * time.Second // the collector's clock tolerance: later is useless
	placementRoundsKept  = 3               // closed rounds the operator sees
	// A peer that refuses summaries (its key is off, or it is older) closes
	// the session at once. After placementRefusals sessions that ended within
	// placementAccepted of a summary, and none that lasted longer, the
	// reporter stops for that launch. One that lasted settles it for good:
	// later losses are idle sessions that expired (every 30 s).
	placementAccepted = 5 * time.Second
	placementRefusals = 2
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
	cancel    context.CancelFunc
	done      chan struct{}

	mu      sync.Mutex
	bound   placementBinding // zero without an admitting authority
	lastErr error            // of the reporter or of a rejected summary

	// Reporter, for bound.sequencer.
	seen       fsapi.UUID // the READY session of the tick before
	tried      uint64     // newest window a summary was built for
	sentWindow uint64     // newest window handed to the session
	sentOn     fsapi.UUID // the session it went out on, until that is judged
	sentAt     time.Duration
	accepted   bool // a session outlived a summary: A's launch takes them
	refusals   int  // sessions that ended right after a summary, before accepted
	refused    bool // placementRefusals reached: nothing more is sent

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

func newPlacementExchange(p *placementCounters, carrier *SessionCarrier) *placementExchange {
	x := &placementExchange{counters: p, carrier: carrier}
	if carrier != nil {
		p.repl.auth.AdmitPlacementSummaries()
		carrier.placement = x.receive
	}
	return x
}

// startPlacementExchange starts the exchange of a node that has counters and
// a carrier. It is the last service, so it stops first.
func (n *Node) startPlacementExchange() {
	if n.placement == nil || n.carrier == nil {
		return
	}
	n.exchange = newPlacementExchange(n.placement, n.carrier)
	n.exchange.start(placementTick)
	n.services = append(n.services, n.exchange)
}

func (x *placementExchange) start(every time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	x.lifecycle.Lock()
	x.cancel, x.done = cancel, done
	x.lifecycle.Unlock()
	go func() {
		defer close(done)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				x.tick(ctx)
			}
		}
	}()
}

// Close stops the loop and waits for it; a send in progress is canceled.
func (x *placementExchange) Close() error {
	x.lifecycle.Lock()
	defer x.lifecycle.Unlock()
	if x.cancel != nil {
		x.cancel()
		<-x.done
	}
	return nil
}

// tick does what is due now.
func (x *placementExchange) tick(ctx context.Context) {
	bucket, behind := x.counters.observe()
	x.mu.Lock()
	x.followLocked()
	if x.collector != nil {
		x.collectLocked(bucket)
	}
	to := x.bound.sequencer
	frame := x.reportLocked(bucket, behind)
	x.mu.Unlock()
	if frame == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, placementSendTimeout)
	defer cancel()
	if err := x.carrier.sendControl(ctx, to, frame, transport.Live); err != nil {
		x.mu.Lock()
		x.lastErr, x.sentOn = err, fsapi.UUID{} // not sent: says nothing about A
		x.mu.Unlock()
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
		x.seen, x.sentOn, x.tried, x.sentWindow, x.refusals, x.refused, x.accepted = fsapi.UUID{}, fsapi.UUID{}, 0, 0, 0, false, false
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
// per window, on a session that was READY one tick ago already, so A has
// taken the READY that came before it on another connection.
func (x *placementExchange) reportLocked(bucket uint64, behind bool) []byte {
	b, r := x.bound, x.counters.repl
	if b.generation == 0 || b.sequencer == r.local || x.carrier == nil {
		return nil
	}
	session := r.readySession(b.sequencer)
	_, mono := x.now()
	if x.sentOn.Valid() && (session != x.sentOn || mono-x.sentAt >= placementAccepted) {
		if session == x.sentOn {
			x.accepted = true
		} else if !x.accepted {
			x.refusals++
			x.refused = x.refusals >= placementRefusals
		}
		x.sentOn = fsapi.UUID{}
	}
	seen := x.seen
	x.seen = session
	last := bucket - 1
	if x.refused || behind || !session.Valid() || session != seen || last <= x.tried {
		return nil
	}
	x.tried = last
	frame, _, err := x.counters.summary(session)
	if err != nil {
		x.lastErr = err
		return nil
	}
	x.sentWindow, x.sentOn, x.sentAt = last, session, mono
	return frame
}
