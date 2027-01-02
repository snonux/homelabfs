package normalnode

// Transport of async delivery between daemons (task gb5;
// docs/spec/Checkpoints-W3-daemon-wiring.md, "Transport"). A creator sends the
// exact frames of its own streams on a bulk connection it dials on the live
// session. A replica answers with PROGRESS on the control connection: the
// checkpoint frame in its own stream, once that is durable. Bulk frames never
// pass the carrier's worker, so a slow disk here delays no role message; a
// PROGRESS does pass it and only updates a table.
//
// Nothing acknowledges a single frame. A gap ends the bulk connection, and the
// creator starts again behind the last checkpoint. A copy that was full and has
// room again needs no new connection: the replica sends the same PROGRESS a
// second time, which asks the creator to start again behind it (bulkReader).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// BulkDialer opens a bulk connection to peer on their current session.
type BulkDialer func(ctx context.Context, peer fsapi.UUID) (*transport.Conn, error)

const (
	// progressSteady is how many pushes in a row must have seen a session
	// READY before one sends on it: the peer handles this node's READY on its
	// carrier's worker, and until then its endpoint refuses a PROGRESS and
	// closes the session (as placementSteady).
	progressSteady = 4
	// pushTimeout bounds one PROGRESS send. A send that is cut closes its
	// session.
	pushTimeout = 10 * time.Second
	// pushFrames bounds what one push sends to one peer. Nothing acknowledges a
	// PROGRESS, and a full inbox there closes the session, role messages and all.
	// With a push a second (defaultDeliveryInterval) and two peers that push, the
	// peer's worker may be held for about 4 s before that happens, and maxStreams
	// checkpoints are there after 32 s.
	pushFrames = maxInbox / 8
)

// ingestFunc hands one exact frame of its creator from to the receiver.
type ingestFunc func(ctx context.Context, from record.UUID, frame []byte) (receiver.Reply, error)

type catchUpTransport struct {
	carrier *SessionCarrier
	catchUp *CatchUp
	dialer  BulkDialer
	ingest  ingestFunc
	report  func(op string, peer record.UUID, err error)
	table   *progressTable
	kept    keptProgress                   // copy_fill.go
	passes  func(from record.UUID) bool    // run_gone.go; nil: from no one
	own     *ownJournals                   // own_frames.go; nil: nothing is told before a DURABLE
	told    map[record.UUID]*told          // by node; mu guards the map
	pushed  map[record.UUID]*pushedSession // of push's goroutine
	// out has the latest connection opened here, by peer node, and dials the turn to open one
	// (bulk_dial.go). mu guards both.
	out   map[record.UUID]*bulkPeer
	dials map[record.UUID]chan struct{}
	// last is, by peer node, the stream that a push cut by pushFrames sent last.
	// The next one goes on behind it, also on a new session. The one that went first
	// out of turn (pushOne) does not count. It is of push's goroutine too.
	last map[record.UUID]record.OriginStream

	ctx    context.Context // of every reader; ends in close
	cancel context.CancelFunc
	mu     sync.Mutex
	closed bool
	served map[record.UUID]*bulkReader // accepted, by peer node
	// takes is, by node, the last lifetime that opened a bulk connection here.
	// It runs this service, so it takes a PROGRESS on every session; a node
	// without the service closes the session on one. Every node with it opens
	// one to each replica, and only replicas push. A session that replaces
	// another needs no new proof: a creator that owes nothing opens no bulk
	// connection on it.
	takes map[record.UUID]record.Launch
	reads sync.WaitGroup
	// staging has room for the one request that reads a checkpoint (readStage). It
	// guards shelf, the checkpoints that this node serves.
	staging chan struct{}
	shelf   stageShelf
}

