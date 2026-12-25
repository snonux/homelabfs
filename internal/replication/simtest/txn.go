package simtest

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// TxnWorld runs the SN23 all-origin transaction phase machine
// (internal/origintxn) as one two-volume closure on a host's machines. The
// embedded World is the carrier: its machines, lifetimes, seeded bus and
// faults move the transaction traffic; its own one-volume closure stays idle.
//
// Glue, because no runtime integration exists before W7:
//
//   - the R03 authorizer has no rule for the phase exchange of kinds 40-53,
//     so every transaction message travels unchecked, like REQUEST (G-09);
//   - A's logical view is txnStore, a two-volume in-memory namespace that
//     applies the participants' redo; it stands in for fsservice;
//   - an origin's journal is txnLog (frames are durable after Sync, a crash
//     drops the rest), not a segment.OriginSource on the node's disk;
//   - U's kind 3 grant is built here and protected by the same phase
//     exchange in the same chain, because the R05 sequencer cannot share a
//     serial chain with phase grants;
//   - ReadRecovered materializes what one origin's durable journal proves
//     (origintxn.Survey). Adopting an unresolved decision is SN24.
type TxnWorld struct {
	*World
	Volumes [2]fsapi.UUID
	Closure record.NormalAuthority
	Seq     *origintxn.Sequencer
	Trace   sim.ConcurrentTrace

	mem      map[Node]*origintxn.Memory
	org      map[Node]*origintxn.Origin
	logs     map[Node]*txnLog
	launches [nodeCount]record.Launch
	store    *txnStore
	session  fsapi.SessionID
	domains  map[fsapi.UUID]Node
	tick     uint64
	calls    []*TxnCall
	cut      []sim.ConcurrentIdentity
	internal uint64
	slots    int
	probe    bool
	barriers map[string]sim.ConcurrentView
	claimed  map[record.RequestID]bool
}

// TxnCall is one client attempt of a transaction or an ordinary request.
type TxnCall struct {
	Attempt string
	Node    Node
	index   int
	request origintxn.Request
	op      record.UUID
	// captured is a barrier's place in the serial order: between two slots.
	captured float64
}

// txnLog is an origin's journal: Sync makes the appended frames durable.
type txnLog struct{ volatile, durable [][]byte }

func (l *txnLog) Append(frame []byte) error {
	l.volatile = append(l.volatile, bytes.Clone(frame))
	return nil
}

func (l *txnLog) Sync() error {
	l.durable, l.volatile = append(l.durable, l.volatile...), nil
	return nil
}

// NewTxnWorld builds a rotated host with one transaction closure whose
// session and affinity manifest are protected through origin o.
func NewTxnWorld(t testing.TB, seed uint64, rot Rotation, o Node, bug origintxn.Bug) *TxnWorld {
	t.Helper()
	return NewTxnWorldOn(NewRotated(t, seed, rot), o, bug)
}

// NewTxnWorldOn builds the transaction closure on a carrier world.
func NewTxnWorldOn(carrier *World, o Node, bug origintxn.Bug) *TxnWorld {
	carrier.T.Helper()
	w := &TxnWorld{World: carrier, mem: map[Node]*origintxn.Memory{}, org: map[Node]*origintxn.Origin{}, logs: map[Node]*txnLog{}, domains: map[fsapi.UUID]Node{}, barriers: map[string]sim.ConcurrentView{}, claimed: map[record.RequestID]bool{}}
	w.Volumes = [2]fsapi.UUID{w.uuid("txn/volume/a"), w.uuid("txn/volume/b")}
	if bytes.Compare(w.Volumes[0][:], w.Volumes[1][:]) > 0 {
		w.Volumes[0], w.Volumes[1] = w.Volumes[1], w.Volumes[0]
	}
	w.installClosure()
	w.store = newTxnStore(w)
	w.Trace = sim.ConcurrentTrace{Version: 1, Seed: w.Seed, Generation: w.uuid("txn/trace"), Members: w.Volumes[:], Baseline: w.store.committed.view(w, nil)}
	var config []origintxn.Domain
	for _, n := range []Node{NodeA, NodeC, NodeD, NodeE} {
		d := origintxn.Domain{ID: w.uuid("txn/domain/" + n.String()), Kind: record.TxnDomainReader}
		if n == NodeA {
			d.Kind = record.TxnDomainCache
		}
		w.domains[d.ID] = n
		config = append(config, d)
	}
	order, err := origintxn.NewAlone(w.Closure, 0)
	if err != nil {
		w.fatal("txn order: %v", err)
	}
	baseline := record.Hash(sha256.Sum256([]byte("simtest txn baseline")))
	streams := map[Node]*origintxn.Streams{}
	for n := range nodeCount {
		w.launches[n] = w.Launch(n)
		streams[n], w.logs[n] = origintxn.NewStreams(w.launches[n], w.journal), &txnLog{}
		if n == NodeA {
			streams[n] = origintxn.NewPlacedStreams(w.launches[n], w.journal, order.Place)
		}
		w.org[n] = origintxn.NewOrigin(streams[n], w.logs[n])
	}
	w.mem[NodeA], w.mem[NodeB] = origintxn.NewMemory(streams[NodeA], w.Closure), origintxn.NewMemory(streams[NodeB], w.Closure)
	if err := errors.Join(order.Share(w.mem[NodeA], baseline), order.Share(w.mem[NodeB], baseline)); err != nil {
		w.fatal("txn order: %v", err)
	}
	w.Seq, err = origintxn.NewSequencer(origintxn.Config{Authority: w.Closure, Streams: streams[NodeA], Journals: w.journal,
		Baseline: baseline, Planner: w.store, Domains: config, Bug: bug, Order: order, Gate: order})
	if err != nil {
		w.fatal("txn sequencer: %v", err)
	}
	w.setup(o)
	return w
}

