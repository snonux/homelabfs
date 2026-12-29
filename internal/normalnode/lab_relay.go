package normalnode

import (
	"context"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// LabRelay is A's end of the lab mount: it passes the RPC records of A's
// clients to the NFS server at C, one at a time, on the first READY session
// between A and C. Nothing is ever sent a second time. A call without C's
// answer may have run, so it ends the relay and that session for good, as a
// change in doubt does at C (LabMount).
//
// With ClientOptions.LabRestart the relay then waits for C's next launch, once.
// A admits that one only after it checked that everything the launch before it
// wrote is published, so nothing of an earlier call can still happen. The call
// that was under way has had its IO.
type LabRelay struct {
	client *Client

	mu     sync.Mutex
	link   *carrierLink
	failed bool // the link has ended
	again  bool // this is C's second launch, and there is no third
}

// LabRelay returns A's relay and binds it on the first call. It fails on B and
// C, and before C has asked for something on the first READY session with it.
func (c *Client) LabRelay() (*LabRelay, error) {
	if c == nil || c.relay == nil {
		return nil, fsapi.Unsupported
	}
	a, _, err := c.repl.clientAuthority()
	if err != nil {
		return nil, err
	}
	if c.repl.local != a.Sequencer {
		return nil, fsapi.Unsupported
	}
	l := c.relay
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.over() {
		return nil, fsapi.Stale
	}
	if l.link == nil {
		link, err := c.carrier.lab.toC(a)
		if err != nil {
			return nil, err
		}
		if !c.carrier.lab.listens(link) {
			return nil, ErrNotReady // C's first call is that of LabMount
		}
		l.link = link
	}
	return l, nil
}

// Relay returns C's reply record to one call record. An empty one says that C
// does not serve yet.
func (l *LabRelay) Relay(ctx context.Context, record []byte) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.over() {
		return nil, fsapi.IO
	}
	if l.failed && !l.rebind() {
		return nil, nil
	}
	id, err := newCorrelation()
	if err != nil {
		return nil, err // nothing was sent
	}
	call := transport.FrontendRecord{Header: l.link.header, ID: id, Body: record}
	ctx, cancel := context.WithTimeout(ctx, 3*l.client.replyTimeout)
	defer cancel()
	raw, err := l.client.carrier.lab.exchange(ctx, l.link, id, call)
	answer, ok := raw.(transport.FrontendAnswer)
	if err != nil || !ok || transport.CheckFrontendAnswer(call, answer) != nil {
		l.end()
		return nil, fsapi.IO
	}
	return answer.Body, nil
}

// Lost ends the relay.
func (l *LabRelay) Lost() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.end()
}

// over says that no launch of C can serve any more. It needs l.mu, as rebind and end do.
func (l *LabRelay) over() bool { return l.failed && (l.again || !l.client.restarts) }

// rebind takes the session with C's next launch, if there is one.
func (l *LabRelay) rebind() bool {
	a, _, err := l.client.repl.clientAuthority()
	if err != nil {
		return false
	}
	next, err := l.client.carrier.lab.toC(a)
	if err != nil || l.link == nil || next.header.Receiver == l.link.header.Receiver || !l.client.carrier.lab.listens(next) {
		return false
	}
	l.link, l.failed, l.again = next, false, true
	return true
}

func (l *LabRelay) end() {
	if !l.failed {
		l.failed = true
		l.client.repl.CloseSession(l.link.header.Session)
	}
}

// Failed reports that the relay has ended for good. It waits for a running call.
func (l *LabRelay) Failed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.look()
	return l.over()
}

// Away reports that C is gone and may come back. It looks for it too.
func (l *LabRelay) Away() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.look()
	return l.failed && !l.over() && !l.rebind()
}

func (l *LabRelay) look() {
	if l.link != nil && !l.client.carrier.lab.live(l.link) {
		l.end()
	}
}
