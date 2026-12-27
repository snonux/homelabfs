package sequencer_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"maps"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/orderwire"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// crashWorld is a closure whose nodes crash and restart during runs over the wire (r15
// slice 4d-3). Real are the Machine, the phase engine and its three roles, each node's
// SessionCarrier with the Authorizer, and one segment journal for each node, volume and
// epoch, which both roles of a node share, A's grants included. The network holds each
// message until the test lets it through, so a crash can come between any two.
type crashWorld struct {
	t         *testing.T
	authority record.NormalAuthority
	base      uint64
	recovered *origintxn.Recovered                                                         // of the present authority, or nil
	ownWrites bool                                                                         // RecoverInput.OwnWrites of the next takeover
	unheard   bool                                                                         // PUBLISHED of the next ordinary writes does not go out
	others    bool                                                                         // and its OthersWrites
	fresh     func(*sequencer.Machine, origintxn.RecoverInput, *origintxn.Recovered) error // before anything is submitted to a successor's Machine
	evidence  origintxn.RecoverInput                                                       // of the last takeover
	nodes     [5]*crashNode
	f         *fixture // of the present authority: view, planner, budget, frames
	machine   *sequencer.Machine
	seq       *origintxn.Sequencer
	plans     *crashPlanner
	session   fsapi.SessionID
	ids       byte // of launches
	ops, sess int  // operations and sessions
	written   uint64

	mu    sync.Mutex
	queue []func() // messages under way, each delivers itself

	lineage  []record.NormalAuthority
	baseline record.Hash
	ended    []record.Launch
	equiv    []origintxn.Equivalent
	requests map[uint64]origintxn.Request
	told     map[uint64]origintxn.Reply
	seen     []uint64 // what a reader saw, in order
	highest  uint64   // generation
	limits   segment.OriginLimits
	gates    func() (origintxn.Gate, error) // nil: one that takes all
	domains  []logicalview.Domain           // of A's view
	gate     origintxn.Gate
	now      func() time.Time
	served   *crashService // A's service in place of the bare engine, or nil
}

const (
	inA = iota
	inB
	inO1
	inO2
	inC // a replica that takes no part
)

// crashNode is one node: a disk that stays, and a launch that does not.
type crashNode struct {
	w        *crashWorld
	at       int
	launch   record.Launch
	disk     *crashDisk
	down     bool
	mu       sync.Mutex // the one lock of the node's roles, A's stream lock
	repl     *normalnode.Replication
	carrier  *normalnode.SessionCarrier
	end      *atomic.Pointer[orderwire.End]
	sources  map[record.OriginStream]*segment.OriginSource
	streams  *origintxn.Streams
	origin   *origintxn.Origin
	memory   *origintxn.Memory  // of A
	partner  *origintxn.Partner // of B
	partners *origintxn.Partners
	failed   []error // of its roles
	refused  error   // why its journals do not open again: the next authority does without them
}

// crashDisk is a disk that can crash, or a real one, with a sync that can fail.
type crashDisk struct {
	segment.Backend
	sim  *vfs.Simulator
	fail int // the sync that fails, counted from now; 0: none
	hit  bool
}

var errSync = errors.New("this sync failed")

func (d *crashDisk) synced() error {
	if d.fail > 0 {
		if d.fail--; d.fail == 0 {
			d.hit = true
			return errSync
		}
	}
	return nil
}

func (d *crashDisk) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := d.Backend.Open(ctx, name, flag, perm)
	return crashFile{f, d}, err
}

func (d *crashDisk) SyncDir(ctx context.Context, name string) error {
	return errors.Join(d.synced(), d.Backend.SyncDir(ctx, name))
}

type crashFile struct {
	vfs.File
	d *crashDisk
}

func (f crashFile) Stat(ctx context.Context) (vfs.Info, error) { return f.File.(vfs.Statter).Stat(ctx) }

func (f crashFile) Sync(ctx context.Context) error {
	if err := f.d.synced(); err != nil {
		return err // nothing is known of what was written
	}
	return f.File.Sync(ctx)
}

func (f crashFile) DataSync(ctx context.Context) error {
	if err := f.d.synced(); err != nil {
		return err
	}
	return f.File.DataSync(ctx)
}

// journalLog is an origin's Log over streams whose Placer synced each frame already.
type journalLog struct{}

func (journalLog) Append([]byte) error { return nil }
func (journalLog) Sync() error         { return nil }

func newCrashWorld(t *testing.T, disk func(at int) *crashDisk) *crashWorld {
	t.Helper()
	return newCrashWorldWith(t, disk, func(*crashWorld) {})
}