// newCatchUpTransport takes the carrier's PROGRESS from here on. The carrier
// may run and have sessions by then; a peer pushes a PROGRESS to this lifetime
// only after this service opened a bulk connection there (takes).
func newCatchUpTransport(carrier *SessionCarrier, dialer BulkDialer, ingest ingestFunc, report func(string, record.UUID, error)) *catchUpTransport {
	t := &catchUpTransport{carrier: carrier, dialer: dialer, ingest: ingest, report: report, table: newProgressTable(), staging: make(chan struct{}, 1),
		told: map[record.UUID]*told{}, pushed: map[record.UUID]*pushedSession{}, last: map[record.UUID]record.OriginStream{}, served: map[record.UUID]*bulkReader{}, takes: map[record.UUID]record.Launch{}, out: map[record.UUID]*bulkPeer{}, dials: map[record.UUID]chan struct{}{}}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	take := takeProgress(func(from record.Launch, session record.UUID, frame []byte) error {
		if isOnlyKept(from, frame) { // which confirms nothing
			t.kept.keep(from, frame)
			return nil
		}
		if err := t.table.take(from, session, frame); err != nil {
			return err
		}
		t.kept.keep(from, frame)
		if t.catchUp != nil {
			t.catchUp.confirmedMore(t.ctx)
		}
		return nil
	})
	carrier.progress.Store(&take)
	return t
}

// close ends every bulk connection, accepted or opened here, and waits for their readers.
// From now on none is opened.
func (t *catchUpTransport) close() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.cancel()
	t.keepPeers(nil)
	t.reads.Wait()
	t.dropShelf()
}

// bulkPeer is a delivery.Peer over one bulk connection.
type bulkPeer struct {
	conn             *transport.Conn
	replica          record.Launch
	session, closure record.UUID
	table            *progressTable
	cancel           context.CancelFunc
	ended            chan struct{}
	sender           bool // the Sender has it; the transport's mu guards it
	stageMu          sync.Mutex
	stage            *stageAssembly // of the fetch that runs
	fetching         chan struct{}  // has room for the one fetch at a time
	limits           stageLimits
}

// watch notices the end of the connection, which the replica closes to make
// the creator start again. A StageChunk is part of a staging reply and does not end it.
func (p *bulkPeer) watch(ctx context.Context) {
	defer close(p.ended)
	for {
		f, err := p.conn.Receive(ctx)
		if err != nil {
			_ = p.conn.Close()
			return
		}
		if chunk, ok := stageChunkOf(f); ok {
			p.routeChunk(f.Correlation, chunk)
			continue
		}
		_ = p.conn.Close()
		return
	}
}

// Deliver writes one frame. The PROGRESS it returns is the latest one here and
// says nothing about this frame yet.
func (p *bulkPeer) Deliver(ctx context.Context, frame []byte) (delivery.Progress, error) {
	ref, err := record.NormalReference(frame)
	if err != nil {
		return delivery.Progress{}, err
	}
	correlation, err := newCorrelation()
	if err != nil {
		return delivery.Progress{}, err
	}
	if err := p.conn.Send(ctx, transport.Data, p.closure, correlation, frame); err != nil {
		return delivery.Progress{}, err
	}
	return p.table.sent(p.session, p.replica, ref.Stream), nil
}

// Need returns the replica's latest PROGRESS of this session, or fails once
// the connection has ended, so the sender opens a new one.
func (p *bulkPeer) Need(ctx context.Context, s record.OriginStream) (delivery.Progress, error) {
	if p.over() {
		return delivery.Progress{}, fmt.Errorf("%w: the replica closed the bulk connection", ErrNotReady)
	}
	return p.table.on(p.session, p.replica, s), ctx.Err()
}

// over reports whether the connection has ended.
func (p *bulkPeer) over() bool {
	select {
	case <-p.ended:
		return true
	default:
		return false
	}
}

// Close ends the connection and waits for its reader. A second call does nothing.
func (p *bulkPeer) Close() error {
	p.cancel()
	<-p.ended
	return nil
}

// serve reads one accepted bulk connection on its own goroutine until it ends.
// A newer one of the same peer replaces it.
func (t *catchUpTransport) serve(conn *transport.Conn) {
	from := conn.Info().Peer
	t.mu.Lock()
	if t.closed || conn.Info().Class != transport.Bulk {
		t.mu.Unlock()
		_ = conn.Close()
		return
	}
	old, r := t.served[from], &bulkReader{conn: conn, full: map[record.OriginStream]fullCopy{}}
	t.served[from], t.takes[from] = r, record.Launch{Node: from, Incarnation: conn.Info().Incarnation}
	t.reads.Add(1)
	t.mu.Unlock()
	if old != nil {
		_ = old.conn.Close()
	}
	go func() {
		defer t.reads.Done()
		t.reads.Go(func() { t.showsItTakes(record.Launch{Node: from, Incarnation: conn.Info().Incarnation}) })
		err := t.read(r, from)
		_ = conn.Close()
		t.mu.Lock()
		if t.served[from] == r {
			delete(t.served, from)
		}
		t.mu.Unlock()
		if err != nil {
			t.report("bulk frames", from, err)
		}
	}()
}