// installClosure builds the two-volume authority over the carrier's roles.
func (w *TxnWorld) installClosure() {
	c := w.Authority
	w.Closure = record.NormalAuthority{Cluster: c.Cluster, Registry: w.uuid("txn/registry"), RegistryRevision: 1, RecoveryGeneration: w.uuid("txn/recovery"),
		Closure: w.uuid("txn/closure"), ManifestVersion: 1, Admitted: c.Admitted, Sequencer: c.Sequencer, OwnerPartner: c.OwnerPartner, FenceLineage: c.FenceLineage}
	for _, v := range w.Volumes {
		w.Closure.Volumes = append(w.Closure.Volumes, record.NormalVolume{Volume: v, Generation: w.uuid("txn/generation"), Configuration: w.uuid("txn/configuration"), Epoch: 1, Replicas: c.Volumes[0].Replicas})
	}
}

func (w *TxnWorld) journal(node, volume record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: w.Closure.Cluster, Volume: volume, Generation: w.uuid("txn/generation"), Configuration: w.uuid("txn/configuration"), Epoch: 1,
		Origin: node, Journal: w.uuid(fmt.Sprintf("txn/journal/%x", node[:]))}
}

// setup protects the OPEN session and the affinity on both members.
func (w *TxnWorld) setup(o Node) {
	w.session = fsapi.SessionID{Principal: fsapi.Principal{Realm: w.uuid("txn/realm"), Subject: "u"}, Anchor: w.Volumes[0], Nonce: w.uuid("txn/session")}
	ops := []record.UUID{w.uuid("txn/op/session"), w.uuid("txn/op/affinity/a"), w.uuid("txn/op/affinity/b")}
	for _, op := range ops {
		w.org[o].Own(op)
	}
	if err := w.Seq.Together(func() error {
		return errors.Join(w.Seq.OpenSession(w.launches[o], ops[0], w.session, record.Credentials{UID: Owner.UID, GID: Owner.GID}), w.Seq.PublishAffinity(w.launches[o], ops[1:]))
	}); err != nil {
		w.fatal("txn session and affinity: %v", err)
	}
	w.flush()
	w.Run()
	w.probe = true
}

func (w *TxnWorld) next() uint64 { w.tick++; return w.tick }

// Origin is the oracle's name for the lifetime a node had at setup.
func (w *TxnWorld) Origin(n Node) sim.ConcurrentOrigin {
	return sim.ConcurrentOrigin{Node: w.launches[n].Node, Incarnation: w.launches[n].Incarnation}
}

func (w *TxnWorld) nodeOf(l record.Launch) Node {
	for n, x := range w.launches {
		if x == l {
			return Node(n)
		}
	}
	w.fatal("txn: unknown launch %v", l.Node)
	return 0
}

// post queues one unchecked transaction message on the carrier's bus; a
// message between two roles of one machine is delivered at once.
func (w *TxnWorld) post(from, to Node, label string, deliver func() error) {
	run := func() error {
		err := deliver()
		w.flush()
		return err
	}
	if from == to {
		if err := run(); err != nil {
			w.Bus.Failed = append(w.Bus.Failed, fmt.Errorf("%s at %s: %w", label, to, err))
		}
		return
	}
	w.Bus.enqueue(&Message{From: from, To: to, Label: label, Frame: transport.Frame{Class: transport.Control}, Unchecked: true, deliver: run})
}

