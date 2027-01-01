package sequencer_test

import (
	"context"
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

func uid(n byte) fsapi.UUID {
	var id fsapi.UUID
	id[6], id[8], id[15] = 0x40, 0x80, n
	return id
}

var (
	volume   = uid(1)
	root     = fsapi.ObjectID{Home: volume, Allocation: uid(2)}
	file     = fsapi.ObjectID{Home: volume, Allocation: uid(3)}
	position = fsapi.Position{Volume: volume, Generation: uid(4), Configuration: uid(5), Epoch: 1}
	launchA  = record.Launch{Node: uid(20), Incarnation: uid(30)}
	launchB  = record.Launch{Node: uid(21), Incarnation: uid(31)}
	launchO1 = record.Launch{Node: uid(23), Incarnation: uid(33)}
	launchO2 = record.Launch{Node: uid(24), Incarnation: uid(34)}
	owner    = fsapi.Cred{UID: 1000, GID: 1000, Groups: []uint32{1000}}
)

type fixedClock struct{}

func (fixedClock) Now() fsapi.Timestamp { return fsapi.Timestamp{Seconds: 1_700_000_000} }

type allow struct{}

func (allow) Check(ctx context.Context, _ logicalview.Check) error { return ctx.Err() }

// ledger is A's own stream: contiguous, shared by the sequencer and (as M=A)
// the memory-recipient acceptances the harness creates.
type ledger struct {
	refs []record.NormalRef
	fail bool
}

func (l *ledger) Next() uint64 { return uint64(len(l.refs) + 1) }

func (l *ledger) Install(_ context.Context, ref record.NormalRef, _ []byte) error {
	if l.fail || ref.Sequence != l.Next() {
		return fsapi.IO
	}
	l.refs = append(l.refs, ref)
	return nil
}

// flakyFrames is A's frame store with injectable Retain failures, as a
// disk-backed store could fail.
type flakyFrames struct {
	*sequencer.FrameStore
	fail func(record.NormalRef) bool
}

func (s *flakyFrames) Retain(ref record.NormalRef, raw []byte) error {
	if s.fail != nil && s.fail(ref) {
		return fsapi.IO
	}
	return s.FrameStore.Retain(ref, raw)
}

type message struct {
	kind  string
	to    record.Launch
	frame []byte
	reply record.RequestReply
	pub   record.Published
}

type network struct {
	sent     []message
	barriers []barrierMessage
	dones    []barrierMessage
	fail     bool
	below    uint64 // PublishedBelow
}

func (n *network) record(m message) error {
	if n.fail {
		return fsapi.Unavailable
	}
	n.sent = append(n.sent, m)
	return nil
}

func (n *network) Reply(_ context.Context, to record.Launch, r record.RequestReply) error {
	return n.record(message{kind: "reply", to: to, reply: r})
}
func (n *network) Grant(_ context.Context, to record.Launch, f []byte) error {
	return n.record(message{kind: "grant", to: to, frame: f})
}
func (n *network) Selected(_ context.Context, to record.Launch, f []byte) error {
	return n.record(message{kind: "selected", to: to, frame: f})
}
func (n *network) Published(_ context.Context, to record.Launch, p record.Published) error {
	return n.record(message{kind: "published", to: to, pub: p})
}

// PublishedAt makes the PUBLISHED messages A sent its published history
// (sequencer.PublishedHistory), as the R11 caller records them.
func (n *network) PublishedAt(serial uint64) (record.SelectedRef, bool) {
	for _, m := range n.sent {
		if m.kind == "published" && m.pub.Visible.Slot.Serial == serial {
			return m.pub.Visible, true
		}
	}
	return record.SelectedRef{}, false
}

func (n *network) PublishedBelow() uint64 { return n.below }

func (n *network) last(t *testing.T, kind string) message {
	t.Helper()
	for i := len(n.sent) - 1; i >= 0; i-- {
		if n.sent[i].kind == kind {
			return n.sent[i]
		}
	}
	t.Fatalf("no %s message sent", kind)
	return message{}
}

func (n *network) count(kind string) int {
	c := 0
	for _, m := range n.sent {
		if m.kind == kind {
			c++
		}
	}
	return c
}

type fixture struct {
	t         *testing.T
	authority record.NormalAuthority
	view      *logicalview.Store
	stages    sequencer.View    // the machine's view when it is not view itself
	exact     bool              // Config.Exact
	intent    *record.Intent    // of the next submitted request documents; nil: none
	refuses   sequencer.Planner // the machine's planner when it is not planner itself
	planner   *fsservice.LogicalPlanner
	frames    *sequencer.FrameStore
	flaky     *flakyFrames
	ledger    *ledger
	net       *network
	machine   *sequencer.Machine
	origins   map[record.UUID]*origin
	bSequence uint64 // B's own stream, for owner-origin acceptances
	verifier  *verify.Verifier
	budget    *admission.Budget
	issued    *sequencer.Issued                   // nil: the machine has its own
	shared    *sequencer.StreamAllocator          // A's stream when the shared allocator is configured
	grantRaw  []byte                              // one real grant frame, for allocator tests
	real      map[record.Launch]*memory.Recipient // nil: M's acceptances are made up
	learn     func([][]byte) error                // B's order; nil: it checks none
}

// toB gives B, before a grant whose M it is, the certificates that it lacks, as the wire does.
func (f *fixture) toB(m record.Launch) error {
	if m != launchB || f.learn == nil {
		return nil
	}
	return f.learn(f.machine.Unseen())
}

func newAuthority() record.NormalAuthority {
	return record.NormalAuthority{Cluster: uid(10), Registry: uid(11), RegistryRevision: 1, RecoveryGeneration: uid(12), Closure: uid(13), ManifestVersion: 1,
		Admitted:  []fsapi.UUID{launchA.Node, launchB.Node, uid(22), launchO1.Node, launchO2.Node},
		Volumes:   []record.NormalVolume{{Volume: volume, Generation: position.Generation, Configuration: position.Configuration, Epoch: 1, Replicas: []fsapi.UUID{launchA.Node, launchB.Node, uid(22)}}},
		Sequencer: launchA, OwnerPartner: launchB, FenceLineage: []record.Hash{sha256.Sum256([]byte("test exclusion"))}}
}

// baseline holds a world-traversable root and one empty file owned by 1000.
func baseline() storage.Snapshot {
	empty := []byte{}
	return storage.Snapshot{Image: storage.Image{Version: 1, Volume: volume, Root: root, Position: position,
		Objects: []storage.Object{
			{Descriptor: storage.Descriptor{Object: root, Kind: fsapi.Directory, Creation: uid(6)}, Attr: fsapi.Attr{Object: root, Kind: fsapi.Directory, Mode: 0o777, Nlink: 2, Revision: 1}, LedgerRevision: 1, Parent: &storage.Parent{Object: root, Revision: 1}},
			{Descriptor: storage.Descriptor{Object: file, Kind: fsapi.Regular, Creation: uid(7)}, Attr: fsapi.Attr{Object: file, Kind: fsapi.Regular, Mode: 0o644, UID: 1000, GID: 1000, Nlink: 1, Revision: 1}, LedgerRevision: 1, References: []storage.Reference{{Parent: root, Name: "f", Revision: 1}}},
		}, Entries: []storage.Entry{{Parent: root, Name: "f", Revision: 1, Target: &file}}, Payloads: []storage.Payload{{Object: file, SHA256: storage.PayloadDigest(empty)}}}, Data: [][]byte{empty}}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixtureWith(t, baseline(), logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 32, Claims: 32, Handles: 8, Readers: 4, Dependencies: 32, Identities: 64})
}

