package takeover

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func id(last byte) (u record.UUID) { u[0], u[15] = 1, last; return u }

func launch(node, life byte) record.Launch {
	return record.Launch{Node: id(node), Incarnation: id(life)}
}

const (
	nodeA, nodeB, nodeC = 2, 3, 4
	lifeA, lifeB, lifeC = 32, 33, 34
	volume, theCluster  = 5, 1
)

// world is an etcd with its first authority registered, and the two nodes that live.
type world struct {
	t         *testing.T
	etcd      *coord.Memory
	operator  *coord.MemoryClient
	policy    coord.Policy
	authority record.NormalAuthority
	hash      record.Hash
	mu        sync.Mutex
	nodes     map[record.UUID]*node
	asked     []asked
	ids       byte
	rights    func(*seat) EtcdClient // nil: the seat has its client all the time
	close     *CloseConfig           // of every seat that is taken after it was set
	excludes  func(*seat) *Exclusion // of each seat, in place of the one in close; nil for none
}

type asked struct {
	from    record.Launch
	attempt record.UUID
	step    uint16
	to      record.UUID
	digest  record.Hash
	promise []byte
}

// node is a participant as far as the controller sees one.
type node struct {
	facts Facts
	err   error                            // of its facts
	look  func(context.Context)            // before it says them, for as long as it takes
	reply func(participant.Request) any    // nil: it does what it is asked; else an error or a refusal
	onAsk func(participant.Request)        // before it answers
	keeps map[transition.Key]answerOfNode  // the first answer to a key
	seen  map[transition.Key]record.Launch // who asked
	bare  bool                             // no journal of it has a frame
	shut  record.UUID                      // the attempt whose promise closed its floor
}

type answerOfNode struct {
	digest record.Hash
	raw    []byte
}

func newWorld(t *testing.T) *world {
	t.Helper()
	etcd, err := coord.NewMemory(id(theCluster))
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, etcd: etcd, nodes: map[record.UUID]*node{}, ids: 100}
	w.operator = w.connect(coord.Operator)
	all := []record.UUID{id(nodeA), id(nodeB), id(nodeC)}
	history := cluster.History{Generation: id(6), Configuration: id(7), Epoch: 1, CoordinatorTerm: 1}
	w.policy = coord.Policy{Format: 1, Mode: coord.Normal, Registry: cluster.Config{Cluster: id(theCluster), Revision: 1, Volumes: []cluster.Volume{{ID: id(volume), History: history,
		Members: []cluster.Member{{Node: all[0], Role: cluster.Primary}, {Node: all[1], Role: cluster.Sync}, {Node: all[2], Role: cluster.Async}}}}}}
	for i, n := range all {
		w.policy.Registry.Nodes = append(w.policy.Registry.Nodes, cluster.Node{ID: n, Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)})}})
	}
	w.authority = record.NormalAuthority{Cluster: id(theCluster), Registry: id(21), RegistryRevision: 1, RecoveryGeneration: id(6), Closure: id(23), ManifestVersion: 1, Admitted: all,
		Volumes:   []record.NormalVolume{{Volume: id(volume), Generation: id(24), Configuration: id(7), Epoch: 1, Replicas: all}},
		Sequencer: launch(nodeA, lifeA), OwnerPartner: launch(nodeB, lifeB), FenceLineage: []record.Hash{{1}}}
	if w.hash, err = record.NormalAuthorityHash(w.authority); err != nil {
		t.Fatal(err)
	}
	if _, err := coord.RegisterFirst(t.Context(), w.operator.Client, w.connect(coord.Controller).Client, w.policy, coord.First{Volume: id(volume), History: history,
		Authority: hex.EncodeToString(w.hash[:]), Lineage: []string{hex.EncodeToString(make([]byte, 32))}, Sequencer: coord.Launch(w.authority.Sequencer), Partner: coord.Launch(w.authority.OwnerPartner)}); err != nil {
		t.Fatal(err)
	}
	for _, by := range []record.Launch{launch(nodeB, lifeB), launch(nodeC, lifeC)} {
		w.nodes[by.Node] = &node{keeps: map[transition.Key]answerOfNode{}, seen: map[transition.Key]record.Launch{},
			facts: Facts{By: by, Authority: w.authority, Members: []record.UUID{id(volume)}, Room: true, Gate: true, Asks: record.AsksLast, Etcd: 7, Registry: 1, Epoch: 1, Term: 1}}
	}
	return w
}