// flush moves every role's outbox onto the bus.
func (w *TxnWorld) flush() {
	for {
		out := w.Seq.Outbox()
		for _, n := range []Node{NodeA, NodeB} {
			out = append(out, w.mem[n].Outbox()...)
		}
		for n := range nodeCount {
			out = append(out, w.org[n].Outbox()...)
		}
		if len(out) == 0 {
			return
		}
		for _, m := range out {
			w.route(m)
		}
	}
}

var txnKindNames = map[uint16]string{record.NormalGrantKind: "ordinary", record.TxnSessionKind: "session", record.TxnClaimKind: "claim", record.TxnBindKind: "bind",
	record.TxnResultKind: "result", record.TxnAffinityKind: "affinity", record.TxnBeginKind: "begin", record.TxnPreparedKind: "prepared",
	record.TxnDecisionKind: "decision", record.TxnInstallKind: "install", record.TxnViewBarrierKind: "barrier", record.TxnCompleteKind: "complete"}

var txnMessageNames = map[origintxn.Kind]string{origintxn.MsgGrant: "grant", origintxn.MsgPrepared: "prepared-accept", origintxn.MsgChoice: "choice",
	origintxn.MsgChoiceAccept: "choice-accept", origintxn.MsgSelection: "selection", origintxn.MsgResult: "origin-result", origintxn.MsgResultAccept: "result-accept"}

// route labels one engine message ("txn:grant/decision") and posts it.
func (w *TxnWorld) route(m origintxn.Message) {
	switch m.Kind {
	case origintxn.MsgDomain:
		n := w.domains[m.Domain]
		w.post(NodeA, n, "txn:domain", func() error {
			w.post(n, NodeA, "txn:domain-ack", func() error { return w.Seq.AckDomain(m.ID.Request, m.Domain, sha256.Sum256(m.Domain[:])) })
			return nil
		})
		return
	case origintxn.MsgReply:
		to := w.nodeOf(m.To)
		w.post(NodeA, to, "txn:reply", func() error {
			w.replied(to, *m.Reply)
			return w.org[to].Handle(m)
		})
		return
	}
	from, to := w.nodeOf(m.From), w.nodeOf(m.To)
	label := fmt.Sprintf("txn:%s/%s", txnMessageNames[m.Kind], txnKindNames[m.Grant.Kind])
	w.post(from, to, label, func() error { return w.handle(to, m) })
}

func (w *TxnWorld) handle(to Node, m origintxn.Message) error {
	switch m.Kind {
	case origintxn.MsgChoice, origintxn.MsgResult:
		return w.mem[to].Handle(m)
	case origintxn.MsgChoiceAccept:
		return w.Seq.Handle(m)
	case origintxn.MsgResultAccept:
		before := len(w.Seq.Issued())
		err := w.Seq.Handle(m)
		// One whole-closure read per resolved slot: no phase may show a
		// partial transaction.
		if w.slots++; err == nil && w.probe && w.slots <= 24 {
			w.Read(fmt.Sprintf("slot%d-%d", w.slots, before))
		}
		return err
	}
	if m.Kind == origintxn.MsgGrant && m.Memory {
		return w.mem[to].Handle(m)
	}
	return w.org[to].Handle(m)
}

// Kinds counts the grants of one kind A issued.
func (w *TxnWorld) Kinds(kind uint16) int {
	n := 0
	for _, g := range w.Seq.Issued() {
		if g.Kind == kind {
			n++
		}
	}
	return n
}

// Plans is how often A resolved a transaction's paths.
func (w *TxnWorld) Plans() int { return w.store.plans }

// Before reports that A served a before b (reservation order).
func (w *TxnWorld) Before(a, b *TxnCall) bool { return w.position(a) < w.position(b) }

// position is the serial index of a call's first grant, or the place where
// its barrier captured its cut.
func (w *TxnWorld) position(c *TxnCall) float64 {
	if c.captured != 0 {
		return c.captured
	}
	_, frames, err := w.Seq.Graph()
	if err != nil {
		w.fatal("txn graph: %v", err)
	}
	for i, ref := range w.Seq.Issued() {
		if r, err := record.DecodeNormal(frames[ref]); err == nil && r.Operation == c.op {
			return float64(i)
		}
	}
	w.fatal("txn: %s was never served", c.Attempt)
	return 0
}