// newFixtureWith builds the fixture over another baseline and view limits.
func newFixtureWith(t *testing.T, snapshot storage.Snapshot, limits logicalview.Limits) *fixture {
	t.Helper()
	return newFixtureUnder(t, newAuthority(), snapshot, limits)
}

// newFixtureUnder does it for another authority, whose first volume is the snapshot's.
func newFixtureUnder(t *testing.T, authority record.NormalAuthority, snapshot storage.Snapshot, limits logicalview.Limits, domains ...logicalview.Domain) *fixture {
	t.Helper()
	f := &fixture{t: t, authority: authority, issued: new(sequencer.Issued), frames: sequencer.NewFrameStore(), ledger: &ledger{}, net: &network{}, origins: map[record.UUID]*origin{}}
	f.flaky = &flakyFrames{FrameStore: f.frames}
	config := admission.DefaultConfig()
	pool := &config.Pools[admission.Recovery]
	pool.Global.Bytes, pool.Global.OwnerRAM, pool.PerPeer.Bytes, pool.PerPeer.OwnerRAM = 128<<20, 128<<20, 128<<20, 128<<20
	pool.PerVolume.Bytes, pool.PerVolume.OwnerRAM = 64<<20, 64<<20
	budget, err := admission.New(config)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := verify.New(verify.Config{Authority: f.authority, Frames: f.frames, Delegate: allow{}})
	if err != nil {
		t.Fatal(err)
	}
	f.view, err = logicalview.New(t.Context(), logicalview.Config{Authority: f.authority, Generation: uid(40), Baseline: []storage.Snapshot{snapshot}, Budget: budget, Verifier: verifier,
		Limits: limits, Domains: domains})
	if err != nil {
		t.Fatal(err)
	}
	permissions, err := fsservice.NewUnixPermissions(uid(41))
	if err != nil {
		t.Fatal(err)
	}
	if f.planner, err = fsservice.NewLogicalPlanner(fsservice.LogicalConfig{View: f.view, Permissions: permissions, Clock: fixedClock{}}); err != nil {
		t.Fatal(err)
	}
	f.verifier, f.budget = verifier, budget
	f.rebuildMachine(f.ledger)
	return f
}