func newCrashWorldWith(t *testing.T, disk func(at int) *crashDisk, with func(*crashWorld)) *crashWorld {
	t.Helper()
	w := &crashWorld{t: t, baseline: sha256.Sum256([]byte("baseline")), requests: map[uint64]origintxn.Request{}, told: map[uint64]origintxn.Reply{},
		session: fsapi.SessionID{Principal: fsapi.Principal{Realm: uid(60), Subject: "u"}, Anchor: volume, Nonce: uid(61)}, limits: segment.OriginLimits{Instance: crashLimits, Instances: 8}, now: time.Now}
	with(w)
	for i := range w.nodes {
		n := &crashNode{w: w, at: i, disk: disk(i), launch: record.Launch{Node: uid(byte(20 + i))}}
		w.nodes[i] = n
		n.boot()
	}
	a := newAuthority()
	a.Admitted = nil
	for _, n := range w.nodes {
		a.Admitted = append(a.Admitted, n.launch.Node)
	}
	a.Volumes[0].Replicas = []fsapi.UUID{a.Admitted[inA], a.Admitted[inB], a.Admitted[inC]}
	v := a.Volumes[0]
	v.Volume = second
	a.Volumes = append(a.Volumes, v)
	a.Sequencer, a.OwnerPartner = w.nodes[inA].launch, w.nodes[inB].launch
	w.install(a, nil)
	return w
}

// simulated is a disk that loses at a crash what was not synced, or keeps it, by its seed.
func simulated(t *testing.T, seed uint64, loss vfs.LossMode) func(int) *crashDisk {
	return func(at int) *crashDisk {
		s, err := vfs.NewSimulator(vfs.Config{Seed: seed + uint64(at), DataLoss: loss, NamespaceLoss: loss})
		if err != nil {
			t.Fatal(err)
		}
		return &crashDisk{Backend: s, sim: s}
	}
}

// boot starts a node with empty RAM as a new launch.
func (n *crashNode) boot() {
	w := n.w
	w.t.Helper()
	w.ids++
	n.launch.Incarnation = uid(w.ids)
	n.launch.Incarnation[0] = 0xc0
	n.down, n.sources, n.memory, n.partner, n.partners = false, map[record.OriginStream]*segment.OriginSource{}, nil, nil, &origintxn.Partners{}
	var err error
	if n.repl, err = normalnode.NewReplication(n.launch, noCoverage{}); err != nil {
		w.t.Fatal(err)
	}
	n.repl.Authorizer().AdmitOneOrder()
	end := &atomic.Pointer[orderwire.End]{}
	n.end = end
	if n.carrier, err = normalnode.NewSessionCarrier(normalnode.CarrierConfig{Replication: n.repl, Order: end.Load}); err != nil {
		w.t.Fatal(err)
	}
	c := n.carrier
	w.t.Cleanup(func() { _ = c.Close() })
	n.streams = origintxn.NewPlacedStreams(n.launch, w.journal, n.place)
	n.origin = origintxn.NewOrigin(n.streams, journalLog{})
}

type noCoverage struct{}

func (noCoverage) Coverage(record.Launch) (normalnode.Coverage, error) {
	return normalnode.Coverage{}, nil
}

// journal is a node's stream under the present authority.
func (w *crashWorld) journal(node, v record.UUID) record.OriginStream {
	return streamUnder(w.authority, node, v)
}

func streamUnder(a record.NormalAuthority, node, v record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: a.Cluster, Volume: v, Generation: a.Volumes[0].Generation, Configuration: a.Volumes[0].Configuration, Epoch: a.Volumes[0].Epoch, Origin: node, Journal: uid(50 + node[15])}
}

// crashLimits bound each journal.
var crashLimits = segment.Limits{Segments: 512, Bytes: 8 << 20}

// source opens the node's journal, which reads and verifies all that is on the disk. One
// that a power cut left torn opens as in the daemon (setAside).
func (n *crashNode) source(s record.OriginStream) (*segment.OriginSource, error) {
	if src := n.sources[s]; src != nil {
		return src, nil
	}
	open := func() (*normalnode.SharedJournal, error) {
		return normalnode.NewSharedJournals(n.disk, n.w.limits).Journal(context.Background(), s)
	}
	j, err := open()
	if err != nil {
		if err = n.setAside(s, err); err == nil {
			j, err = open()
		}
	}
	if err != nil {
		return nil, err
	}
	n.sources[s] = j.OriginSource
	if err := n.sources[s].ReserveRelease(context.Background(), []record.UUID{}); err != nil {
		return nil, err
	}
	return n.sources[s], nil
}

