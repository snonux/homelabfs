package normalnode

import (
	"context"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// A client submission can itself need several messages in both directions
// on this session. The carrier worker only queues the decoded step. C's
// worker can wait for publication without preventing those messages.
type labRoute struct {
	c    *Client
	work chan labMessage
	mu   sync.Mutex
	wait *labWait
	// words is, for each peer, the newest session on which it asked for something.
	words map[record.UUID]record.UUID
	// asked counts the REQUESTs that came from each peer. One is counted before it can have an effect (began).
	asked map[record.UUID]uint64
}

type labMessage struct {
	link *carrierLink
	body any
}

type labWait struct {
	link *carrierLink
	id   record.UUID
	done chan any
}

func (c *Client) startLab() {
	r := &labRoute{c: c, work: make(chan labMessage, 1), words: map[record.UUID]record.UUID{}, asked: map[record.UUID]uint64{}}
	c.carrier.lab = r
	c.repl.OnSessionClose(r.ended)
	c.done.Go(r.serve)
}

// The profile is fixed before the first session, on all three peers.
func (s *SessionCarrier) capability() transport.NormalCapability {
	cap := runtimeCapability
	if s.lab != nil {
		cap.Features = transport.FrontendFeatures
		if s.repl.roles != nil && s.repl.roles.cfg.runs != nil {
			cap.Features = transport.OrderFrontendFeatures
		}
	}
	return cap
}

func (r *labRoute) receive(link *carrierLink, frame transport.Frame) error {
	if r == nil {
		return ErrNotReady
	}
	m, err := transport.DecodeFrontendFrame(frame)
	if err != nil {
		return err
	}
	a, _, err := r.c.repl.clientAuthority()
	if err != nil {
		return err
	}
	if a.Sequencer == r.c.repl.local {
		r.mu.Lock()
		defer r.mu.Unlock()
		if w := r.wait; w != nil && w.id == frame.Correlation && w.link == link {
			r.wait = nil
			w.done <- m
			return nil
		}
		return ErrNotReady
	}
	select {
	case r.work <- labMessage{link, m}:
		return nil
	default:
		return fsapi.Busy
	}
}

// heard notes a request on link. The peer sends one only when the
// session is READY at its end too, and before that it refuses a record of A's,
// which would cost the session. B asks too, and its word is none of C's.
func (r *labRoute) heard(link carrierLink, change bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.words[link.peer.Node] = link.header.Session
	if change {
		r.asked[link.peer.Node]++
	}
}

// began is how many changes the peer of link has asked for. If it is the same before a call was passed on and after that session has
// ended, the call had no effect and never will: no REQUEST of an ended session is taken, and no other session begins its change
// (clientCall.only).
func (r *labRoute) began(link *carrierLink) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.asked[link.peer.Node]
}

// listens reports whether C is known to take records on link.
func (r *labRoute) listens(link *carrierLink) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.words[link.peer.Node] == link.header.Session
}

func (r *labRoute) ended(id record.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w := r.wait; w != nil && w.link.header.Session == id {
		r.wait = nil
		w.done <- nil
	}
}

// exchange registers before send. A cancellation or disconnect loses
// the result, never authorizes another dispatch, and never retries.
func (r *labRoute) exchange(ctx context.Context, link *carrierLink, id record.UUID, m any) (any, error) {
	w := &labWait{link, id, make(chan any, 1)}
	r.mu.Lock()
	if r.wait != nil {
		r.mu.Unlock()
		return nil, fsapi.Busy
	}
	r.wait = w
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		if r.wait == w {
			r.wait = nil
		}
		r.mu.Unlock()
	}()
	if err := r.send(ctx, link, id, m); err != nil {
		return nil, err
	}
	select {
	case raw := <-w.done:
		if raw != nil && r.live(link) {
			return raw, nil
		}
	case <-ctx.Done():
	case <-r.c.ctx.Done():
	}
	return nil, fsapi.IO
}

func (r *labRoute) live(link *carrierLink) bool {
	return r.c.ctx.Err() == nil && r.c.carrier.current(link) &&
		r.c.repl.Admit(reversed(link.header)) == nil && r.c.repl.auth.Ready(link.header.Session)
}

func (r *labRoute) send(ctx context.Context, link *carrierLink, id record.UUID, m any) error {
	if !r.live(link) {
		return ErrNotReady
	}
	raw, err := transport.EncodeFrontend(m)
	if err != nil {
		return err
	}
	wire, err := r.c.carrier.correlated(*link, transport.Frontend, transport.Control, raw, id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, r.c.holder)
	defer cancel()
	return link.link.Send(ctx, transport.Control, wire)
}

type labAnswer struct {
	step  LabStep
	reply transport.FrontendReply
}

func (r *labRoute) serve() {
	var last labAnswer
	for {
		select {
		case <-r.c.ctx.Done():
			return
		case m := <-r.work:
			if err := r.handle(m, &last); err != nil {
				r.c.carrier.record(err)
				r.c.repl.CloseSession(m.link.header.Session)
			}
		}
	}
}

func (r *labRoute) handle(m labMessage, last *labAnswer) error {
	if !r.live(m.link) {
		return ErrNotReady
	}
	if x, ok := m.body.(transport.FrontendRecord); ok && r.c.mount != nil {
		answer, err := transport.NewFrontendAnswer(x, r.c.mount.answer(m.link.header.Session, x.Body))
		if err != nil {
			return err
		}
		return r.send(r.c.ctx, m.link, x.ID, answer)
	}
	gate, err := r.c.LabOrigin()
	if err != nil {
		return err
	}
	ctx := r.c.ctx
	switch x := m.body.(type) {
	case transport.FrontendCall:
		step := LabStep{From: x.Header, XID: x.XID, Step: x.Step, ID: x.ID}
		got := gate.Call(ctx, step, x.Cred, x.Command)
		reply, err := transport.NewFrontendReply(x, got)
		if err != nil {
			return err
		}
		*last = labAnswer{step, reply}
		return r.send(ctx, m.link, x.ID, reply)
	case transport.FrontendObserved:
		if !last.step.ID.Valid() || transport.CheckFrontendObserved(last.reply, x) != nil || gate.Observe(last.step) != nil {
			return ErrNotReady
		}
		*last = labAnswer{}
		x.Header = reversed(x.Header)
		return r.send(ctx, m.link, x.ID, x)
	}
	return ErrNotReady
}
