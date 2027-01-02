package normalnode

import (
	"context"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// LabEndpoint is the entry of one node's lab NFS frontend to the single gate
// at C (LabOrigin). C calls the gate, A forwards every step to it on the
// session between them, B has no endpoint. The frontend gives only the XID of
// its RPC; step numbers and IDs are made here.
//
// Whatever leaves an answer or its observation in doubt ends the endpoint for
// good, and nothing is ever sent a second time. The node then also ends the
// session between A and C, to which the gate is bound: so the gate closes, the
// other endpoint ends too, and nobody waits for an observation that will never
// come. That ends the lab run.
//
// One RPC runs at a time. Its owner calls Call and Observed one after the
// other; the lock only keeps a wrong caller from breaking the order.
type LabEndpoint struct {
	client *Client

	mu     sync.Mutex
	gate   *LabOrigin   // on C
	link   *carrierLink // on A: the first READY session with C, never another
	failed bool
	last   LabStep // the newest step; its RPC is open until Observed
	open   bool
	reply  transport.FrontendReply // on A: C's answer to last
}

// LabEndpoint returns this node's endpoint, and binds it on the first call. It
// fails without the lab profile, on B, and before the first READY session
// between A and C. An endpoint that has ended is not replaced.
func (c *Client) LabEndpoint() (*LabEndpoint, error) {
	if c == nil || c.lab == nil {
		return nil, fsapi.Unsupported
	}
	e := c.entry
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failed {
		return nil, fsapi.Stale
	}
	if e.gate != nil || e.link != nil {
		return e, nil
	}
	a, _, err := c.repl.clientAuthority()
	if err != nil {
		return nil, err
	}
	switch c.repl.local {
	case a.Sequencer:
		e.link, err = c.carrier.lab.toC(a)
	case a.OwnerPartner:
		err = fsapi.Unsupported
	default:
		e.gate, err = c.LabOrigin()
	}
	if err != nil {
		return nil, err
	}
	return e, nil
}

// labC is C under a: the third node that keeps a copy, beside A and B. A fourth node keeps none, and serves its own clients only.
func labC(a record.NormalAuthority) (record.UUID, bool) {
	if !threeCopies(&a) {
		return record.UUID{}, false
	}
	for _, node := range a.Volumes[0].Replicas {
		if node != a.Sequencer.Node && node != a.OwnerPartner.Node {
			return node, true
		}
	}
	return record.UUID{}, false
}

// toC returns A's READY session with C (labC). The
// pointer names the registration: a later session with the same ID is not it.
func (r *labRoute) toC(a record.NormalAuthority) (*carrierLink, error) {
	if node, ok := labC(a); ok {
		return r.to(node)
	}
	return nil, ErrNotReady
}

// to returns A's READY session with node.
func (r *labRoute) to(node record.UUID) (*carrierLink, error) {
	s := r.c.carrier
	s.mu.Lock()
	link := s.links[node]
	s.mu.Unlock()
	if link == nil || !r.live(link) {
		return nil, ErrNotReady
	}
	return link, nil
}

// Call runs one step of the RPC xid and returns C's answer. The first step of
// an RPC needs an XID above that of the RPC before, which must be observed. IO
// means that the step may have taken effect.
//
// A waits for C at most three times ClientOptions.ReplyTimeout, above what C
// itself takes for a change: if C or its disk hangs, its session lives on. The
// step then counts as in doubt, as at the end of ctx, client or session.
func (e *LabEndpoint) Call(ctx context.Context, xid uint32, cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	e.mu.Lock()
	defer e.mu.Unlock()
	at, ok := e.next(xid)
	if !ok {
		e.end()
		return failed(fsapi.IO)
	}
	e.last, e.open = at, true
	if e.gate != nil {
		out := e.gate.Call(ctx, at, cred, q)
		if e.gate.ended() {
			e.end()
		}
		return out
	}
	call := transport.FrontendCall{Header: e.link.header, ID: at.ID, XID: at.XID, Step: at.Step, Cred: cred, Command: q}
	raw, err := e.exchange(ctx, at.ID, call)
	reply, ok := raw.(transport.FrontendReply)
	if err != nil || !ok || transport.CheckFrontendReply(call, reply) != nil {
		e.end()
		return failed(fsapi.IO)
	}
	e.reply = reply
	return reply.Result
}

func (e *LabEndpoint) next(xid uint32) (LabStep, bool) {
	at := LabStep{XID: xid, Step: 1}
	if e.open {
		at.Step = e.last.Step + 1
	}
	if e.failed || e.open && xid != e.last.XID || !e.open && xid <= e.last.XID {
		return at, false
	}
	var err error
	at.ID, err = newCorrelation()
	return at, err == nil
}

// Observed releases the RPC xid at C, once its client has confirmed the whole
// answer. nil means that C has released it; only then may another RPC start,
// at either endpoint.
func (e *LabEndpoint) Observed(ctx context.Context, xid uint32) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failed || !e.open || e.last.XID != xid || e.release(ctx) != nil {
		e.end()
		return fsapi.Stale
	}
	e.open = false
	return nil
}

func (e *LabEndpoint) release(ctx context.Context) error {
	if e.gate != nil {
		return e.gate.Observe(e.last)
	}
	seen, err := transport.NewFrontendObserved(e.reply)
	if err != nil {
		return err
	}
	raw, err := e.exchange(ctx, seen.ID, seen)
	if err != nil {
		return err
	}
	seen.Header = reversed(seen.Header) // C returns the same confirmation
	if raw != any(seen) {
		return ErrNotReady
	}
	return nil
}

func (e *LabEndpoint) exchange(ctx context.Context, id record.UUID, m any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*e.client.replyTimeout)
	defer cancel()
	return e.client.carrier.lab.exchange(ctx, e.link, id, m)
}

// Lost ends the endpoint because the client may hold an answer that it never
// confirmed.
func (e *LabEndpoint) Lost() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.end()
}

func (e *LabEndpoint) end() {
	if e.failed {
		return
	}
	e.failed = true
	if e.link != nil {
		e.client.repl.CloseSession(e.link.header.Session)
	}
	if e.gate != nil {
		e.client.repl.CloseSession(e.gate.close())
	}
}

// Failed reports that the endpoint has ended, by itself or with the session
// between A and C: it answers IO from now on. It waits for a running step.
func (e *LabEndpoint) Failed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gate != nil && e.gate.ended() || e.link != nil && !e.client.carrier.lab.live(e.link) {
		e.end()
	}
	return e.failed
}
