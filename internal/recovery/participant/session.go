package participant

// The takeover session at the node (T6 slice 6i-4, task ad5;
// docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "The session at the node"): asks come in, and each gets
// its answer or its refusal. In a daemon normalnode.ServeTakeovers has the sessions.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/secevent"
)

// Carrier is an open session that the asker dialled, such as a *transport.TakeoverSession. Every call returns
// once its ctx ends or the session is closed. Send may be called by several at once, and puts the session and
// its two launches into the header. What Receive gives has passed the codec.
type Carrier interface {
	Receive(context.Context) (record.NormalControl, error)
	Send(ctx context.Context, authority record.Hash, closure record.UUID, payload any) error
	Done() <-chan struct{}
	Close() error
}

// Ends are who speaks on a session: this launch and the one that opened it.
type Ends struct {
	Cluster, Session record.UUID
	Self, Peer       record.Launch
}

// ErrProtocol: the other end sent what no controller sends. The session is over, and nothing was done.
var ErrProtocol = errors.New("participant: not a message of a controller")

const (
	maxOpenAsks = 4 // of one session; a controller has one
	sayAgain    = time.Minute
	maxSaid     = 32 // refusals of one node in a minute; more are not logged
)

// Sessions serves the takeover sessions of one node.
type Sessions struct {
	door   *Door
	log    *slog.Logger
	events secevent.Hook
	tell   Teller // nil: this node says nothing of itself

	reports Reporter // nil: it makes no reports
	fences  Fencer   // nil: it keeps nothing for C3

	mu   sync.Mutex
	said map[record.UUID]*nodeSaid // by the node that asked, which the carrier has checked
}

// nodeSaid is what the log has of the refusals of one node. A launch is only what the node claims to be, so one
// that comes back under many names uses up its own lines and nobody else's (C83).
type nodeSaid struct {
	said    map[saying]time.Time
	leftOut int       // since the line that said so
	saidOut time.Time // of that line
}

type saying struct {
	incarnation record.UUID
	refusal     string
}

// NewSessions needs a door and a log. events hears of every ErrProtocol, and may be nil.
func NewSessions(door *Door, log *slog.Logger, events secevent.Hook) (*Sessions, error) {
	if door == nil || log == nil {
		return nil, fmt.Errorf("%w: sessions without a door or a log", ErrInvalid)
	}
	door.log.Store(log) // what fails behind an ask of this node itself is told there too
	return &Sessions{door: door, log: log, events: events, said: map[record.UUID]*nodeSaid{}}, nil
}

// Teller says what this node has for D1 and D5 of a takeover, to a node that the carrier has checked. It
// returns once its ctx ends, writes nothing, and fills By. Whether the asker may know it is up to him.
type Teller func(ctx context.Context, asker record.Launch) record.TakeoverFacts

// Tell gives the sessions what they answer a TakeoverQuestion with. Call it before Serve.
func (s *Sessions) Tell(t Teller) { s.tell = t }

// Fencer answers an ask of kind 56, whose sender the carrier has checked, and fills all but Ask and By. Whether the asker may
// have it is up to him. It returns once its ctx ends.
type Fencer func(ctx context.Context, h record.ControlHeader, ask record.FenceAsk) record.FenceSaid

// Fences gives the sessions what they answer a FenceAsk with. Call it before Serve.
func (s *Sessions) Fences(f Fencer) { s.fences = f }

// session is one that is served.
type session struct {
	*Sessions
	Ends
	carrier Carrier
	end     context.CancelCauseFunc

	mu   sync.Mutex
	open map[record.UUID]bool // the asks without a reply
	bad  error                // the first message that no controller sends
}

// over ends the session for err. The first cause ends it, but a bad message is told whatever came first (C82).
func (v *session) over(err error) {
	v.mu.Lock()
	if v.bad == nil && errors.Is(err, ErrProtocol) {
		v.bad = err
	}
	v.mu.Unlock()
	v.end(err)
}