// place is the origintxn.Placer of a node. A's goes through its Machine, as its
// certificates and acceptances do; that of another node writes its journal.
func (n *crashNode) place(v record.UUID, encode origintxn.Encode) error {
	if n.launch == n.w.authority.Sequencer {
		return n.w.machine.PlaceFrame(v, encode)
	}
	src, err := n.source(n.w.journal(n.launch.Node, v))
	if err != nil {
		return err
	}
	raw, _, err := encode(src.Next())
	if err != nil {
		return err
	}
	_, err = src.Append(context.Background(), raw)
	return err
}

// install gives every node the authority, and A its Machine and engine: a new chain, or a
// successor of what r recovered.
func (w *crashWorld) install(a record.NormalAuthority, r *origintxn.Recovered) {
	w.t.Helper()
	if err := w.tryInstall(a, r); err != nil {
		w.t.Fatal(err)
	}
}

func (w *crashWorld) tryInstall(a record.NormalAuthority, r *origintxn.Recovered) error {
	w.t.Helper()
	for _, n := range w.nodes { // what a worker still sends belongs to the old authority
		if !n.down {
			n.idle()
		}
	}
	w.mu.Lock()
	w.queue = nil
	w.mu.Unlock()
	w.authority = a
	w.lineage, w.recovered = append(w.lineage, a), r
	limits := logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 32, Claims: 32, Handles: 8, Readers: 4, Dependencies: 32, Identities: 64}
	alone, snapshot := a, baseline()
	alone.Volumes = a.Volumes[:1]
	snapshot.Image.Position.Epoch = a.Volumes[0].Epoch
	w.f = newFixtureUnder(w.t, alone, snapshot, limits, w.domains...)
	n, b := w.node(a.Sequencer), w.node(a.OwnerPartner)
	var view sequencer.View = headView{w.f.view}
	if w.served != nil {
		w.served.see(a)
		view = w.f.view
	}
	ledgers := map[record.UUID]sequencer.Ledger{}
	for _, v := range []record.UUID{volume, second} {
		src, err := n.source(w.journal(n.launch.Node, v))
		if err != nil {
			return err
		}
		l, err := sequencer.NewSharedStreamAllocator(w.journal(n.launch.Node, v), src.Next, src)
		if err != nil {
			return err
		}
		ledgers[v] = l
	}
	_, err := sequencer.NewJoined(w.t, sequencer.Config{Authority: a, Closure: "closure", Stream: w.journal(n.launch.Node, volume), Baseline: w.baseline,
		Planner: w.f.planner, View: view, Verifier: allow{}, Ledger: ledgers[volume], Frames: w.f.flaky, Network: w.f.net, Budget: w.f.budget}, sequencer.RunInputs{Ledgers: map[record.UUID]sequencer.Ledger{second: ledgers[second]}, Base: w.base, Certificates: n, Stop: func(map[record.UUID]uint64) {}, Now: w.now},
		func(m *sequencer.Machine) error {
			w.machine = m
			if w.fresh != nil && r != nil {
				if err := w.fresh(m, w.evidence, r); err != nil {
					return err
				}
			}
			return w.over(a, r, n, b)
		})
	if err != nil {
		return err
	}
	for _, x := range w.nodes {
		if x != n && !x.down {
			w.connect(n, x)
		}
	}
	return nil
}

// over builds what goes over the Machine: the roles of A and B, each node's End and the engine.
func (w *crashWorld) over(a record.NormalAuthority, r *origintxn.Recovered, n, b *crashNode) error {
	order, err := memory.NewOneOrder(n.launch, a, w.baseline, w.machine.Last)
	if err != nil {
		return err
	}
	n.memory = origintxn.NewMemory(n.streams, a)
	if err := n.memory.Share(order, w.baseline); err != nil {
		return err
	}
	room := admission.Resources{Bytes: 64 << 20, Operations: 4096, OwnerRAM: 64 << 20, Dependencies: 64 << 20}
	copies := func(node, v record.UUID) record.OriginStream { // B's acceptances are RAM and have positions of their own
		s := w.journal(node, v)
		s.Journal[0] = 0x77
		return s
	}
	if b.partner, err = b.partners.New(origintxn.NewStreams(b.launch, copies), memory.Config{Self: b.launch, Authority: a, Baseline: w.baseline,
		Limits: admission.Limits{Global: room, PerPeer: room, PerVolume: room}, Stream: mStream{w.f, b.launch}}, bytes.NewReader(bytes.Repeat([]byte{w.ids}, 16)),
		func(origintxn.OrderKnown) { b.carrier.TellOrder() }); err != nil {
		return err
	}
	for _, x := range w.nodes {
		if !x.down {
			x.join()
		}
	}
	w.plans = &crashPlanner{renames: &renames{}}
	w.gate = &gate{}
	if w.gates != nil {
		if w.gate, err = w.gates(); err != nil {
			return err
		}
	}
	if w.served != nil {
		return w.served.build(a, n)
	}
	cfg := origintxn.Config{Authority: a, Streams: n.streams, Journals: w.journal, Baseline: w.baseline, Planner: w.plans,
		Domains: []origintxn.Domain{{ID: uid(81), Kind: record.TxnDomainReader}, {ID: uid(82), Kind: record.TxnDomainCache}}, Order: w.machine, Gate: w.gate}
	if r == nil {
		w.seq, err = origintxn.NewSequencer(cfg)
	} else {
		for _, t := range r.Visible() {
			w.plans.visible = append(w.plans.visible, t.ID.Request.Number)
		}
		for _, op := range r.Operations() {
			n.origin.Own(op)
		}
		w.seq, err = origintxn.NewSuccessor(cfg, r)
	}
	return err
}