// bulkReader is one accepted bulk connection. full, guarded by the transport's
// mu, has the streams whose copy reached its limit on this connection.
type bulkReader struct {
	conn *transport.Conn
	full map[record.OriginStream]fullCopy
}

// fullCopy is how far a full copy is on its way back.
type fullCopy uint8

const (
	copyFull  fullCopy = iota + 1 // its frames are dropped
	copyRoom                      // it has room; the creator must be asked
	copyAsked                     // asked: the frames behind the checkpoint come again
)

func (t *catchUpTransport) fullState(r *bulkReader, s record.OriginStream) fullCopy {
	t.mu.Lock()
	defer t.mu.Unlock()
	return r.full[s]
}

// setFull changes the state of s; 0 forgets it.
func (t *catchUpTransport) setFull(r *bulkReader, s record.OriginStream, to fullCopy) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if to == 0 {
		delete(r.full, s)
		return
	}
	r.full[s] = to
}

// roomAgain lets every full copy go on that room now reports to have room. room
// may wait for the receiver, so it is asked without the lock.
func (t *catchUpTransport) roomAgain(room func(record.OriginStream) bool) {
	type waiting struct {
		r *bulkReader
		s record.OriginStream
	}
	var full []waiting
	t.mu.Lock()
	for _, r := range t.served {
		for s, state := range r.full {
			if state == copyFull {
				full = append(full, waiting{r, s})
			}
		}
	}
	t.mu.Unlock()
	for _, w := range full {
		if room(w.s) {
			t.setFull(w.r, w.s, copyRoom)
		}
	}
}

// read ingests what r carries. It returns nil when the connection ended by
// itself. The endpoint has checked every frame's session and launches.
//
// A copy that takes nothing more (conflict, storage cap, failed disk) must not
// hold up the creator's other streams on the same connection: its frames are
// dropped, no checkpoint covers them, and so they stay owed. The same holds
// for a stream with a gap once a new start behind the checkpoint did not close
// it (the copy lost what the checkpoint covers).
func (t *catchUpTransport) read(r *bulkReader, from record.UUID) error {
	dropped := map[record.OriginStream]bool{}
	taken := map[record.OriginStream]bool{}
	replies := &stageReplies{t: t, conn: r.conn, from: from}
	defer replies.end()
	for {
		f, err := r.conn.Receive(t.ctx)
		if err != nil {
			return nil
		}
		if req, ok := stageRequestOf(f); ok {
			replies.ask(stageAsk{f.Correlation, req})
			continue
		}
		ref, err := record.NormalReference(f.Body)
		if err != nil {
			return err
		}
		if f.Kind != transport.Data || ref.Stream.Origin != from && (t.passes == nil || !t.passes(from)) {
			return fmt.Errorf("normalnode: only the creator's own frames are taken on a bulk connection")
		}
		full := t.fullState(r, ref.Stream)
		if dropped[ref.Stream] || full == copyFull {
			continue
		}
		reply, err := t.ingest(t.ctx, from, f.Body)
		switch {
		case errors.Is(err, receiver.ErrRejected) || errors.Is(err, ErrNotReady):
			return err
		case errors.Is(err, receiver.ErrReleased):
			// The creator starts from its first frame until it knows this
			// replica's checkpoint. What the copy needs comes after these.
		case err != nil:
			t.report("copy", from, fmt.Errorf("journal %s: %w", ref.Stream.Journal, err))
			dropped[ref.Stream] = true
		case reply.Action == receiver.Hole && full != 0:
			// Sent before the creator starts again; it comes a second time.
		case reply.Action == receiver.Hole && taken[ref.Stream]:
			return fmt.Errorf("normalnode: gap in journal %s: frame %d after %d", ref.Stream.Journal, ref.Sequence, reply.Through)
		case reply.Action == receiver.Appended || reply.Action == receiver.Duplicate:
			taken[ref.Stream] = true
			if full == copyAsked {
				t.setFull(r, ref.Stream, 0)
			}
		default:
			t.report("copy", from, fmt.Errorf("journal %s: frame %d not taken after %d (action %d)", ref.Stream.Journal, ref.Sequence, reply.Through, reply.Action))
			if reply.Action == receiver.Blocked {
				t.setFull(r, ref.Stream, copyFull)
			} else {
				dropped[ref.Stream] = true
			}
		}
	}
}