// Serve answers the asks of c until the session or ctx ends, and closes it. It goes on reading while a step
// runs, so a second ask is told BUSY at once, and a step hears that its asker has gone. It returns as soon as
// no ask of it waits any more, which is soon also beside a disk that hangs (Door.Ask). The error is nil if the
// session ended by itself: the other end closed it, or the carrier did, which tells itself of what it refused.
// It is an ErrProtocol if a message was read that no controller sends, whatever else ended the session.
func (s *Sessions) Serve(ctx context.Context, e Ends, c Carrier) error {
	ctx, end := context.WithCancelCause(ctx)
	v := &session{Sessions: s, Ends: e, carrier: c, end: end, open: map[record.UUID]bool{}}
	var all sync.WaitGroup
	for ctx.Err() == nil {
		m, err := c.Receive(ctx)
		at := time.Now()
		if err == nil {
			err = v.begin(m)
		} else if _, bad := errors.AsType[*record.Error](err); bad {
			err = fmt.Errorf("%w: %w", ErrProtocol, err)
		} else {
			select {
			case <-c.Done():
				err = errGone
			default:
			}
		}
		if err != nil {
			v.over(err) // and so each ask on it
			break
		}
		all.Go(func() { v.answer(ctx, m, at) })
	}
	why := context.Cause(ctx)
	closed := c.Close()
	all.Wait()
	if errors.Is(why, errGone) {
		why, closed = nil, nil
	}
	if v.bad != nil { // nobody is left who writes it
		s.events.Emit(secevent.Event{Reason: secevent.TakeoverAskRefused, Cluster: e.Cluster, Peer: e.Peer.Node, PeerIncarnation: e.Peer.Incarnation})
		if !errors.Is(why, ErrProtocol) {
			why = errors.Join(v.bad, why)
		}
	}
	return errors.Join(why, closed)
}

var errGone = errors.New("participant: the session has ended")

// askedUnder is the ID of an ask or a question, and false for any other message.
func askedUnder(payload any) (record.UUID, bool) {
	switch p := payload.(type) {
	case record.StepAsk:
		return p.Ask, true
	case record.TakeoverQuestion:
		return p.Ask, true
	case record.ReportAsk:
		return p.Ask, true
	case record.FenceAsk:
		return p.Ask, true
	}
	return record.UUID{}, false
}

// begin counts an ask, or refuses a message that no controller sends. It looks at nothing but the message.
func (v *session) begin(m record.NormalControl) error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrProtocol, what) }
	id, ok := askedUnder(m.Payload)
	ask, step := m.Payload.(record.StepAsk)
	h := m.Header
	switch {
	case !ok:
		return bad("it asks nothing")
	case h.Sender != v.Peer || h.Receiver != v.Self || h.Session != v.Session:
		return bad("header of another launch or session")
	case h.Closure == record.UUID{}: // the Door takes that as nobody's word (Request.Closure)
		return bad("header without a closure")
	case step && (len(ask.Closes) == 0 || h.Authority != ask.Closes[0].Predecessor):
		return bad("header of another authority")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case v.open[id]:
		return bad("an ask that has no reply yet came again under its name")
	case len(v.open) == maxOpenAsks:
		return bad("too many asks without a reply")
	}
	v.open[id] = true
	return nil
}

// answer sends the reply to an ask that came at that time. What cannot be sent stays stored.
func (v *session) answer(ctx context.Context, m record.NormalControl, at time.Time) {
	id, _ := askedUnder(m.Payload)
	defer func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		delete(v.open, id)
	}()
	var reply any
	var err error
	switch ask := m.Payload.(type) {
	case record.StepAsk:
		reply, err = v.reply(ctx, m.Header, ask, at)
	case record.ReportAsk:
		reply = v.report(ctx, m.Header, ask)
	case record.FenceAsk:
		reply = v.fence(ctx, m.Header, ask, at)
	default:
		reply, err = v.facts(ctx, id, at)
	}
	if err != nil {
		v.over(err)
		return
	}
	ctx, stop := context.WithTimeout(ctx, v.door.limit)
	defer stop()
	if err := v.carrier.Send(ctx, m.Header.Authority, m.Header.Closure, reply); err != nil {
		v.over(fmt.Errorf("participant: a reply could not be sent: %w", err))
	}
}

// facts are what this node says of itself. A question has the time of an ask, as its asker waits as long.
func (v *session) facts(ctx context.Context, ask record.UUID, at time.Time) (any, error) {
	if v.tell == nil {
		return record.TakeoverFacts{Ask: ask, State: record.FactsNotSaid, By: v.Self, Detail: "this node has nothing that looks at it"}, nil
	}
	ctx, end := context.WithDeadline(ctx, at.Add(v.door.limit-v.door.last()))
	defer end()
	told := v.tell(ctx, v.Peer)
	if told.By != v.Self {
		return nil, fmt.Errorf("participant: launch %v looked for a session of %v", told.By, v.Self)
	}
	told.Ask = ask
	return told, nil
}