// Certificate reads A's own journal back.
func (n *crashNode) Certificate(ref record.NormalRef) ([]byte, error) {
	src, err := n.source(ref.Stream)
	if err != nil {
		return nil, err
	}
	return src.Read(context.Background(), ref)
}

// join installs the present authority on a node and gives it its End.
func (n *crashNode) join() {
	w := n.w
	w.t.Helper()
	if err := n.repl.Install(w.authority); err != nil {
		w.t.Fatal(err)
	}
	for _, x := range w.nodes {
		if x != n && x.launch != w.authority.Sequencer && x.launch != w.authority.OwnerPartner && x.launch.Node != w.authority.Sequencer.Node && x.launch.Node != w.authority.OwnerPartner.Node {
			if err := n.repl.ExpectIncarnation(x.launch); err != nil {
				w.t.Fatal(err)
			}
		}
	}
	c := orderwire.Config{Self: n.launch, Authority: w.authority, Deliver: func(_ context.Context, m origintxn.Message) error {
		return n.deliver(m)
	}}
	switch n.launch {
	case w.authority.Sequencer:
		c.Machine = w.machine
	case w.authority.OwnerPartner:
		c.Partner = n.partner
	}
	if c.Machine != nil || c.Partner != nil {
		c.Locked = func(_ context.Context, step func() error) error {
			n.mu.Lock()
			defer n.mu.Unlock()
			return step()
		}
	}
	end, err := orderwire.New(c)
	if err != nil {
		w.t.Fatal(err)
	}
	n.end.Store(end)
}

func (w *crashWorld) node(l record.Launch) *crashNode {
	for _, n := range w.nodes {
		if n.launch == l && !n.down {
			return n
		}
	}
	return nil
}

// crashLink is one side of a session.
type crashLink struct {
	w        *crashWorld
	from, to *crashNode
	launch   record.Launch // of to
	open     *bool
}

func (l crashLink) Connection(c transport.Class) (fsapi.UUID, error) {
	return uid(210 + byte(c)), nil
}

func (l crashLink) Send(_ context.Context, c transport.Class, wire []byte) error {
	wire = bytes.Clone(wire)
	l.w.post(func() {
		if !*l.open || l.to.down || l.to.launch != l.launch {
			return
		}
		_ = l.to.carrier.Deliver(c, wire) // refused: the session is gone
		l.to.idle()
	})
	return nil
}

func (w *crashWorld) post(f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.queue = append(w.queue, f)
}

// idle waits until the node's worker has done all that it got.
func (n *crashNode) idle() {
	for !n.carrier.Settled() {
		runtime.Gosched()
	}
}

