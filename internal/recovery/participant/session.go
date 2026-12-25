package participant

// The takeover session at the node (T6 slice 6i-4, task ad5;
// docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "The session at the node"): asks come in, and each gets
// its answer or its refusal. No daemon has a carrier for it before 6j; only tests do.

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
	maxSaid     = 256 // refusals of the last minute; more are not logged
)

// Sessions serves the takeover sessions of one node.
type Sessions struct {
	door   *Door
	log    *slog.Logger
	events secevent.Hook

	mu   sync.Mutex
	said map[saying]time.Time
}

type saying struct {
	asker   record.Launch
	refusal string
}

// NewSessions needs a door and a log. events hears of every ErrProtocol, and may be nil.
func NewSessions(door *Door, log *slog.Logger, events secevent.Hook) (*Sessions, error) {
	if door == nil || log == nil {
		return nil, fmt.Errorf("%w: sessions without a door or a log", ErrInvalid)
	}
	return &Sessions{door: door, log: log, events: events, said: map[saying]time.Time{}}, nil
}

// session is one that is served.
type session struct {
	*Sessions
	Ends
	carrier Carrier
	end     context.CancelCauseFunc

	mu   sync.Mutex
	open map[record.UUID]bool // the asks without a reply
}

// Serve answers the asks of c until the session or ctx ends, and closes it. It goes on reading while a step
// runs, so a second ask is told BUSY at once, and a step hears that its asker has gone. It returns as soon as
// no ask of it waits any more, which is soon also beside a disk that hangs (Door.Ask). The error is nil if the
// other end closed the session.
func (s *Sessions) Serve(ctx context.Context, e Ends, c Carrier) error {
	ctx, end := context.WithCancelCause(ctx)
	v := &session{Sessions: s, Ends: e, carrier: c, end: end, open: map[record.UUID]bool{}}
	var all sync.WaitGroup
	all.Go(func() {
		select {
		case <-c.Done():
			end(errGone)
		case <-ctx.Done():
		}
	})
	for ctx.Err() == nil {
		m, err := c.Receive(ctx)
		at := time.Now()
		if err == nil {
			err = v.begin(m)
		} else if _, bad := errors.AsType[*record.Error](err); bad {
			err = fmt.Errorf("%w: %w", ErrProtocol, err)
		}
		if err != nil {
			select {
			case <-c.Done(): // Receive may say so first
				err = errGone
			default:
			}
			end(err)
			break
		}
		all.Go(func() { v.answer(ctx, m, at) })
	}
	why := context.Cause(ctx)
	closed := c.Close()
	all.Wait()
	switch {
	case errors.Is(why, errGone):
		return nil
	case errors.Is(why, ErrProtocol):
		s.events.Emit(secevent.Event{Reason: secevent.TakeoverAskRefused, Cluster: e.Cluster, Peer: e.Peer.Node, PeerIncarnation: e.Peer.Incarnation})
	}
	return errors.Join(why, closed)
}

var errGone = errors.New("participant: the session has ended")

// begin counts an ask, or refuses a message that no controller sends. It looks at nothing but the message.
func (v *session) begin(m record.NormalControl) error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrProtocol, what) }
	ask, ok := m.Payload.(record.StepAsk)
	h := m.Header
	switch {
	case !ok:
		return bad("it asks nothing")
	case h.Sender != v.Peer || h.Receiver != v.Self || h.Session != v.Session:
		return bad("header of another launch or session")
	case h.Closure == record.UUID{}: // the Door takes that as nobody's word (Request.Closure)
		return bad("header without a closure")
	case len(ask.Closes) == 0 || h.Authority != ask.Closes[0].Predecessor:
		return bad("header of another authority")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case v.open[ask.Ask]:
		return bad("an ask that has no reply yet came again under its name")
	case len(v.open) == maxOpenAsks:
		return bad("too many asks without a reply")
	}
	v.open[ask.Ask] = true
	return nil
}

// answer sends the reply to an ask that came at that time. What cannot be sent stays stored.
func (v *session) answer(ctx context.Context, m record.NormalControl, at time.Time) {
	ask := m.Payload.(record.StepAsk)
	defer func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		delete(v.open, ask.Ask)
	}()
	reply, err := v.reply(ctx, m.Header, ask, at)
	if err != nil {
		v.end(err)
		return
	}
	if ctx.Err() != nil {
		return // nobody is there any more
	}
	ctx, stop := context.WithTimeout(ctx, v.door.limit)
	defer stop()
	if err := v.carrier.Send(ctx, m.Header.Authority, m.Header.Closure, reply); err != nil {
		v.end(fmt.Errorf("participant: a reply could not be sent: %w", err))
	}
}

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
// once a minute at most.
func (s *Sessions) say(asker record.Launch, ask record.StepAsk, told record.StepRefusal, err error) {
	full, _ := Refused{Err: err}.Named(ask)
	now, what := time.Now(), saying{asker, full.Name()}
	s.mu.Lock()
	for k, at := range s.said {
		if now.Sub(at) >= sayAgain {
			delete(s.said, k)
		}
	}
	_, again := s.said[what]
	if again = again || len(s.said) >= maxSaid; !again {
		s.said[what] = now
	}
	s.mu.Unlock()
	if !again {
		s.log.Warn("takeover: an ask is refused", "asker", asker.Node, "incarnation", asker.Incarnation, "attempt", ask.Attempt, "step", ask.Step,
			"refusal", what.refusal, "told", told.Name(), "cause", record.StepDetail(err))
	}
}