// pushedSession is what push already sent on one session: the sequence of the
// checkpoint frame per foreign stream. steady counts the pushes that saw it.
type pushedSession struct {
	steady int
	sent   map[record.OriginStream]uint64
}

// push sends the checkpoints on the READY session of every node that takes them
// and does not have them yet, pushFrames at most: a creator needs those of its streams to stop owing,
// and the trim of a copy needs every replica's. Only one goroutine may call it.
func (t *catchUpTransport) push(ctx context.Context, checkpoints []receiver.Checkpoint) {
	current := map[record.UUID]*pushedSession{}
	for _, l := range t.carrier.readyLinks() {
		s := t.pushed[l.header.Session]
		if s == nil {
			s = &pushedSession{sent: map[record.OriginStream]uint64{}}
		}
		current[l.header.Session] = s
		t.report("streams in PROGRESS", l.launch.Node, t.table.refused(l.launch))
		if s.steady++; s.steady < progressSteady || !t.takesProgress(l.launch) {
			continue
		}
		t.report("PROGRESS", l.launch.Node, t.pushOne(ctx, l, s, checkpoints))
	}
	t.pushed = current
}

// pushTo is push for the nodes that to names, between two of them. It sends only where push
// does already.
func (t *catchUpTransport) pushTo(ctx context.Context, checkpoints []receiver.Checkpoint, to func(record.Launch) bool) {
	for _, l := range t.carrier.readyLinks() {
		if s := t.pushed[l.header.Session]; s != nil && s.steady >= progressSteady && to(l.launch) && t.takesProgress(l.launch) {
			t.report("PROGRESS", l.launch.Node, t.pushOne(ctx, l, s, checkpoints))
		}
	}
}

func (t *catchUpTransport) takesProgress(l record.Launch) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.takes[l.Node] == l
}

// pushOne sends in turn, but first the one of a stream that the peer's present lifetime
// writes (the last frame's creator says so). After a new session that would otherwise
// wait behind thousands of old ones, for whose frames nobody waits. Only one goes
// ahead, so the others still have their turn.
func (t *catchUpTransport) pushOne(ctx context.Context, l carrierLink, s *pushedSession, checkpoints []receiver.Checkpoint) error {
	ctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	node, frames := l.launch.Node, 0
	d := t.toldTo(node)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := t.sendOwn(ctx, l, d); err != nil {
		return err
	}
	for stream, sequence := range d.latest {
		s.sent[stream] = max(s.sent[stream], sequence)
	}
	// send sends c if the peer does not have it on this session.
	send := func(c receiver.Checkpoint) (bool, error) {
		if s.sent[c.Stream] >= c.Ref.Sequence && !t.ask(node, c.Stream) {
			return false, nil
		}
		if err := t.carrier.send(ctx, l, transport.Progress, transport.Control, c.Frame); err != nil {
			return false, err
		}
		s.sent[c.Stream] = c.Ref.Sequence
		d.writes(c.Ref.Stream)
		d.upTo = max(d.upTo, c.Ref.Sequence)
		frames++
		return true, nil
	}
	first := 1 + slices.IndexFunc(checkpoints, func(c receiver.Checkpoint) bool { return c.Stream == t.last[node] })
	var ahead record.OriginStream
	for i := range checkpoints {
		if c := checkpoints[(first+i)%len(checkpoints)]; c.Last.Creator != l.launch {
			continue
		} else if done, err := send(c); err != nil {
			return err
		} else if done {
			ahead = c.Stream
			break
		}
	}
	for i := range checkpoints {
		c := checkpoints[(first+i)%len(checkpoints)]
		if c.Stream == ahead { // a second PROGRESS in one push would ask its creator to start again
			continue
		}
		if _, err := send(c); err != nil {
			return err
		}
		if frames == pushFrames {
			t.last[node] = c.Stream
			return nil
		}
	}
	return nil
}

// ask reports whether from must be asked to start s again, and notes that it
// now is. That comes before the send, whose answer may overtake its return.
func (t *catchUpTransport) ask(from record.UUID, s record.OriginStream) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.served[from]
	if r == nil || r.full[s] != copyRoom {
		return false
	}
	r.full[s] = copyAsked
	return true
}