// connect opens a new session, with all that its READY starts under way.
func (w *crashWorld) connect(a, b *crashNode) {
	w.t.Helper()
	w.sess++
	id, open := uid(byte(w.sess)), true
	id[1], id[2] = 0xe5, byte(w.sess>>8)
	for _, p := range [][2]*crashNode{{a, b}, {b, a}} {
		descriptor, err := p[1].repl.Authorizer().Advertise()
		if err != nil {
			w.t.Fatal(err)
		}
		if err := p[0].carrier.Open(w.t.Context(), w.identity(p[1]), id, descriptor, crashLink{w, p[0], p[1], p[1].launch, &open}); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *crashWorld) identity(n *crashNode) cluster.Identity {
	return cluster.Identity{Cluster: w.authority.Cluster, Node: n.launch.Node, Incarnation: n.launch.Incarnation}
}

// deliver takes the node's lock; A's service has it for its own.
func (n *crashNode) deliver(m origintxn.Message) error {
	if s := n.w.served; s != nil && n.launch == n.w.authority.Sequencer {
		return s.deliver(m)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.handle(m)
}

// handle is a node's phase roles, except B's memory, under its lock.
func (n *crashNode) handle(m origintxn.Message) error {
	w := n.w
	err := func() error {
		switch m.Kind {
		case origintxn.MsgDomain:
			return w.seq.AckDomain(m.ID.Request, m.Domain, sha256.Sum256(m.Domain[:]))
		case origintxn.MsgChoiceAccept, origintxn.MsgResultAccept:
			return w.seq.Handle(m)
		case origintxn.MsgChoice, origintxn.MsgResult:
			return n.memory.Handle(m)
		}
		if m.Kind == origintxn.MsgGrant && m.Memory {
			return n.memory.Handle(m)
		}
		return n.origin.Handle(m)
	}()
	if err != nil {
		n.failed = append(n.failed, err)
	}
	return nil // an error of a role does not end the session here: it is looked at by the test
}

// collect puts on the way what the roles have to say.
func (w *crashWorld) collect() {
	for _, n := range w.nodes {
		if n.down {
			continue
		}
		n.mu.Lock()
		out := n.origin.Outbox()
		if n.memory != nil {
			out = append(out, n.memory.Outbox()...)
		}
		if n.launch == w.authority.Sequencer && w.served == nil {
			out = append(out, w.seq.Outbox()...)
		}
		for _, m := range out {
			n.send(m)
		}
		n.mu.Unlock()
	}
}

func (n *crashNode) send(m origintxn.Message) {
	w := n.w
	if m.From != n.launch {
		return // of an authority before
	}
	if to := w.node(m.To); m.From == m.To || m.Kind == origintxn.MsgDomain || m.Kind == origintxn.MsgReply {
		if to == nil && m.Kind != origintxn.MsgDomain {
			return
		}
		w.post(func() { w.local(n, m) })
		return
	}
	_ = n.carrier.SendPhase(context.Background(), m) // without a session A sends it over the next one
}

// local delivers what stays on a node, and A's replies, which have no wire yet.
func (w *crashWorld) local(from *crashNode, m origintxn.Message) {
	if from.down || from.launch != m.From {
		return
	}
	to := from
	if m.Kind == origintxn.MsgReply {
		if to = w.node(m.To); to == nil {
			return
		}
		w.tell(*m.Reply)
	}
	_ = to.deliver(m)
}

// move lets one message through, or makes one step of the Machine; false: all is quiet.
func (w *crashWorld) move() bool {
	w.t.Helper()
	w.collect()
	w.mu.Lock()
	var next func()
	if len(w.queue) > 0 {
		next, w.queue = w.queue[0], w.queue[1:]
	}
	w.mu.Unlock()
	if next != nil {
		next()
		w.advance()
		w.observe()
		return true
	}
	a := w.node(w.authority.Sequencer)
	if a == nil {
		return false
	}
	a.mu.Lock()
	e, err := w.machine.Step(w.t.Context())
	a.mu.Unlock()
	w.advance()
	if err != nil && !errors.Is(err, sequencer.ErrPoisoned) {
		w.t.Fatal(err)
	}
	if err == nil && e.Kind == sequencer.Granted {
		w.ordinary()
	}
	w.collect()
	w.mu.Lock()
	defer w.mu.Unlock()
	return err == nil && (e.Kind == sequencer.Granted || e.Kind == sequencer.RunStarted || e.Kind == sequencer.Denied || len(w.queue) > 0)
}

func (w *crashWorld) advance() {
	if w.served != nil {
		w.served.service.Advance()
	} else if a := w.node(w.authority.Sequencer); a != nil {
		a.mu.Lock()
		w.seq.Advance()
		a.mu.Unlock()
	}
}

func (w *crashWorld) settle() {
	w.t.Helper()
	for range 100000 {
		if !w.move() {
			return
		}
	}
	w.t.Fatal("the closure does not settle")
}

func (w *crashWorld) op(o *crashNode) record.UUID {
	w.ops++
	id := uid(byte(w.ops))
	id[0], id[1] = 0xe0, byte(w.ops>>8)
	o.origin.Own(id)
	return id
}

// setup submits what the chain lacks of the session and the affinity.
func (w *crashWorld) setup(o *crashNode) {
	w.t.Helper()
	if err := w.seq.Together(func() error {
		if !w.seq.SessionOpen(w.session) {
			if err := w.seq.OpenSession(o.launch, w.op(o), w.session, record.Credentials{UID: 1000, GID: 1000}); err != nil {
				return err
			}
		}
		if w.seq.AffinityOpen() {
			return nil
		}
		return w.seq.PublishAffinity(o.launch, []record.UUID{w.op(o), w.op(o)})
	}); err != nil {
		w.t.Fatal(err)
	}
}

// rename submits request number, or sends it again, through o.
func (w *crashWorld) rename(o *crashNode, number uint64) {
	view := uid(55)
	r := origintxn.Request{Origin: o.launch, Session: uid(byte(220 + o.at)), Operation: w.op(o), Credentials: record.Credentials{UID: 1000, GID: 1000},
		Original: record.OriginalRequest{Version: 1, ID: record.RequestID{Session: w.session, Number: number}, Operation: 1, Replacement: 1,
			Source: record.Endpoint{Volume: volume, View: view, Components: []string{"a"}}, Destination: record.Endpoint{Volume: second, View: view, Components: []string{"b"}}}}
	w.requests[number] = r
	w.seq.Execute(r)
}

// write submits an ordinary write of o, whose memory is A.
func (w *crashWorld) write(o *crashNode) record.UUID {
	w.t.Helper()
	w.written++
	claim := uid(byte(w.written))
	claim[0], claim[1] = 0xd0, byte(w.written>>8)
	wire := record.Request{Operation: claim, Origin: w.journal(o.launch.Node, volume), Credentials: record.Credentials{UID: owner.UID, GID: owner.GID, Groups: owner.Groups},
		Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: record.RequestID{Session: w.session, Number: 1000 + w.written}, NamespaceVolume: volume, View: uid(41)}}}
	c := truncate(int64(w.written))
	c.Mount = volume
	if err := w.machine.Submit(sequencer.Request{Wire: wire, Launch: o.launch, Command: c, Cred: owner}); err != nil {
		w.t.Fatal(err)
	}
	return claim
}