func (w *world) connect(c coord.Capability) *coord.MemoryClient {
	w.t.Helper()
	m, err := w.etcd.Connect(c)
	if err != nil {
		w.t.Fatal(err)
	}
	return m
}

func (w *world) command() Command {
	return Command{Volume: id(volume), LostNode: id(nodeA), Authority: w.hash, OnB: true}
}

// facts is what a node says; it has to be a copy, as the test may change it.
func (w *world) facts(ctx context.Context, n record.UUID) (Facts, error) {
	w.mu.Lock()
	if x := w.nodes[n]; x != nil && x.look != nil {
		look := x.look
		w.mu.Unlock()
		look(ctx)
		w.mu.Lock()
	}
	defer w.mu.Unlock()
	x := w.nodes[n]
	if x == nil {
		return Facts{}, errors.New("no such node")
	}
	f := x.facts
	f.Answered = slices.Clone(f.Answered)
	f.Blocks = slices.Clone(f.Blocks)
	if x.shut.Valid() && !slices.Contains(f.Answered, x.shut) { // as a real node (normalnode, factsShut)
		f.Blocks = append(f.Blocks, Line{Name: BlockStopped, Reason: "CLOSED"})
	}
	return f, x.err
}

// digest names a request as participant does. A wrong one is refused by the asker.
func digest(r participant.Request) record.Hash {
	b := append([]byte("hfs-takeover-request\x00"), r.Cluster[:]...)
	b = append(b, r.Key.Attempt[:]...)
	b = append(binary.BigEndian.AppendUint16(b, r.Key.Code), r.Key.Instance[:]...)
	b = append(append(b, r.To.Node[:]...), r.To.Incarnation[:]...)
	b = binary.BigEndian.AppendUint32(append(b, byte(r.Trigger)), uint32(len(r.Closes)))
	for _, c := range r.Closes {
		b = append(binary.BigEndian.AppendUint32(append(b, c.Predecessor[:]...), uint32(len(c.Promise))), c.Promise...)
	}
	return sha256.Sum256(b)
}

