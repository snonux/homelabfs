package normalnode

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/orderwire"
	"git.buetow.org/homelabfs/internal/transport"
)

// takeStart takes one OrderStart or OrderStartProven (SessionCarrier.starts).
type takeStart func(from record.UUID, authority record.Hash, payload any)

// takeProgress takes one PROGRESS frame of a session (SessionCarrier.progress).
type takeProgress func(from record.Launch, session record.UUID, frame []byte) error

// SessionCarrier is the session carrier for manifests, READY and the role
// messages (G-01, task y25; Replication-protocol.md, "Daemon wiring (R11)").
// Every message travels as one exact normal 3.0 transport envelope
// (transport.EncodeNormalFrame with the runtime capability, features 3) on a
// Link of the authenticated session it belongs to, and is checked by the
// lifetime's normal-role Authorizer in both directions, as the socket
// Endpoint checks every stream frame.
//
// Delivery is asynchronous (x25 review must-do): Deliver only decodes the
// envelope, matches it to its registered session and queues it; one worker
// goroutine dispatches the queue into Replication while holding none of the
// carrier's, Replication's, the role state's, the stream's or an origin's
// locks. Outbound sends take only the carrier's own lock (a leaf) and never
// call Replication, so a Machine or origin sending from under its own lock
// can never wait for an Install.
//
// Defaults recorded 2026-12-15 under Paul's standing rule ("always assume the
// default": fail closed, smallest scope):
//   - A Link is supplied by the caller: SocketLink over a live normal 3.0
//     socket session (OpenSocket, task 135), or any other in-order Link.
//   - An inbound message that is refused, by the Authorizer or by
//     Replication, closes its session: the peer reconnects under a new
//     session, which never imports READY. One exception: a READ_REQUEST the
//     read server refuses stays unanswered (as before) and keeps the
//     session, since a read carries no protocol state.
//   - A REQUEST is refused unless a Planner is configured (G-09).
//   - A transaction ask is answered with a TransactionRefusal and keeps the
//     session: there is no transaction service here (r15).
//   - A message to the local launch is refused: an O = A loopback is not a
//     transport session and is not carried.
//   - RequestReply and ReadReply go to Observe; nil drops them. Barriers without
//     ClientOptions.Barriers close the session, as do CANCEL and CANCEL_REPLY without
//     the client path.
//   - Binding is the closure ID; the inbox holds at most maxInbox messages,
//     and a full inbox closes the session the message arrived on.
type SessionCarrier struct {
	repl    *Replication
	lab     *labRoute // fixed at client startup before the first session
	planner Planner
	observe func(record.NormalControl)
	// placement takes PlacementSummary and PlacementAck frames (W6); nil drops
	// a summary. Set before the first session: by startReplication
	// (startPlacementExchange), before the node has an endpoint.
	placement func(c record.NormalControl, frame []byte)
	// progress takes PROGRESS frames (task gb5); without it one closes its
	// session. It runs on the worker and must not wait. The catch-up service
	// sets it on a carrier that already runs and may have sessions (the daemon
	// starts the service after the node), so the worker loads it: a PROGRESS
	// that comes before closes its session, one that comes after is taken.
	progress atomic.Pointer[takeProgress]
	// starts takes what A and another node say of a start (run_starts.go), under the rules of
	// progress. Without it such a message is dropped.
	starts atomic.Pointer[takeStart]
	// Only one worker dispatches. A socket close can drop its session
	// while that worker still holds an admitted ordinary message.
	dispatching atomic.Pointer[carrierLink]
	// tells sends what has to be there before a DURABLE (own_frames.go); nil: nothing.
	tells atomic.Pointer[tellOwn]
	// limit bounds one Send, which may hold A's stream lock; zero leaves it to
	// the transport's write deadline. Set before the first session: by
	// startReplication (startClient), before the node has an endpoint.
	limit time.Duration
	// order is this node's end of the one order (r15 4d-2); nil: there is none.
	order func() *orderwire.End

	mu      sync.Mutex
	links   map[fsapi.UUID]*carrierLink     // by peer node
	begun   map[fsapi.UUID]record.NormalRef // by node: the last carrierLink.journal, also after its session
	early   map[fsapi.UUID][]inbound        // by session, before the peer's READY (receive)
	inbox   []inbound
	own     []ownMessage // of this node to itself, for the worker (carrier_own.go)
	closing []fsapi.UUID // sessions to close on the worker
	lastErr error
	busy    bool // the worker is dispatching a message
	// orderDue: B's word has to go out (TellOrder).
	orderDue bool
	closed   bool
	wake     chan struct{}
	done     chan struct{}

	readCtx     context.Context // socket readers (OpenSocket) stop with it
	stopReaders context.CancelFunc
	readers     sync.WaitGroup // and detached sends
}

// Link is one authenticated session's path to its peer. It must deliver in
// send order (as one socket per class does): READY may only follow the
// manifest it names.
type Link interface {
	// Connection is the authenticated connection ID of class on the session.
	Connection(class transport.Class) (fsapi.UUID, error)
	// Send writes one exact normal 3.0 envelope on that connection.
	Send(ctx context.Context, class transport.Class, wire []byte) error
}