// ordinary carries the slot of a write to its end. Its frames go into the same journals as
// the phases', and its handshake is not on the wire: that one is tested elsewhere.
func (w *crashWorld) ordinary() {
	w.t.Helper()
	sent := w.f.net.sent[len(w.f.net.sent)-1]
	o, a := w.node(sent.to), w.node(w.authority.Sequencer)
	if o == nil {
		return // it stays open
	}
	ref, g := decodeGrant(w.t, sent.frame)
	put := func(n *crashNode, payload any) (out record.NormalRef, raw []byte) {
		if err := n.place(volume, func(at uint64) ([]byte, record.NormalRef, error) {
			out, raw = w.f.encode(w.journal(n.launch.Node, volume), n.launch, at, g.Operation, payload)
			return raw, out, nil
		}); err != nil {
			w.t.Fatal(err)
		}
		return out, raw
	}
	accept := func(phase uint8, target record.NormalRef) record.NormalRef {
		m := record.MemoryAcceptance{Grant: ref, Slot: g.Slot, Origin: g.Origin, Recipient: g.Recipient, Phase: phase, Target: target, Dependencies: []record.NormalRef{target}}
		if phase > 1 {
			m.DurableThrough = target.Sequence
		}
		out, _ := put(a, m)
		return out
	}
	covers := func(last record.NormalRef) []record.SourceCoverage {
		return []record.SourceCoverage{{Stream: last.Stream, Holder: o.launch, Through: last.Sequence, Last: last}}
	}
	fragment, _ := put(o, record.OriginFragment{GrantBytes: sent.frame})
	prepared := accept(1, ref)
	choice, _ := put(o, record.OriginChoice{Grant: ref, Slot: g.Slot, Choice: 1, Prepared: &prepared, Fragment: []record.NormalRef{fragment}})
	if err := w.machine.Choose(w.t.Context(), sequencer.Choice{Grant: ref, Choice: choice, Acceptance: accept(2, choice), Sources: covers(choice)}); err != nil {
		w.t.Fatal(err)
	}
	cut, err := record.NormalReference(w.f.net.last(w.t, "selected").frame)
	if err != nil {
		w.t.Fatal(err)
	}
	result, raw := put(o, record.NormalResult{Grant: ref, Selected: record.SelectedRef{Slot: g.Slot, Certificate: cut}, Value: g.Result})
	protected := sequencer.Protected{Result: raw, ResultAccept: accept(3, result), Sources: covers(result)}
	w.f.net.fail = w.unheard
	err = w.machine.Protect(w.t.Context(), protected)
	if w.f.net.fail = false; (err != nil) != w.unheard {
		w.t.Fatal(err)
	}
}

// crash ends a node: its RAM, its sessions and what its disk had not synced.
func (w *crashWorld) crash(n *crashNode) {
	w.t.Helper()
	if n.down {
		return
	}
	n.down = true
	w.ended = append(w.ended, n.launch)
	if err := n.carrier.Close(); err != nil {
		w.t.Fatal(err)
	}
	if n.disk.sim != nil {
		n.disk.sim.Crash()
	}
	n.disk.fail = 0
}

