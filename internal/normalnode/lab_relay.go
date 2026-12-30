package normalnode

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/transport"
)

// LabRelay is A's end of the lab mount: it passes the RPC records of A's
// clients to the NFS server at C, one at a time, on the first READY session
// between A and C. Nothing is ever sent a second time. A call without C's
// answer may have run, so it ends the relay and that session for good, as a
// change in doubt does at C (LabMount).
//
// With ClientOptions.LabRestart the relay then waits for C's next launch.
// A admits that one only after it checked that everything the launch before it
// wrote is published, so nothing of an earlier call can still happen. The call
// that was under way has had its IO.
type LabRelay struct {
	client *Client
	view   atomic.Pointer[logicalview.Store] // A's committed view, for UsedBytes

	mu     sync.Mutex
	link   *carrierLink
	failed bool      // the link has ended
	limit  time.Time // C's next launch is there by then, or never; zero until it asked for its return
}

// ReturnWithin says at A that C's next launch asked for its return, which ends
// one way or the other within d. A relay that still waits for it after that has
// ended. It does nothing without ClientOptions.LabRestart.
func (c *Client) ReturnWithin(d time.Duration) {
	if c == nil || c.relay == nil || !c.restarts {
		return
	}
	c.relay.mu.Lock()
	defer c.relay.mu.Unlock()
	c.relay.limit = time.Now().Add(d)
}

// cameBack says that the return was completed. That launch may stop before it serves, and
// then the next one can come, so the relay waits without a limit again.
func (c *Client) cameBack() {
	if c == nil || c.relay == nil {
		return
	}
	c.relay.mu.Lock()
	defer c.relay.mu.Unlock()
	c.relay.limit = time.Time{}
}

// LabRelay returns A's relay and binds it on the first call. It fails on B and
// C, and before the first READY session with C.
func (c *Client) LabRelay() (*LabRelay, error) {
	if c == nil || c.relay == nil {
		return nil, fsapi.Unsupported
	}
	a, hash, err := c.repl.clientAuthority()
	if err != nil {
		return nil, err
	}
	if c.repl.local != a.Sequencer || c.survives && !record.FirstAuthority(a) { // behind a takeover only the partner takes clients
		return nil, fsapi.Unsupported
	}
	l := c.relay
	if cl, err := c.repl.roles.closureFor(hash); err == nil {
		l.view.Store(cl.view)
	}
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
	if !l.client.carrier.lab.listens(l.link) { // C would refuse the record, and the session with it
		if l.look(); l.over() {
			return nil, fsapi.IO
		}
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
func (l *LabRelay) over() bool {
	return l.failed && (!l.client.restarts || !l.limit.IsZero() && time.Now().After(l.limit))
}

// rebind takes the session with C's next launch, if there is one.
func (l *LabRelay) rebind() bool {
	a, _, err := l.client.repl.clientAuthority()
	if err != nil {
		return false
	}
	next, err := l.client.carrier.lab.toC(a)
	if err != nil || l.link == nil || next.header.Receiver == l.link.header.Receiver {
		return false
	}
	l.link, l.failed = next, false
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