// Planner maps one inbound REQUEST to its planning input (G-09).
type Planner func(ctx context.Context, request record.NormalControl) (Planning, error)

// CarrierConfig configures a SessionCarrier. Planner and Observe may be nil.
type CarrierConfig struct {
	Replication *Replication
	Planner     Planner
	Observe     func(record.NormalControl)
	// Order returns this node's end under the installed authority, or nil. Node sets it with
	// RoleConfig.runs, which no daemon has.
	Order func() *orderwire.End
}

// maxInbox bounds the queued inbound messages of one carrier.
const maxInbox = 1024

// runtimeCapability is the widest ordinary capability before lab opt-in. Its
// bytes do not name it. What a session negotiated is checked per message, by
// the Authorizer in both directions and by a socket's Conn.
var runtimeCapability = transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: 15}

type carrierLink struct {
	peer   cluster.Identity
	launch record.Launch
	header record.ControlHeader // local -> peer
	link   Link
	// journal is the first frame of the peer's own journal, by its manifest; nil: it named none.
	journal *record.NormalRef
}

// inbound is one message. on is the registration it arrived on: a later session
// may have the same ID, which the peer can choose, and does not get it.
type inbound struct {
	session fsapi.UUID
	on      *carrierLink
	frame   transport.Frame
}

// ErrCarrierClosed reports a send or delivery on a closed carrier.
var ErrCarrierClosed = errors.New("normalnode: carrier closed")

// NewSessionCarrier starts a carrier for one Replication. It registers a
// session-close hook, so a session Replication drops is forgotten here too.
// Close stops its worker (attach it to the Node, which closes it).
func NewSessionCarrier(c CarrierConfig) (*SessionCarrier, error) {
	if c.Replication == nil {
		return nil, fmt.Errorf("normalnode: carrier without replication")
	}
	s := &SessionCarrier{repl: c.Replication, planner: c.Planner, observe: c.Observe, order: c.Order, links: map[fsapi.UUID]*carrierLink{},
		wake: make(chan struct{}, 1), done: make(chan struct{})}
	s.readCtx, s.stopReaders = context.WithCancel(context.Background())
	c.Replication.OnSessionClose(s.forget)
	go s.run()
	return s, nil
}

// Open binds a new session with an authenticated peer (Replication.Open),
// builds the local SessionManifest, registers the link and sends the
// manifest. The manifest exists before the link is registered (y25 review),
// so a peer manifest delivered as soon as the session is registered always
// finds both manifests' local half. Any earlier session of that peer node
// is closed by Replication and forgotten here.
func (s *SessionCarrier) Open(ctx context.Context, peer cluster.Identity, id fsapi.UUID, descriptor []byte, link Link) error {
	if link == nil {
		return fmt.Errorf("normalnode: session without a link")
	}
	if err := s.repl.Open(peer, id, descriptor); err != nil {
		return err
	}
	header, err := s.repl.sessionHeader(id)
	var manifest []byte
	if err == nil {
		manifest, err = s.repl.Manifest(id)
	}
	if err == nil {
		err = s.register(peer, header, link)
	}
	if err == nil {
		err = s.sendControl(ctx, header.Receiver, manifest, transport.Control)
	}
	if err != nil {
		s.repl.CloseSession(id)
	}
	return err
}

func (s *SessionCarrier) register(peer cluster.Identity, header record.ControlHeader, link Link) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrCarrierClosed
	}
	s.links[peer.Node] = &carrierLink{peer: peer, launch: header.Receiver, header: header, link: link}
	return nil
}

// forget drops a closed session's link and the messages that wait for its READY
// (the OnSessionClose hook) and closes the link when it can be closed (a
// SocketLink's sockets). It takes only the carrier's lock, and closes outside it.
func (s *SessionCarrier) forget(id record.UUID) {
	var gone []Link
	s.mu.Lock()
	delete(s.early, id)
	for node, l := range s.links {
		if l.header.Session == id {
			delete(s.links, node)
			gone = append(gone, l.link)
		}
	}
	s.mu.Unlock()
	for _, l := range gone {
		if c, ok := l.(io.Closer); ok {
			_ = c.Close()
		}
	}
}

// LastError returns the last refusal (one that closed a session, or a
// refused read), if any.
func (s *SessionCarrier) LastError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

// Settled reports that the inbox is empty and the worker is not dispatching.
func (s *SessionCarrier) Settled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.inbox) == 0 && len(s.own) == 0 && len(s.closing) == 0 && !s.busy && !s.orderDue
}

// Close stops the worker and the socket readers; queued messages are
// dropped and every later send or delivery is refused. Sessions opened with
// a caller's Link stay bound in Replication; a socket session (OpenSocket)
// is closed with its sockets when its readers stop.
func (s *SessionCarrier) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.inbox, s.early = nil, nil
	s.mu.Unlock()
	s.stopReaders()
	s.readers.Wait()
	s.signal()
	<-s.done
	return nil
}

func (s *SessionCarrier) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func newCorrelation() (fsapi.UUID, error) {
	var id fsapi.UUID
	_, err := rand.Read(id[:])
	return id, err
}
