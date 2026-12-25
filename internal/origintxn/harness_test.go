package origintxn

import (
	"bytes"
	"crypto/sha256"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func id(b byte) record.UUID {
	return record.UUID{b, b, b, b, b, b, 0x40 | b&0x0f, b, 0x80 | b&0x3f, b, b, b, b, b, b, b}
}

// memLog is an origin's journal: appended frames become durable on Sync.
type memLog struct {
	volatile, durable [][]byte
}

func (l *memLog) Append(frame []byte) error {
	l.volatile = append(l.volatile, bytes.Clone(frame))
	return nil
}

func (l *memLog) Sync() error {
	l.durable, l.volatile = append(l.durable, l.volatile...), nil
	return nil
}

// fakePlanner is the W7 seam: it resolves every request to a rename with one
// entry edit per volume and counts what the engine asks of it.
type fakePlanner struct {
	volumes   []record.UUID
	code      fsapi.TransactionCode
	plans     int
	installed []record.UUID
	published []uint64
	discarded int
	abandoned []record.TxnID
	// events orders installs ("i"), publications ("p") and discards ("d").
	events []string
	// visible is every published request in order. shut: a recovered COMMIT is
	// adopted and not published yet, so nothing may be read.
	visible []record.RequestID
	shut    bool
}

// Adopt implements Adopter.
func (p *fakePlanner) Adopt(_ record.TxnID, _ Plan, commit bool) error {
	p.shut = p.shut || commit
	return nil
}

func (p *fakePlanner) Plan(_ record.TxnID, _ record.OriginalRequest, _ record.Credentials) (Plan, fsapi.TransactionCode) {
	p.plans++
	if p.code != 0 {
		return Plan{}, p.code
	}
	object := record.ObjectID{Home: p.volumes[0], Allocation: id(0x71)}
	plan := Plan{Participants: slices.Clone(p.volumes), Source: object, Redo: map[record.UUID]record.Redo{},
		Intent: record.Intent{Kind: 7, Arguments: record.Rename{SourceParent: record.ObjectID{Home: p.volumes[0], Allocation: id(0x72)}, SourceName: "a", Source: object,
			DestinationParent: record.ObjectID{Home: p.volumes[1], Allocation: id(0x73)}, DestinationName: "b", Policy: 1, Noop: true}}}
	for i, v := range p.volumes {
		parent := record.ObjectID{Home: v, Allocation: id(0x72 + byte(i))}
		edit := record.EntryEdit{Parent: parent, Name: "a", Before: record.EntryState{Revision: 1, Target: &object}, After: record.EntryState{Revision: 2}}
		if i > 0 {
			edit = record.EntryEdit{Parent: parent, Name: "b", Before: record.EntryState{}, After: record.EntryState{Revision: 1, Target: &object}}
		}
		plan.Redo[v] = record.Redo{Entries: []record.EntryEdit{edit}}
	}
	return plan, 0
}

func (p *fakePlanner) Install(_ record.TxnID, volume record.UUID, _ record.Redo) {
	p.installed = append(p.installed, volume)
	p.events = append(p.events, "i")
}

func (p *fakePlanner) Publish(id record.TxnID, generation uint64) {
	p.published = append(p.published, generation)
	p.visible, p.shut = append(p.visible, id.Request), false
	p.events = append(p.events, "p")
}

func (p *fakePlanner) Abandon(id record.TxnID) { p.abandoned = append(p.abandoned, id) }
func (p *fakePlanner) Discard(record.TxnID) {
	p.discarded++
	p.events = append(p.events, "d")
}

// rig is one closure over two volumes: A sequences and is M for the outside
// origin W and the replica origin C; B is M for the owner origin A.
type rig struct {
	t        testing.TB
	a        record.NormalAuthority
	v        []record.UUID
	seq      *Sequencer
	order    *Alone
	mem      map[record.Launch]*Memory
	org      map[record.Launch]*Origin
	logs     map[record.Launch]*memLog
	planner  *fakePlanner
	la, lb   record.Launch
	lc, lw   record.Launch
	queue    []Message
	session  fsapi.SessionID
	domains  []Domain
	ops      byte
	failed   []error
	hold     func(Message) bool
	held     []Message
	autoAck  bool
	replies  []Message
	delivers int
}

func newRig(t testing.TB, bug Bug) *rig {
	t.Helper()
	r := &rig{t: t, la: record.Launch{Node: id(0x44), Incarnation: id(0x45)}, lb: record.Launch{Node: id(0x66), Incarnation: id(0x67)},
		lc: record.Launch{Node: id(0x88), Incarnation: id(0x89)}, lw: record.Launch{Node: id(0xaa), Incarnation: id(0xab)},
		v: []record.UUID{id(0x11), id(0x12)}, mem: map[record.Launch]*Memory{}, org: map[record.Launch]*Origin{}, logs: map[record.Launch]*memLog{}, autoAck: true}
	replicas := []record.UUID{r.la.Node, r.lb.Node, r.lc.Node}
	r.a = record.NormalAuthority{Cluster: id(1), Registry: id(2), RegistryRevision: 1, RecoveryGeneration: id(3), Closure: id(4), ManifestVersion: 1,
		Admitted: []record.UUID{r.la.Node, r.lb.Node, r.lc.Node, r.lw.Node},
		Volumes: []record.NormalVolume{{Volume: r.v[0], Generation: id(0x22), Configuration: id(0x33), Epoch: 7, Replicas: replicas},
			{Volume: r.v[1], Generation: id(0x23), Configuration: id(0x34), Epoch: 7, Replicas: replicas}},
		Sequencer: r.la, OwnerPartner: r.lb, FenceLineage: []record.Hash{sha256.Sum256([]byte("fence"))}}
	r.planner = &fakePlanner{volumes: r.v}
	r.domains = []Domain{{ID: id(0xd1), Kind: record.TxnDomainReader}, {ID: id(0xd2), Kind: record.TxnDomainCache}}
	r.session = fsapi.SessionID{Principal: fsapi.Principal{Realm: id(0x51), Subject: "u"}, Anchor: r.v[0], Nonce: id(0x52)}
	streams := map[record.Launch]*Streams{}
	for _, l := range []record.Launch{r.la, r.lb, r.lc, r.lw} {
		streams[l] = NewStreams(l, r.journals)
		r.logs[l] = &memLog{}
		r.org[l] = NewOrigin(streams[l], r.logs[l])
	}
	r.mem[r.la], r.mem[r.lb] = NewMemory(streams[r.la], r.a), NewMemory(streams[r.lb], r.a)
	cfg := Config{Authority: r.a, Streams: streams[r.la], Journals: r.journals, Baseline: sha256.Sum256([]byte("baseline")), Planner: r.planner, Domains: r.domains, Bug: bug}
	r.alone(&cfg, 0)
	r.share(cfg.Baseline)
	var err error
	r.seq, err = NewSequencer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// alone gives cfg the order of an engine without a Machine.
func (r *rig) alone(cfg *Config, base uint64) {
	r.t.Helper()
	var err error
	if r.order, err = NewAlone(cfg.Authority, base); err != nil {
		r.t.Fatal(err)
	}
	cfg.Order, cfg.Gate, cfg.Streams.place = r.order, r.order, r.order.Place
}

// share gives both memory roles their part of it.
func (r *rig) share(baseline record.Hash) {
	r.t.Helper()
	for _, m := range r.mem {
		if err := r.order.Share(m, baseline); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *rig) journals(node, volume record.UUID) record.OriginStream {
	for _, v := range r.a.Volumes {
		if v.Volume == volume {
			return record.OriginStream{Cluster: r.a.Cluster, Volume: volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: node, Journal: id(node[0] + 1)}
		}
	}
	panic("volume outside the authority")
}

func (r *rig) op() record.UUID {
	r.ops++
	return record.UUID{0xe0, r.ops, 1, 1, 1, 1, 0x41, 1, 0x81, 1, 1, 1, 1, 1, 1, 1}
}

// setup protects the OPEN session and the affinity manifest on both members.
func (r *rig) setup(o record.Launch) {
	r.t.Helper()
	op := r.op()
	r.org[o].Own(op)
	ops := []record.UUID{r.op(), r.op()}
	for _, op := range ops {
		r.org[o].Own(op)
	}
	if err := r.seq.Together(func() error {
		if err := r.seq.OpenSession(o, op, r.session, record.Credentials{UID: 1000, GID: 1000}); err != nil {
			return err
		}
		return r.seq.PublishAffinity(o, ops)
	}); err != nil {
		r.t.Fatal(err)
	}
	r.run()
}

func (r *rig) request(number uint64, dst string) (Request, record.RequestID) {
	rid := record.RequestID{Session: r.session, Number: number}
	original := record.OriginalRequest{Version: 1, ID: rid, Operation: 1, Source: record.Endpoint{Volume: r.v[0], View: id(0x55), Components: []string{"a"}},
		Destination: record.Endpoint{Volume: r.v[1], View: id(0x55), Components: []string{dst}}, Replacement: 1}
	return Request{Operation: r.op(), Original: original, Credentials: record.Credentials{UID: 1000, GID: 1000}}, rid
}

// execute submits a rename through origin o.
func (r *rig) execute(o record.Launch, number uint64, dst string) record.RequestID {
	req, rid := r.request(number, dst)
	req.Origin = o
	r.org[o].Own(req.Operation)
	r.seq.Execute(req)
	return rid
}

// drain moves every role's outbox into the FIFO queue.
func (r *rig) drain() {
	r.queue = append(r.queue, r.seq.Outbox()...)
	for _, l := range []record.Launch{r.la, r.lb, r.lc, r.lw} {
		if m := r.mem[l]; m != nil {
			r.queue = append(r.queue, m.Outbox()...)
		}
		r.queue = append(r.queue, r.org[l].Outbox()...)
	}
}

// run delivers messages in FIFO order until nothing moves.
func (r *rig) run() {
	r.t.Helper()
	for range 100000 {
		r.drain()
		if len(r.queue) == 0 {
			return
		}
		m := r.queue[0]
		r.queue = r.queue[1:]
		if r.hold != nil && r.hold(m) {
			r.held = append(r.held, m)
			continue
		}
		r.deliver(m)
	}
	r.t.Fatal("rig did not quiesce")
}

func (r *rig) release() {
	r.queue, r.held, r.hold = append(r.queue, r.held...), nil, nil
}

func (r *rig) deliver(m Message) {
	r.delivers++
	var err error
	switch m.Kind {
	case MsgGrant, MsgChoice, MsgResult:
		if m.Kind == MsgGrant && !m.Memory {
			err = r.org[m.To].Handle(m)
		} else {
			err = r.mem[m.To].Handle(m)
		}
	case MsgPrepared, MsgSelection:
		err = r.org[m.To].Handle(m)
	case MsgReply:
		r.replies = append(r.replies, m)
		err = r.org[m.To].Handle(m)
	case MsgChoiceAccept, MsgResultAccept:
		err = r.seq.Handle(m)
	case MsgDomain:
		if r.autoAck {
			err = r.seq.AckDomain(m.ID.Request, m.Domain, sha256.Sum256(m.Domain[:]))
		}
	}
	if err != nil {
		r.failed = append(r.failed, err)
	}
}

func (r *rig) clean() {
	r.t.Helper()
	if len(r.failed) != 0 || r.seq.Err() != nil {
		r.t.Fatalf("failed %v, sequencer %v", r.failed, r.seq.Err())
	}
}

func (r *rig) reply(rid record.RequestID) *Reply {
	for i := len(r.replies) - 1; i >= 0; i-- {
		if r.replies[i].Reply.ID.Request == rid {
			return r.replies[i].Reply
		}
	}
	return nil
}

// kinds lists the phase-grant kinds A issued, in serial order.
func (r *rig) kinds() []uint16 {
	var out []uint16
	for _, g := range r.seq.Issued() {
		out = append(out, g.Kind)
	}
	return out
}