// rebuildMachine replaces the machine before any submission, with ledger as
// A's own stream.
func (f *fixture) rebuildMachine(ledger sequencer.Ledger) {
	f.t.Helper()
	var view sequencer.View = f.view
	if f.stages != nil {
		view = f.stages
	}
	var planner sequencer.Planner = f.planner
	if f.refuses != nil {
		planner = f.refuses
	}
	m, err := sequencer.New(sequencer.Config{Authority: f.authority, Closure: "closure", Stream: f.stream(f.authority.Sequencer.Node), Baseline: sha256.Sum256([]byte("baseline")),
		Planner: planner, View: view, Verifier: f.verifier, Ledger: ledger, Frames: f.flaky, Network: f.net, Budget: f.budget, Exact: f.exact, Issued: f.issued})
	if err != nil {
		f.t.Fatal(err)
	}
	f.machine = m
}

// aNext is the next free position of A's own stream.
func (f *fixture) aNext() uint64 {
	if f.shared != nil {
		return f.shared.Next()
	}
	return f.ledger.Next()
}

// aWrite places one frame in A's own stream: through the shared allocator
// when configured (as the origin role for O = A), else through the ledger.
func (f *fixture) aWrite(ref record.NormalRef, raw []byte, asOrigin bool) {
	f.t.Helper()
	var err error
	switch {
	case f.shared != nil && asOrigin:
		_, err = f.shared.Append(f.t.Context(), raw)
	case f.shared != nil:
		err = f.shared.Install(f.t.Context(), ref, raw)
	default:
		err = f.ledger.Install(f.t.Context(), ref, raw)
	}
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) stream(node record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: f.authority.Cluster, Volume: volume, Generation: position.Generation, Configuration: position.Configuration, Epoch: f.authority.Volumes[0].Epoch, Origin: node, Journal: uid(50 + node[15])}
}

// observe runs one committed read or open at A's visible cut.
func (f *fixture) observe(cred fsapi.Cred, c fsapi.Command) (fsapi.Result, error) {
	f.t.Helper()
	c.Mount = volume
	if c.Handle != 0 || c.Operation == fsapi.Open {
		c.Generation = f.view.Generation()
	}
	o, err := f.view.Begin(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = o.Close() }()
	return f.planner.Observe(f.t.Context(), o, cred, c)
}

func (f *fixture) appendHandle() fsapi.OpenHandle {
	f.t.Helper()
	r, err := f.observe(owner, fsapi.Command{Operation: fsapi.Open, Object: file, Flags: fsapi.OpenFlags{Access: fsapi.WriteOnly, Append: true}})
	if err != nil {
		f.t.Fatal(err)
	}
	return r.Handle
}

func (f *fixture) content() string {
	f.t.Helper()
	r, err := f.observe(owner, fsapi.Command{Operation: fsapi.Open, Object: file, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}})
	if err != nil {
		f.t.Fatal(err)
	}
	got, err := f.observe(owner, fsapi.Command{Operation: fsapi.Read, Handle: r.Handle, Size: 64})
	if err != nil {
		f.t.Fatal(err)
	}
	return string(got.Data)
}

// submit queues one request from an origin; operation identities are unique.
func (f *fixture) submit(from record.Launch, op byte, c fsapi.Command) record.UUID {
	f.t.Helper()
	c.Mount = volume
	if c.Handle != 0 {
		c.Generation = f.view.Generation()
	}
	claim := uid(100 + op)
	wire := record.Request{Operation: claim, Origin: f.stream(from.Node), Credentials: record.Credentials{UID: owner.UID, GID: owner.GID, Groups: owner.Groups},
		Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: record.RequestID{Session: fsapi.SessionID{Principal: fsapi.Principal{Realm: uid(60), Subject: "u"}, Anchor: volume, Nonce: uid(61)}, Number: uint64(op)},
			NamespaceVolume: volume, View: uid(41)}}} // A selects the intent
	if f.intent != nil {
		wire.Document.Internal.Intent = *f.intent
	}
	var allocation fsapi.ObjectID
	if c.Operation == fsapi.Create || c.Operation == fsapi.Mkdir || c.Operation == fsapi.SymlinkOp {
		allocation = fsapi.ObjectID{Home: volume, Allocation: uid(150 + op)}
	}
	if err := f.machine.Submit(sequencer.Request{Wire: wire, Launch: from, Command: c, Cred: owner, Allocation: allocation}); err != nil {
		f.t.Fatal(err)
	}
	return claim
}

func (f *fixture) step(want sequencer.EventKind) sequencer.Event {
	f.t.Helper()
	e, err := f.machine.Step(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	if e.Kind != want {
		f.t.Fatalf("step kind %d, want %d (%+v)", e.Kind, want, e)
	}
	return e
}

func decodeGrant(t *testing.T, raw []byte) (record.NormalRef, record.NormalGrant) {
	t.Helper()
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	g, ok := r.Payload.(record.NormalGrant)
	if !ok {
		t.Fatalf("grant frame carries %T", r.Payload)
	}
	return ref, g
}

func writeOffset(t *testing.T, g record.NormalGrant) int64 {
	t.Helper()
	w, ok := g.Mutation.Intent.Arguments.(record.Write)
	if !ok {
		t.Fatalf("grant mutation is %T, not a write", g.Mutation.Intent.Arguments)
	}
	return int64(w.Offset)
}