// fence passes by the door: no right is needed for it, nothing of a step is touched, and a node needs its peers for its join
// record before anybody asked for a takeover.
func (v *session) fence(ctx context.Context, h record.ControlHeader, ask record.FenceAsk, at time.Time) any {
	out := record.FenceSaid{State: record.FenceNotSaid, Detail: NoFence}
	if v.fences != nil {
		ctx, end := context.WithDeadline(ctx, at.Add(v.door.limit-v.door.last()))
		defer end()
		out = v.fences(ctx, h, ask)
	}
	out.Ask, out.By = ask.Ask, v.Self
	return out
}

// NoFence is what a node says that runs without what C3 needs.
const NoFence = "this node runs without the settings of the fence broker"

// reply asks the door. The asker is the sender in the header. Its time counts from at.
func (v *session) reply(ctx context.Context, h record.ControlHeader, ask record.StepAsk, at time.Time) (any, error) {
	r := Request{Cluster: v.Cluster, Key: transition.Key{Attempt: ask.Attempt, Code: ask.Step, Instance: ask.To.Node},
		To: ask.To, Trigger: transition.Trigger(ask.Trigger), Closure: h.Closure}
	for _, c := range ask.Closes {
		r.Closes = append(r.Closes, Close{Predecessor: c.Predecessor, Promise: c.Promise})
	}
	ctx, end := context.WithDeadline(ctx, at.Add(v.door.limit-v.door.last()))
	defer end()
	resp, err := v.door.Ask(ctx, h.Sender, r)
	if err == nil && resp.By != v.Self {
		return nil, fmt.Errorf("participant: launch %v answers on a session of %v", resp.By, v.Self)
	}
	if err == nil {
		return record.StepAnswer{Ask: ask.Ask, Answer: resp.Answer}, nil
	}
	return v.refusal(h, ask, err)
}

func (s *Sessions) refusal(h record.ControlHeader, ask record.StepAsk, err error) (any, error) {
	told, ok := Refused{Err: err}.Reply(ask)
	if !ok {
		return nil, fmt.Errorf("%w: %w", ErrProtocol, err)
	}
	s.say(h.Sender, ask, told, err)
	return told, nil
}

// say logs a refusal by its full name, which only the controller is told. The same one of the same asker comes
// once a minute at most, and of one node no more than maxSaid in a minute. That some were left out is said, once
// a minute too, and at the first one: so the number is what was left out so far, and the line says so. What
// comes behind it is told only with a later refusal of that node (C86): nobody waits here to tell the rest.
func (s *Sessions) say(asker record.Launch, ask record.StepAsk, told record.StepRefusal, err error) {
	full, _ := Refused{Err: err}.Named(ask)
	says, leftOut := s.saysNow(asker, full.Name(), time.Now())
	if says {
		s.log.Warn("takeover: an ask is refused", "asker", asker.Node, "incarnation", asker.Incarnation, "attempt", ask.Attempt, "step", ask.Step,
			"refusal", full.Name(), "told", told.Name(), "cause", record.StepDetail(err))
	}
	if leftOut > 0 {
		s.log.Warn("takeover: refusals are left out of the log, as this node had too many in a minute; there may be more than this number, and they are told only if it is refused again after a minute",
			"asker", asker.Node, "left out so far", leftOut)
	}
}

// saysNow tells whether a refusal gets its line, and how many were left out if it is time to say that.
func (s *Sessions) saysNow(asker record.Launch, refusal string, now time.Time) (says bool, leftOut int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.said[asker.Node]
	if n == nil {
		n = &nodeSaid{said: map[saying]time.Time{}}
		s.said[asker.Node] = n
	}
	for k, at := range n.said {
		if now.Sub(at) >= sayAgain {
			delete(n.said, k)
		}
	}
	what := saying{asker.Incarnation, refusal}
	if _, again := n.said[what]; again {
		return false, 0
	}
	if says = len(n.said) < maxSaid; says {
		n.said[what] = now
	} else {
		n.leftOut++
	}
	if n.leftOut > 0 && (n.saidOut.IsZero() || now.Sub(n.saidOut) >= sayAgain) {
		leftOut, n.leftOut, n.saidOut = n.leftOut, 0, now
	}
	return says, leftOut
}
