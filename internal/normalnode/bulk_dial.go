package normalnode

// Who opens the bulk connection to a node. The Sender does when it owes frames, and a
// fetch of a checkpoint (bulkHolder) when none runs: the Sender dials again only when
// something is owed, and in a quiet cluster the connection ends after its idle limit.
//
// The accepting side keeps one connection for each peer and closes the older one (serve).
// So there is one here too: a fetch uses the Sender's, and the Sender takes over one
// that a fetch opened, which goes on. To the Sender that is a new connection:
//
//   - No frame of its streams went over it before: only the Sender delivers those, and A passes on
//     only what another node made (run_gone.go). The Sender starts
//     behind the last checkpoint, and the reader there has seen no stream yet, so a first
//     frame that leaves a gap does not end it.
//   - What the reader there noted of full copies ended with the connection before. The
//     frames behind the checkpoint come again, as after every new connection.
//   - PROGRESS belongs to the session and not to the connection (progressTable.on). A fetch
//     asks for none, so a request to start again is still there for the Sender.
//   - The node there notes that this lifetime takes a PROGRESS (takes). That is true of a
//     node that fetches: its catch-up runs.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/transport"
)

// dial implements delivery.Dialer: a bulk connection to exactly that replica
// lifetime, on the READY session with it. The Sender closes it.
func (t *catchUpTransport) dial(ctx context.Context, replica record.Launch) (delivery.Peer, error) {
	p, err := t.connect(ctx, replica, true)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// connect returns the connection to exactly that lifetime on the READY session with it,
// and opens one if none runs. It dials once at most, and one caller at a time does.
func (t *catchUpTransport) connect(ctx context.Context, to record.Launch, sender bool) (*bulkPeer, error) {
	turn := t.dialTurn(to.Node)
	select {
	case turn <- struct{}{}:
		defer func() { <-turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	l, err := t.carrier.link(to)
	if err != nil {
		return nil, err
	}
	if !t.carrier.repl.SessionReady(l.header.Session) {
		return nil, fmt.Errorf("%w: session with %v", ErrNotReady, to.Node)
	}
	if p := t.running(l, sender); p != nil {
		return p, nil
	}
	if old := t.peerTo(to.Node); old != nil {
		_ = old.Close() // it has ended, or its session or lifetime is gone; the Sender sees that at its next Need
	}
	return t.open(ctx, l, sender)
}

func (t *catchUpTransport) dialTurn(node record.UUID) chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	turn := t.dials[node]
	if turn == nil {
		turn = make(chan struct{}, 1)
		t.dials[node] = turn
	}
	return turn
}

// running returns the connection that runs on l's session. The Sender takes one that a
// fetch opened. One that it already has it does not get again: it asks for another.
func (t *catchUpTransport) running(l carrierLink, sender bool) *bulkPeer {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.out[l.launch.Node]
	if p == nil || p.over() || p.replica != l.launch || p.session != l.header.Session || sender && p.sender {
		return nil
	}
	p.sender = p.sender || sender
	return p
}

// open dials. The end of the transport ends it too.
func (t *catchUpTransport) open(ctx context.Context, l carrierLink, sender bool) (*bulkPeer, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	defer context.AfterFunc(t.ctx, stop)()
	conn, err := t.dialer(ctx, l.launch.Node)
	if err != nil {
		return nil, err
	}
	i := conn.Info()
	if i.Class != transport.Bulk || i.Session != l.header.Session || i.Peer != l.launch.Node || i.Incarnation != l.launch.Incarnation {
		return nil, errors.Join(fmt.Errorf("%w: bulk connection of another session", ErrNotReady), conn.Close())
	}
	p := &bulkPeer{conn: conn, replica: l.launch, session: l.header.Session, closure: l.header.Closure, table: t.table, ended: make(chan struct{}),
		sender: sender, fetching: make(chan struct{}, 1), limits: stageLimitsOf(conn.IdleLimit())}
	watch, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		cancel()
		return nil, errors.Join(fmt.Errorf("%w: the catch-up has ended", ErrNotReady), conn.Close())
	}
	t.out[l.launch.Node] = p
	go p.watch(watch)
	return p, nil
}

func (t *catchUpTransport) peerTo(node record.UUID) *bulkPeer {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.out[node]
}

// keepPeers closes every connection opened here to a lifetime that is not in wanted. The
// Sender closes its own, but knows nothing of one that a fetch opened and it never took.
func (t *catchUpTransport) keepPeers(wanted []record.Launch) {
	t.mu.Lock()
	var gone []*bulkPeer
	for node, p := range t.out {
		if !slices.Contains(wanted, p.replica) {
			gone = append(gone, p)
			delete(t.out, node)
		}
	}
	t.mu.Unlock()
	for _, p := range gone {
		_ = p.Close()
	}
}