// frames reads all of a node's journals from its disk.
func (n *crashNode) frames() (out [][]byte, err error) {
	for _, a := range n.w.lineage {
		for _, v := range a.Volumes {
			src, err := n.source(streamUnder(a, n.launch.Node, v.Volume))
			if err != nil {
				return nil, err
			}
			c, err := src.Cursor(context.Background(), nil)
			if err != nil {
				return nil, err
			}
			for {
				raw, _, err := c.Next(context.Background())
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					return nil, err
				}
				out = append(out, bytes.Clone(raw))
			}
		}
	}
	return out, nil
}

// seal ends the present authority on every node that lives, and keeps what their memory
// held. A node whose journal does not go on is started again first, as an operator does.
func (w *crashWorld) seal() {
	w.t.Helper()
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, n := range w.nodes {
		if !n.down && slices.ContainsFunc(slices.Collect(maps.Values(n.sources)), func(s *segment.OriginSource) bool { return s.Err() != nil }) {
			w.crash(n)
		}
		if n.down {
			continue
		}
		n.origin.Seal(hash)
		m, admitted := n.memory, func(at int) bool { return w.nodes[at] != n }
		if n.launch == w.authority.OwnerPartner {
			m, admitted = n.partner.Phases(), func(at int) bool { return w.nodes[at].launch.Node == w.authority.Sequencer.Node }
		} else if n.launch != w.authority.Sequencer {
			continue
		}
		frames, err := m.Seal()
		if err != nil {
			w.ended = append(w.ended, n.launch)
			continue
		}
		for at, x := range w.nodes {
			if admitted(at) {
				w.equiv = append(w.equiv, origintxn.Equivalent{Authority: hash, Holder: n.launch, Missing: x.launch.Node, Frames: frames})
			}
		}
	}
}

// takeover seals the present authority, starts the nodes that are down, reads every disk,
// and installs the next authority with a as A and b as B. Its error is Recover's.
func (w *crashWorld) takeover(a, b int) error {
	w.t.Helper()
	w.seal()
	for _, n := range w.nodes {
		if n.down {
			n.boot()
		}
		n.failed = nil
	}
	in := origintxn.RecoverInput{Predecessors: slices.Clone(w.lineage), Successor: w.next(a, b), Baseline: sha256.Sum256([]byte("baseline")), Equivalents: slices.Clone(w.equiv), Gone: slices.Clone(w.ended), OwnWrites: w.ownWrites, OthersWrites: w.others}
	disks, highest := map[int][][]byte{}, uint64(0)
	for i, n := range w.nodes {
		if n.refused != nil {
			continue
		}
		frames, err := n.frames()
		if err != nil {
			w.t.Fatal(err)
		}
		disks[i] = frames
		in.Journals = append(in.Journals, origintxn.Journal{Node: n.launch.Node, Frames: frames})
	}
	for _, x := range w.lineage {
		for i, n := range w.nodes {
			if n.refused != nil {
				continue
			}
			witness, last := w.witness(x, n.launch.Node, disks[i])
			in.Witnesses = append(in.Witnesses, witness)
			if x.RegistryRevision == w.authority.RegistryRevision {
				highest = max(highest, last)
			}
		}
	}
	recover := origintxn.Recover
	if w.served != nil {
		recover = w.served.recover
	}
	r, err := recover(in)
	if err != nil {
		return err
	}
	w.base = max(w.base+highest, r.Generation()) // of any kind, resolved or not: never one too low, also without A's disk
	w.baseline, w.evidence = r.Baseline(), in
	return w.tryInstall(in.Successor, r)
}

func (w *crashWorld) next(a, b int) record.NormalAuthority {
	n := w.authority
	n.RegistryRevision++
	n.ManifestVersion++
	n.Volumes = slices.Clone(n.Volumes)
	for i := range n.Volumes {
		n.Volumes[i].Epoch++
	}
	n.Sequencer, n.OwnerPartner = w.nodes[a].launch, w.nodes[b].launch
	return n
}