func (w *TxnWorld) call(attempt string, n Node, identity sim.ConcurrentIdentity, intent sim.ConcurrentIntent) *TxnCall {
	c := &TxnCall{Attempt: attempt, Node: n, index: len(w.Trace.Calls)}
	intent.Cred = Owner.Clone()
	w.Trace.Calls = append(w.Trace.Calls, sim.ConcurrentCall{Attempt: attempt, Identity: identity, Origin: w.Origin(n), Intent: intent, Invoked: w.next()})
	w.calls = append(w.calls, c)
	return c
}

func (w *TxnWorld) path(volume int, name string) sim.ConcurrentPath {
	return sim.ConcurrentPath{Volume: w.Volumes[volume], Name: name}
}

func (w *TxnWorld) identity(number uint64) sim.ConcurrentIdentity {
	return sim.ConcurrentIdentity{Principal: "u", Anchor: w.session.Anchor, Session: w.session.Nonce, Number: number}
}

// Execute submits a transaction at node n: kind "rename" or "link" from src
// in the first volume to dst in the second.
func (w *TxnWorld) Execute(attempt string, n Node, number uint64, kind, src, dst string) *TxnCall {
	operation, policy := uint8(fsapi.Rename), uint8(fsapi.Replace)
	if kind == "link" {
		operation, policy = uint8(fsapi.Link), uint8(fsapi.NoReplace)
	}
	view := w.uuid("txn/view")
	original := record.OriginalRequest{Version: 1, ID: record.RequestID{Session: w.session, Number: number}, Operation: operation, Replacement: policy,
		Source: record.Endpoint{Volume: w.Volumes[0], View: view, Components: splitPath(src)}, Destination: record.Endpoint{Volume: w.Volumes[1], View: view, Components: splitPath(dst)}}
	c := w.call(attempt, n, w.identity(number), sim.ConcurrentIntent{Kind: kind, Source: w.path(0, src), Destination: w.path(1, dst), Transaction: true, NoReplace: kind == "link"})
	c.op = w.uuid("txn/op/" + attempt)
	c.request = origintxn.Request{Origin: w.launches[n], Operation: c.op, Original: original, Credentials: record.Credentials{UID: Owner.UID, GID: Owner.GID, Groups: Owner.Groups}}
	w.submit(c)
	return c
}

// Retry sends the bytes of an earlier attempt again through node n.
func (w *TxnWorld) Retry(attempt string, n Node, of *TxnCall) *TxnCall {
	old := w.Trace.Calls[of.index]
	c := w.call(attempt, n, old.Identity, old.Intent)
	c.request = of.request
	c.request.Origin, c.request.Operation = w.launches[n], w.uuid("txn/op/"+attempt)
	c.op = c.request.Operation
	w.submit(c)
	return c
}

func (w *TxnWorld) submit(c *TxnCall) {
	w.org[c.Node].Own(c.op)
	w.post(c.Node, NodeA, "txn:execute", func() error {
		// A reserves a new identity for the first request that reaches it:
		// that is the oracle's independent claim evidence.
		if id := c.request.Original.ID; !w.claimed[id] && w.Seq.Err() == nil {
			w.claimed[id] = true
			w.Trace.Calls[c.index].ClaimedAt = w.next()
		}
		w.Seq.Execute(c.request)
		return nil
	})
}

// Cancel asks A to abort a transaction; it wins only before the decision.
func (w *TxnWorld) Cancel(c *TxnCall) {
	w.Trace.Calls[c.index].AbortRequested = true
	w.post(c.Node, NodeA, "txn:cancel", func() error {
		w.Seq.Cancel(c.request.Original.ID)
		return nil
	})
	w.Run()
}

// replied records A's reply to the attempt node n made for the request.
func (w *TxnWorld) replied(n Node, r origintxn.Reply) {
	for _, c := range w.calls {
		tc := &w.Trace.Calls[c.index]
		if c.Node != n || tc.Reply != nil || c.request.Original.ID != r.ID.Request {
			continue
		}
		// A conflict answers the attempt with other bytes; every other
		// reply answers an attempt with the claimed bytes.
		canonical, _ := record.EncodeOriginal(c.request.Original)
		if same := sha256.Sum256(canonical) == [32]byte(r.ID.Digest); same == (r.State == origintxn.Conflict) {
			continue
		}
		origin := w.Origin(w.nodeOf(r.Origin))
		tc.Reply, tc.Returned = txnResult(r, origin), w.next()
		return
	}
}

