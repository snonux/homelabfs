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
type LabRelay struct {
	client *Client

	mu     sync.Mutex
	link   *carrierLink
	failed bool
}

// LabRelay returns A's relay and binds it on the first call. It fails on B and
// C, and before the first READY session with C.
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
	if l.failed {
		return nil, fsapi.Stale
	}
	if l.link == nil {
		if l.link, err = c.carrier.lab.toC(a); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// Relay returns C's reply record to one call record. An empty one says that C
// does not serve yet.
func (l *LabRelay) Relay(ctx context.Context, record []byte) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed {
		return nil, fsapi.IO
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

// end needs l.mu.
func (l *LabRelay) end() {
	if !l.failed {
		l.failed = true
		l.client.repl.CloseSession(l.link.header.Session)
	}
}

// Failed reports that the relay has ended. It waits for a running call.
func (l *LabRelay) Failed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.link != nil && !l.client.carrier.lab.live(l.link) {
		l.end()
	}
	return l.failed
}
