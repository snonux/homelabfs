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
//
// With ClientOptions.LabPartner B serves too, and the relay goes on with the
// other one (anyone). The change of the call that was under way may still
// take effect, but not behind a later one: either it holds A's one slot, and then
// nothing is granted before it ends, or its REQUEST is taken back with the
// session, or the node that it was passed to never begins it (LabMount.answer).
// Its client was told IO, unless A knows that no change was asked for.
type LabRelay struct {
	client *Client
	view   atomic.Pointer[logicalview.Store] // A's committed view, for UsedBytes

	mu     sync.Mutex
	link   *carrierLink
	failed bool      // the link has ended, or with LabPartner its node serves no more
	lost   bool      // with LabPartner: A's own front end has ended, so no other node helps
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
// C, and before the first READY session with a node that takes the calls.
func (c *Client) LabRelay() (*LabRelay, error) {
	if c == nil || c.relay == nil {
		return nil, fsapi.Unsupported
	}
	a, _, err := c.repl.clientAuthority()
	if err != nil {
		return nil, err
	}
	if c.repl.local != a.Sequencer || c.survives && !c.partner && record.TakenOver(a) { // behind a takeover only the partner takes clients
		return nil, fsapi.Unsupported
	}
	l := c.relay
	l.sees()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.over() {
		return nil, fsapi.Stale
	}
	if l.link == nil {
		link, err := l.first(a)
		if err != nil {
			return nil, err
		}
		l.link = link
	}
	return l, nil
}

func (l *LabRelay) first(a record.NormalAuthority) (*carrierLink, error) {
	if l.client.partner {
		return l.anyone(a, nil)
	}
	return l.client.carrier.lab.toC(a)
}

// anyone returns the session with a node that takes clients under a and has said so on that session, but not that of not. C comes
// before B, and behind a takeover there is only the partner.
func (l *LabRelay) anyone(a record.NormalAuthority, not *carrierLink) (*carrierLink, error) {
	r := l.client.carrier.lab
	if !record.TakenOver(a) {
		if link, err := r.toC(a); err == nil && link != not && r.listens(link) {
			return link, nil
		}
	}
	link, err := r.to(a.OwnerPartner.Node)
	if err != nil || link == not || !r.listens(link) {
		return nil, ErrNotReady
	}
	return link, nil
}

// Relay returns the other node's reply record to one call record. An empty one says that
// none serves yet.
func (l *LabRelay) Relay(ctx context.Context, record []byte) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.over() {
		return nil, fsapi.IO
	}
	if l.client.partner {
		return l.relayAny(ctx, record)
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
	return l.pass(ctx, record)
}

// relayAny is Relay with two nodes that can serve. A call goes to the second one only if it had no effect at the first and never will.
func (l *LabRelay) relayAny(ctx context.Context, record []byte) ([]byte, error) {
	for range 2 {
		if l.look(); l.failed && !l.rebind() {
			return nil, nil
		}
		before := l.client.carrier.lab.began(l.link)
		reply, err := l.pass(ctx, record)
		if err == nil && len(reply) > 0 {
			return reply, nil
		}
		l.failed = true // also if that node only says that it does not serve any more: then its session stays, for the calls that it ends itself
		if changes(record) && l.client.carrier.lab.began(l.link) != before {
			return nil, fsapi.IO
		}
	}
	return nil, nil
}

// pass sends one call to the node of l.link. An error, which ends the link, says that the call may have run.
func (l *LabRelay) pass(ctx context.Context, record []byte) ([]byte, error) {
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

// changes says whether the call in record may change something. It reads the procedure behind the transaction ID, the kind, the
// versions and the program of an ONC RPC call; what it does not know may.
func changes(record []byte) bool {
	const at = 5 * 4
	if len(record) < at+4 || record[at] != 0 || record[at+1] != 0 || record[at+2] != 0 {
		return true
	}
	switch record[at+3] {
	case 0, 1, 3, 4, 5, 6, 16, 17, 18, 19, 20, 21: // NULL, GETATTR, LOOKUP, ACCESS, READLINK, READ, READDIR, READDIRPLUS, FSSTAT, FSINFO, PATHCONF, COMMIT
		return false
	}
	return true
}

// Lost ends the relay.
func (l *LabRelay) Lost() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lost = true
	l.end()
}

// over says that no other node can serve any more. It needs l.mu, as rebind and end do.
func (l *LabRelay) over() bool {
	if l.client.partner {
		return l.lost || !l.leads()
	}
	return l.failed && (!l.client.restarts || !l.limit.IsZero() && time.Now().After(l.limit))
}

// leads says whether this node is still the sequencer. Between two authorities it may be again.
func (l *LabRelay) leads() bool {
	a, _, err := l.client.repl.clientAuthority()
	return err != nil || a.Sequencer == l.client.repl.local
}

// rebind takes the session with C's next launch, if there is one, or with LabPartner that of a node that serves.
func (l *LabRelay) rebind() bool {
	a, _, err := l.client.repl.clientAuthority()
	if err != nil || l.link == nil {
		return false
	}
	var next *carrierLink
	if l.client.partner {
		if next, err = l.anyone(a, l.link); err != nil && l.client.carrier.lab.live(l.link) {
			next, err = l.anyone(a, nil) // its node said that it does not serve, and it may since: nobody else is there
		}
	} else if next, err = l.client.carrier.lab.toC(a); err == nil && next.header.Receiver == l.link.header.Receiver {
		return false
	}
	if err != nil {
		return false
	}
	l.link, l.failed = next, false
	l.sees()
	return true
}

// sees takes A's view of now: with LabPartner the relay outlives an authority.
func (l *LabRelay) sees() {
	if hash, ok := l.client.repl.installedHash(); ok {
		if cl, err := l.client.repl.roles.closureFor(hash); err == nil {
			l.view.Store(cl.view)
		}
	}
}

func (l *LabRelay) end() {
	if !l.failed && l.link != nil {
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

// Away reports that the other node is gone and may come back. It looks for it too, and with LabPartner for the second one.
func (l *LabRelay) Away() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.look()
	return l.failed && !l.over() && !l.rebind()
}

// By is the node that takes the calls of A's clients, or took the last one. It waits for a running call.
func (l *LabRelay) By() record.UUID {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.link.peer.Node
}

func (l *LabRelay) look() {
	if l.link != nil && !l.client.carrier.lab.live(l.link) {
		l.end()
	}
}