// ask is the door of a node. Whoever is not the controller of a reserved attempt gets here never.
func (w *world) ask(from record.Launch, r participant.Request) (any, record.Launch) {
	w.mu.Lock()
	n := w.nodes[r.To.Node]
	w.asked = append(w.asked, asked{from, r.Key.Attempt, r.Key.Code, r.To.Node, digest(r), r.Closes[0].Promise})
	onAsk := n.onAsk
	w.mu.Unlock()
	reader := w.connect(coord.Daemon)
	if rec, err := reader.GetAttempt(context.Background(), r.Key.Attempt); err == nil && record.Launch(rec.Attempt.Controller) != from {
		w.t.Errorf("node %v asks for the attempt of %v", from, rec.Attempt.Controller)
	} else if errors.Is(err, coord.ErrNotFound) {
		w.t.Errorf("an ask for attempt %v, which etcd does not have", r.Key.Attempt)
	}
	if onAsk != nil {
		onAsk(r)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if n.reply != nil {
		if out := n.reply(r); out != nil {
			return out, n.facts.By
		}
	}
	return n.answer(w.t, r), n.facts.By
}

func (n *node) answer(t *testing.T, r participant.Request) []byte {
	if old, ok := n.keeps[r.Key]; ok {
		if old.digest != digest(r) {
			t.Errorf("step %d: other bytes under an answered key", r.Key.Code)
		}
		return old.raw
	}
	res := participant.Result{Predecessor: r.Closes[0].Predecessor, Outcome: participant.Done}
	if r.Key.Code == participant.StepPreserve {
		res.RAM = participant.RAMEmpty
	}
	if sendsPromise(r.Key.Code) {
		n.promise(t, r, &res)
	}
	raw, err := participant.EncodeAnswer(participant.Answer{Cluster: r.Cluster, Key: r.Key, Launch: r.To, Request: digest(r), Results: []participant.Result{res}})
	if err != nil {
		t.Error(err)
	}
	n.keeps[r.Key] = answerOfNode{digest(r), raw}
	if !slices.Contains(n.facts.Answered, r.Key.Attempt) {
		n.facts.Answered = append(n.facts.Answered, r.Key.Attempt)
	}
	return raw
}

// promise is C1 and C2 at the node, with the floor of its facts.
func (n *node) promise(t *testing.T, r participant.Request, res *participant.Result) {
	res.Promise = r.Closes[0].Promise
	p, err := record.DecodeTransitionPromise(res.Promise)
	if err != nil {
		t.Error(err)
	}
	if p.Epoch < n.facts.Epoch || p.Term < n.facts.Term || r.Key.Code == participant.StepPromise && p.Epoch == n.facts.Epoch {
		res.Outcome, res.Epoch, res.Term = participant.Superseded, n.facts.Epoch, n.facts.Term
		return
	}
	n.facts.Epoch, n.facts.Term, n.shut = p.Epoch, p.Term, p.Transition
	if r.Key.Code == participant.StepPromise {
		return
	}
	for _, k := range participant.Rights(n.facts.Authority, p.PredecessorAuthority, r.To) {
		res.Rights = append(res.Rights, participant.Right{Kind: k.Kind})
	}
	if res.LastState = participant.NoLast; !n.bare {
		last := frame(r.To, record.NormalResultKind, 9)
		res.LastState, res.Last = participant.HasLast, &last
	}
}

// frame is one of a launch's journal, of the volume.
func frame(by record.Launch, kind uint16, sequence uint64) record.NormalRef {
	return record.NormalRef{Stream: record.OriginStream{Cluster: id(theCluster), Volume: id(volume), Generation: id(24), Configuration: id(7), Epoch: 1, Origin: by.Node, Journal: by.Incarnation},
		Sequence: sequence, Creator: by, Kind: kind, SHA256: record.Hash{byte(sequence), 7}}
}

// carrier is a takeover session with a node.
type carrier struct {
	w    *world
	ends participant.Ends
	head record.ControlHeader
	ask  record.StepAsk
}

func (c *carrier) Send(_ context.Context, a record.Hash, closure record.UUID, q any) error {
	c.head = record.ControlHeader{Authority: a, Closure: closure, Session: c.ends.Session, Sender: c.ends.Peer, Receiver: c.ends.Self}
	c.ask = q.(record.StepAsk)
	return nil
}

func (c *carrier) Receive(context.Context) (record.NormalControl, error) {
	q := c.ask
	r := participant.Request{Cluster: c.ends.Cluster, Key: transition.Key{Attempt: q.Attempt, Code: q.Step, Instance: q.To.Node}, To: q.To, Trigger: transition.Trigger(q.Trigger)}
	for _, x := range q.Closes {
		r.Closes = append(r.Closes, participant.Close{Predecessor: x.Predecessor, Promise: x.Promise})
	}
	out, _ := c.w.ask(c.ends.Self, r)
	switch x := out.(type) {
	case []byte:
		return record.NormalControl{Header: c.head, Payload: record.StepAnswer{Ask: q.Ask, Answer: x}}, nil
	case record.StepRefusal:
		x.Ask, x.Attempt, x.Step = q.Ask, q.Attempt, q.Step
		if x.Verdict == record.StepNever {
			x.Predecessor = q.Closes[0].Predecessor
		}
		return record.NormalControl{Header: c.head, Payload: x}, nil
	}
	return record.NormalControl{}, out.(error)
}

func (c *carrier) Close() error          { return nil }
func (c *carrier) Done() <-chan struct{} { return nil }

// client is etcd as a controller sees it, with a hook around each call.
type client struct {
	*coord.MemoryClient
	before func(call string)
	// reserve, when set, stands for the transaction.
	reserve  func(context.Context, coord.ReserveRequest) (coord.AttemptRecord, error)
	activate func(context.Context, coord.ActivateRequest) (coord.ActivatedClosure, error) // so too
	// bend changes what a read gives.
	bend func(*coord.Observation, *coord.ReservationRecord)
}

func (c *client) did(call string) {
	if c.before != nil {
		c.before(call)
	}
}

func (c *client) GetPolicy(ctx context.Context) (coord.Snapshot, error) {
	c.did("policy")
	return c.MemoryClient.GetPolicy(ctx)
}

func (c *client) Observe(ctx context.Context, v record.UUID) (coord.Observation, error) {
	c.did("observe")
	o, err := c.MemoryClient.Observe(ctx, v)
	if c.bend != nil {
		c.bend(&o, &coord.ReservationRecord{})
	}
	return o, err
}

func (c *client) GetReservation(ctx context.Context, v record.UUID) (coord.ReservationRecord, error) {
	c.did("reservation")
	r, err := c.MemoryClient.GetReservation(ctx, v)
	if c.bend != nil {
		c.bend(&coord.Observation{}, &r)
	}
	return r, err
}

func (c *client) GetAttempt(ctx context.Context, a record.UUID) (coord.AttemptRecord, error) {
	c.did("attempt")
	return c.MemoryClient.GetAttempt(ctx, a)
}

func (c *client) Reserve(ctx context.Context, r coord.ReserveRequest) (coord.AttemptRecord, error) {
	c.did("reserve")
	if c.reserve != nil {
		return c.reserve(ctx, r)
	}
	return c.MemoryClient.Reserve(ctx, r)
}

func (c *client) Activate(ctx context.Context, q coord.ActivateRequest) (coord.ActivatedClosure, error) {
	c.did("activate")
	if c.activate != nil {
		return c.activate(ctx, q)
	}
	return c.MemoryClient.Activate(ctx, q)
}

// clock does not let anybody wait. onWait sees each wait of an attempt.
type clock struct {
	mu     sync.Mutex
	waits  int
	onWait func(n int)
	round  time.Duration
	stuck  bool // no wait ends any more
}

type timer chan time.Time

func (t timer) C() <-chan time.Time { return t }
func (timer) Stop() bool            { return true }

func (c *clock) Now() time.Time { return time.Now() }
func (c *clock) NewTimer(time.Duration) transport.Timer {
	c.mu.Lock()
	c.waits++
	n, do := c.waits, c.onWait
	c.mu.Unlock()
	if do != nil {
		do(n)
	}
	t := make(timer, 1)
	if !c.stuck {
		t <- time.Now()
	}
	return t
}

func (c *clock) WithTimeout(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
	c.mu.Lock()
	round := c.round
	c.mu.Unlock()
	return context.WithTimeout(ctx, max(round, 0)+map[bool]time.Duration{true: time.Minute}[round == 0])
}

// rounds sets how long one round lasts. A question to the node that is given up can still run when a command is over (asksLost), and looks here.
func (c *clock) rounds(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.round = d
}

// seat is one launch of a controller.
type seat struct {
	*Controller
	w         *world
	self      record.Launch
	disk      *vfstest.Cut
	client    *client
	clock     *clock
	asks      *participant.AskStore
	emergency error
	looks     int // how often it was asked for one
	atLook    int // when there is one, 0 for never
	hangs     func(context.Context)
	forgot    []record.UUID // what Config.Forgot heard
}

func newDisk(t *testing.T, seed uint64, data, names vfs.LossMode) *vfstest.Cut {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: data, NamespaceLoss: names})
	if err != nil {
		t.Fatal(err)
	}
	return &vfstest.Cut{Simulator: sim, Left: -1}
}