// witness is what one sealed disk says about an authority, and the highest serial on it.
func (w *crashWorld) witness(a record.NormalAuthority, node record.UUID, frames [][]byte) (origintxn.Witness, uint64) {
	w.t.Helper()
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		w.t.Fatal(err)
	}
	x, highest := origintxn.Witness{Authority: hash, Disk: selection.Disk{Node: node}}, uint64(0)
	for _, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err != nil {
			w.t.Fatal(err)
		}
		if ref.Stream.Epoch != a.Volumes[0].Epoch {
			continue
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			w.t.Fatal(err)
		}
		i := slices.IndexFunc(x.Disk.Ends, func(e selection.End) bool { return e.Stream == ref.Stream })
		if i < 0 {
			i = len(x.Disk.Ends)
			x.Disk.Ends = append(x.Disk.Ends, selection.End{Stream: ref.Stream, First: 1, Frames: map[uint64]record.NormalRef{}})
		}
		e := &x.Disk.Ends[i]
		e.Through, e.Frames[ref.Sequence] = max(e.Through, ref.Sequence), ref
		if s, ok := r.Payload.(record.SlotSelection); ok {
			x.Disk.Statements = append(x.Disk.Statements, selection.Statement{Stream: s.Choice.Stream, Through: s.Choice.Sequence, Frame: &s.Choice})
			x.Disk.Selected = max(x.Disk.Selected, s.Slot.Serial)
		} else if g := grantOf(r); g != nil {
			x.Ledger, highest = append(x.Ledger, raw), max(highest, g.slot.Serial)
		}
	}
	return x, highest
}

// tell checks that no answer ever changes.
func (w *crashWorld) tell(r origintxn.Reply) {
	w.t.Helper()
	number := r.ID.Request.Number
	if r.Outcome == nil {
		return
	}
	if o := *r.Outcome; len(o.Committed) == 0 {
		o.Committed = nil
		r.Outcome = &o
	}
	if old, ok := w.told[number]; ok && !reflect.DeepEqual(old, r) {
		w.t.Fatalf("the answer of request %d changed:\nold %+v %+v\nnew %+v %+v", number, old, old.Outcome, r, r.Outcome)
	}
	w.told[number] = r
}

// observe is a reader at A: what was visible stays, in its order.
func (w *crashWorld) observe() {
	w.t.Helper()
	if w.plans.shut || w.node(w.authority.Sequencer) == nil {
		return
	}
	now := w.plans.visible
	if len(now) < len(w.seen) || !slices.Equal(now[:len(w.seen)], w.seen) {
		w.t.Fatalf("the visible history went back: %v, was %v", now, w.seen)
	}
	w.seen = slices.Clone(now)
	if w.plans.generation != 0 {
		if w.plans.generation < w.highest {
			w.t.Fatalf("the generation went back: %d, was %d", w.plans.generation, w.highest)
		}
		w.highest = w.plans.generation
	}
}

// slots reads the present authority's slots from A's journal: one order without a gap.
func (w *crashWorld) slots() (kinds []uint16) {
	w.t.Helper()
	a := w.node(w.authority.Sequencer)
	a.mu.Lock()
	defer a.mu.Unlock()
	by := map[uint64]*placed{}
	certificates := map[uint64]record.SelectedRef{}
	for _, v := range w.authority.Volumes {
		src, err := a.source(w.journal(a.launch.Node, v.Volume))
		if err != nil {
			w.t.Fatal(err)
		}
		c, err := src.Cursor(context.Background(), nil)
		if err != nil {
			w.t.Fatal(err)
		}
		for {
			raw, ref, err := c.Next(context.Background())
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				w.t.Fatal(err)
			}
			r, err := record.DecodeNormal(raw)
			if err != nil {
				w.t.Fatal(err)
			}
			if s, ok := r.Payload.(record.SlotSelection); ok {
				certificates[s.Slot.Serial] = record.SelectedRef{Slot: s.Slot, Certificate: ref}
			} else if g := grantOf(r); g != nil {
				if g.kind = ref.Kind; by[g.slot.Serial] != nil {
					w.t.Fatalf("two grants for serial %d", g.slot.Serial)
				}
				by[g.slot.Serial] = g
			}
		}
	}
	for serial := uint64(1); serial <= uint64(len(by)); serial++ {
		g := by[serial]
		if g == nil {
			w.t.Fatalf("no grant for serial %d of %d", serial, len(by))
		}
		before, ok := certificates[serial-1]
		if ok != (g.predecessor != nil) || ok && *g.predecessor != before {
			w.t.Fatalf("serial %d names %+v, not %+v", serial, g.predecessor, before)
		}
		kinds = append(kinds, g.kind)
	}
	return kinds
}

// crashPlanner is the view of a successor too.
type crashPlanner struct {
	*renames
	visible    []uint64
	shut       bool
	generation uint64
}

func (p *crashPlanner) Adopt(_ record.TxnID, _ origintxn.Plan, commit bool) error {
	p.shut = p.shut || commit
	return nil
}
func (p *crashPlanner) Abandon(record.TxnID) {}
func (p *crashPlanner) Publish(id record.TxnID, generation uint64) {
	p.visible, p.shut, p.generation = append(p.visible, id.Request.Number), false, generation
}