var txnCodes = map[uint16]string{uint16(fsapi.MissingObject): "not_found", uint16(fsapi.DestinationExists): "exists", uint16(fsapi.AccessDenied): "permission"}

// txnResult maps a reply to the oracle's client-visible result. The stable
// result is the canonical reference of the anchor's protected TxnResult.
func txnResult(r origintxn.Reply, origin sim.ConcurrentOrigin) *sim.ConcurrentResult {
	out := &sim.ConcurrentResult{Origin: origin}
	out.StableResult, _ = record.EncodeNormalRef(r.Result)
	if out.StableResult == nil {
		out.StableResult = []byte("no protected result")
	}
	switch r.State {
	case origintxn.Committed:
		out.Status, out.Code, out.Object = "committed", "ok", *r.Outcome.Source
	case origintxn.Rejected:
		out.Status, out.Code = "rejected", txnCodes[r.Outcome.Code]
	case origintxn.Aborted:
		out.Status, out.Code = "aborted", "cancelled"
	case origintxn.Conflict:
		out.Status, out.Code, out.StableResult = "conflict", "id_conflict", nil
	default:
		out.Status, out.StableResult = "pending", nil
	}
	return out
}

// Reply returns the recorded reply of a call, if any.
func (w *TxnWorld) Reply(c *TxnCall) *sim.ConcurrentResult { return w.Trace.Calls[c.index].Reply }

// Read records one coherent whole-closure observation of A's committed view.
func (w *TxnWorld) Read(id string) sim.ConcurrentView {
	return w.record(id, w.store.committed.view(w, w.cut))
}

func (w *TxnWorld) record(id string, v sim.ConcurrentView) sim.ConcurrentView {
	at := w.next()
	w.Trace.Reads = append(w.Trace.Reads, sim.ConcurrentRead{ID: "read:" + id, Origin: w.Origin(NodeA), Invoked: at, Returned: w.next(), View: v})
	return v
}

// Check runs the concurrent history oracle on the recorded trace.
func (w *TxnWorld) Check() sim.ConcurrentReport {
	return sim.CheckConcurrentHistory(w.Ctx, w.Trace.Clone(), sim.ConcurrentLimits{States: 500000})
}

// NoSync makes node n's origin send its choices and results unsynced.
func (w *TxnWorld) NoSync(n Node) { w.org[n].NoSync = true }

// CrashRoles crashes machines: their RAM and unsynced journal frames go.
func (w *TxnWorld) CrashRoles(nodes ...Node) {
	for _, n := range nodes {
		w.Crash(n)
		w.logs[n].volatile = nil
		if m := w.mem[n]; m != nil {
			m.Lose()
		}
	}
}

// ReadRecovered records the view that node n's durable journal alone
// proves: the baseline plus the redo of every transaction whose COMPLETE is
// protected there with outcome COMMITTED.
func (w *TxnWorld) ReadRecovered(id string, n Node) sim.ConcurrentView {
	evidence, err := origintxn.Survey(w.logs[n].durable)
	if err != nil {
		w.fatal("txn survey: %v", err)
	}
	state := newTxnStore(w).committed
	var cut []sim.ConcurrentIdentity
	var numbers []uint64
	for rid, e := range evidence {
		if e.Committed() {
			numbers = append(numbers, rid.Number)
		}
	}
	slices.Sort(numbers)
	for _, number := range numbers {
		e := evidence[record.RequestID{Session: w.session, Number: number}]
		for _, v := range w.Volumes {
			state.apply(e.Redo[v])
		}
		cut = append(cut, w.identity(number))
	}
	return w.record(id, state.view(w, cut))
}

func splitPath(p string) []string {
	var out []string
	for _, part := range bytes.Split([]byte(p), []byte("/")) {
		out = append(out, string(part))
	}
	return out
}

// txnHas reports whether a view names path in volume.
func txnHas(v sim.ConcurrentView, volume fsapi.UUID, name string) bool {
	return txnObject(v, volume, name) != nil
}

// txnObject returns the object a view binds to a name, or nil.
func txnObject(v sim.ConcurrentView, volume fsapi.UUID, name string) *sim.ConcurrentObject {
	for _, n := range v.Names {
		if n.Path.Volume == volume && n.Path.Name == name {
			for i := range v.Objects {
				if v.Objects[i].ID == n.Object {
					return &v.Objects[i]
				}
			}
		}
	}
	return nil
}