// sit starts a controller. It is an error only if a log cannot be opened.
func (w *world) sit(self record.Launch, disk *vfstest.Cut) *seat {
	w.t.Helper()
	s, err := w.open(w.t.Context(), self, disk, disk, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

// open is sit with an error. The controller sees disk through root.
func (w *world) open(ctx context.Context, self record.Launch, disk *vfstest.Cut, root participant.Root, progress func(Stand)) (*seat, error) {
	s := &seat{w: w, self: self, disk: disk, client: &client{MemoryClient: w.connect(coord.Controller)}, clock: &clock{}}
	var err error
	if s.asks, err = participant.OpenAskStore(ctx, root, id(theCluster), self); err != nil {
		return nil, err
	}
	attempts, err := transition.NewStore(root, id(theCluster))
	if err != nil {
		return nil, err
	}
	etcd := EtcdClient(s.client)
	if w.rights != nil {
		etcd = w.rights(s)
	}
	s.Controller, err = New(Config{Close: s.closes(), Facts: w.facts, Etcd: etcd, Attempts: attempts, Asks: s.asks, Clock: s.clock, Progress: progress,
		Forgot: func(a record.UUID) { s.forgot = append(s.forgot, a) },
		Emergency: func(ctx context.Context) error {
			if s.hangs != nil {
				s.hangs(ctx)
				return nil // it may be one that was left behind: it counts nowhere
			}
			if s.looks++; s.looks == s.atLook {
				s.emergency = errors.New("a fork")
			}
			return s.emergency
		},
		NewID: func() (record.UUID, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.ids++
			return id(w.ids), nil
		},
		Ask: participant.AskConfig{Cluster: id(theCluster), Self: self, Revision: w.nodes[self.Node].facts.Registry, Timeout: time.Minute,
			Dial: func(_ context.Context, to record.UUID) (participant.Ends, participant.Carrier, error) {
				w.mu.Lock()
				defer w.mu.Unlock()
				e := participant.Ends{Cluster: id(theCluster), Session: id(99), Self: self, Peer: w.nodes[to].facts.By}
				return e, &carrier{w: w, ends: e}, nil
			},
			AskSelf: func(_ context.Context, r participant.Request) (participant.Response, error) {
				out, by := w.ask(self, r)
				if err, ok := out.(error); ok {
					return participant.Response{}, err
				}
				return participant.Response{By: by, Answer: out.([]byte)}, nil
			}}})
	return s, err
}

func (s *seat) closes() *CloseConfig {
	if s.w.excludes == nil {
		return s.w.close
	}
	return &CloseConfig{Selected: s.w.close.Selected, Exclusion: s.w.excludes(s)}
}

func (w *world) atB() *seat { return w.sit(launch(nodeB, lifeB), newDisk(w.t, 1, vfs.Lose, vfs.Lose)) }
func (w *world) atC() *seat { return w.sit(launch(nodeC, lifeC), newDisk(w.t, 2, vfs.Lose, vfs.Lose)) }

func (s *seat) start(cmd Command) *Attempt {
	s.w.t.Helper()
	a, err := s.Start(s.w.t.Context(), cmd)
	if err != nil {
		s.w.t.Fatal(err)
	}
	return a
}

func (s *seat) run(a *Attempt) string {
	s.w.t.Helper()
	at, err := a.Run(s.w.t.Context())
	if err != nil {
		s.w.t.Fatal(err)
	}
	if at.Attempt != a.ID() || !at.Over {
		s.w.t.Fatalf("%+v", at)
	}
	return at.Name()
}

// names are those of a refusal, nil if err is none.
func names(err error) (out []string) {
	var r *Refused
	if errors.As(err, &r) {
		for _, l := range r.Lines {
			out = append(out, l.Name)
		}
	}
	return out
}

// reservedBy is the attempt that has the volume in etcd.
func (w *world) reservedBy() (record.UUID, uint64) {
	w.t.Helper()
	r, err := w.connect(coord.Daemon).GetReservation(w.t.Context(), id(volume))
	if errors.Is(err, coord.ErrNotFound) {
		return record.UUID{}, 0
	}
	if err != nil {
		w.t.Fatal(err)
	}
	return r.Reservation.Attempt, r.Reservation.History.Epoch
}

// steps are the asks of an attempt, in their order.
func (w *world) steps(attempt record.UUID) (out []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, a := range w.asked {
		if a.attempt == attempt {
			out = append(out, fmt.Sprintf("%d@%d", a.step, a.to[15]))
		}
	}
	return out
}
