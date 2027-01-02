package normalnode

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// roleOwner is the workload credential of the sim's client calls.
var roleOwner = fsapi.Cred{UID: 1000, GID: 1000}

// roleBus is the in-process carrier between the three nodes: every message
// is queued and delivered after its sender returns (the Carrier contract),
// with the header of the session the two nodes negotiated.
type roleBus struct {
	ids      [roles]operationIDs // of the claims, under an authority that names its objects
	w        *simWorld
	queue    []func() error
	sessions map[[2]int]fsapi.UUID
	claims   map[record.UUID]record.Request // O's submitted claims (G-09 glue)
	replies  []record.RequestReply
	sent     map[uint16][]byte // the last frame of each kind C sent to A
	// submit, when set, hands O's bound claim to O instead of its origin's
	// Submit (R20 routes it through the all-origin adapter).
	submit func(o int, claim record.Request) error
}

func (b *roleBus) enqueue(f func() error) { b.queue = append(b.queue, f) }

// drain delivers until nothing is queued; the first delivery error fails.
func (b *roleBus) drain() error {
	for n := 0; len(b.queue) > 0; n++ {
		if n > 1000 {
			return errors.New("bus did not settle")
		}
		f := b.queue[0]
		b.queue = b.queue[1:]
		if err := f(); err != nil {
			return err
		}
	}
	return nil
}

func (b *roleBus) role(l record.Launch) int {
	for i, n := range b.w.nodes {
		if n.launch == l {
			return i
		}
	}
	b.w.t.Fatalf("no node %v", l)
	return -1
}

// header is the control header from role x to role y on their session.
func (b *roleBus) header(x, y int) record.ControlHeader {
	hash, err := record.NormalAuthorityHash(b.w.authority)
	if err != nil {
		b.w.t.Fatal(err)
	}
	id := b.sessions[[2]int{min(x, y), max(x, y)}]
	return record.ControlHeader{Authority: hash, Closure: b.w.authority.Closure, Sender: b.w.nodes[x].launch, Receiver: b.w.nodes[y].launch, Session: id}
}

// carrier is node from's Carrier onto the bus.
type carrier struct {
	b    *roleBus
	from int
}

func (c carrier) data(to record.Launch, frame []byte) error {
	y, f := c.b.role(to), append([]byte(nil), frame...)
	if ref, err := record.NormalReference(f); err == nil && c.from == roleC && y == roleA {
		c.b.sent[ref.Kind] = f
	}
	c.b.enqueue(func() error { return c.b.w.nodes[y].r.Data(c.b.w.t.Context(), c.b.header(c.from, y), f) })
	return nil
}

func (c carrier) Reply(_ context.Context, _ record.Launch, r record.RequestReply) error {
	c.b.replies = append(c.b.replies, r)
	return nil
}

// Grant binds O's claim to the granted intent before delivering it (G-09
// glue, as in simtest): O's real origin submits the bound claim, then checks
// and stages the grant itself.
func (c carrier) Grant(_ context.Context, to record.Launch, frame []byte) error {
	y, f := c.b.role(to), append([]byte(nil), frame...)
	c.b.enqueue(func() error {
		if err := c.b.bind(y, f); err != nil {
			return err
		}
		return c.b.w.nodes[y].r.Data(c.b.w.t.Context(), c.b.header(c.from, y), f)
	})
	return nil
}

func (c carrier) Selected(_ context.Context, to record.Launch, frame []byte) error {
	return c.data(to, frame)
}
func (c carrier) Data(_ context.Context, to record.Launch, frame []byte) error {
	return c.data(to, frame)
}

func (c carrier) Published(_ context.Context, to record.Launch, p record.Published) error {
	y := c.b.role(to)
	c.b.enqueue(func() error {
		return c.b.w.nodes[y].r.Control(c.b.w.t.Context(), record.NormalControl{Header: c.b.header(c.from, y), Payload: p})
	})
	return nil
}

// Control carries the origin's own control bodies. Its REQUEST is dropped:
// the claim already reached A through submit (G-09 glue).
func (c carrier) Control(_ context.Context, to record.Launch, m record.NormalControl) error {
	if _, ok := m.Payload.(record.Request); ok {
		return nil
	}
	y := c.b.role(to)
	c.b.enqueue(func() error { return c.b.w.nodes[y].r.Control(c.b.w.t.Context(), m) })
	return nil
}

var errNoClaim = errors.New("grant for no claim")

// bind submits O's claim, bound to the granted intent, to O's real origin.
func (b *roleBus) bind(y int, frame []byte) error {
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return err
	}
	g := r.Payload.(record.NormalGrant)
	o, err := b.w.nodes[y].r.Origin()
	if err != nil {
		return err
	}
	if _, known := o.Status(g.Operation); known {
		return nil
	}
	claim, ok := b.claims[g.Operation]
	if !ok {
		return errNoClaim
	}
	internal := *claim.Document.Internal
	internal.Intent = g.Document.Internal.Intent
	internal.Intent.SelectedMetadata = nil
	claim.Document = record.RequestDocument{Class: 2, Internal: &internal}
	b.claims[g.Operation] = claim
	if b.submit != nil {
		return b.submit(y, claim)
	}
	_, err = o.Submit(b.w.t.Context(), claim)
	return err
}

// roleStore formats a real local store for the authority's volume: an empty,
// world-writable root (A's committed state).
func roleStore(t *testing.T, a record.NormalAuthority) *storage.Store {
	t.Helper()
	v := a.Volumes[0]
	data, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	journal, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	root := fsapi.ObjectID{Home: v.Volume, Allocation: sim.UUID(1, "root")}
	object := storage.Object{Descriptor: storage.Descriptor{Object: root, Kind: fsapi.Directory, Creation: sim.UUID(1, "root/creation")},
		Attr: fsapi.Attr{Object: root, Kind: fsapi.Directory, Mode: 0o777, Nlink: 2, Revision: 1}, LedgerRevision: 1, Parent: &storage.Parent{Object: root, Revision: 1}}
	s, err := storage.Format(t.Context(), data, journal, storage.Config{Volume: v.Volume, Root: root}, object, fsapi.Position{Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// newRoleWorld is the three-node world with real role state on every node:
// each node's committed store, journal disk and carrier.
func newRoleWorld(t *testing.T, seed uint64) (*simWorld, *roleBus) {
	t.Helper()
	return newRoleWorldWith(t, seed, func(int, *RoleConfig) {})
}

// newRoleWorldWith is newRoleWorld with each role's configuration edited.
func newRoleWorldWith(t *testing.T, seed uint64, edit func(role int, c *RoleConfig)) (*simWorld, *roleBus) {
	t.Helper()
	w := newSimWorld(t, seed)
	w.view = sim.UUID(seed, "namespace-view")
	b := &roleBus{w: w, sessions: map[[2]int]fsapi.UUID{}, claims: map[record.UUID]record.Request{}, sent: map[uint16][]byte{}}
	for i, n := range w.nodes {
		r, err := NewReplication(n.launch, nil)
		if err != nil {
			t.Fatal(err)
		}
		disk, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		cfg := RoleConfig{Committed: StoreBaseline{Store: roleStore(t, w.authority), Exclusive: new(sync.Mutex), Limits: storeLimits, MaxBytes: 1 << 20}, Trust: allowChecks{},
			Journals: SegmentJournals{Backend: disk}, Carrier: carrier{b, i}, Journal: sim.UUID(seed, fmt.Sprintf("journal/%d", i)), PermissionView: w.view, Budget: viewBudget(t),
			Limits: simLimits}
		edit(i, &cfg)
		if err := r.AttachRoles(cfg); err != nil {
			t.Fatal(err)
		}
		n.r = r
	}
	return w, b
}

// storeLimits are the storage defaults a zero storage.Config selects.
var storeLimits = storage.Limits{Objects: 4096, Entries: 16384, Operations: 16384, Pins: 4096, FileBytes: 16 << 20}

// connectAll negotiates A-B and A-C, recording each session for the bus.
func (b *roleBus) connectAll() {
	for _, p := range [][2]int{{roleA, roleB}, {roleA, roleC}} {
		id, errs := b.w.connect(p[0], p[1])
		if errs[0] != nil || errs[1] != nil {
			b.w.t.Fatal(errs)
		}
		b.sessions[p] = id
	}
}

// claim is O's create of name under the root as one admitted internal
// request, with its planning input (G-09 glue).
func (b *roleBus) claim(o int, name string) (record.Request, Planning) {
	w := b.w
	v := w.authority.Volumes[0]
	root := fsapi.ObjectID{Home: v.Volume, Allocation: sim.UUID(1, "root")}
	alloc := fsapi.ObjectID{Home: v.Volume, Allocation: sim.UUID(w.seed, "alloc/"+name)}
	journal := sim.UUID(w.seed, fmt.Sprintf("journal/%d", o))
	if roles := w.nodes[o].r.roles; roles != nil { // of this node, also behind a takeover, which gives it another role
		journal = roles.cfg.Journal
	}
	wire := record.Request{Operation: sim.UUID(w.seed, "op/"+name), Origin: originStream(w.authority, w.nodes[o].launch.Node, journal),
		Credentials: record.Credentials{UID: roleOwner.UID, GID: roleOwner.GID},
		Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, NamespaceVolume: v.Volume, View: w.view,
			ID: record.RequestID{Session: fsapi.SessionID{Principal: fsapi.Principal{Realm: sim.UUID(w.seed, "realm"), Subject: "u"}, Anchor: v.Volume, Nonce: sim.UUID(w.seed, "nonce/"+name)}, Number: 1}}}}
	if w.authority.NamesObjects() { // as a client does it: the next number of this node's row, and the new object has it too
		id, err := b.ids[o].next()
		if err != nil {
			w.t.Fatal(err)
		}
		wire.Operation, alloc.Allocation = id, id
	}
	b.claims[wire.Operation] = wire
	command := fsapi.Command{Operation: fsapi.Create, Mount: v.Volume, Parent: root, Name: name, Mode: 0o644, Flags: fsapi.OpenFlags{Access: fsapi.WriteOnly, Create: true, Exclusive: true}}
	return wire, Planning{Command: command, Cred: roleOwner, Allocation: alloc}
}

// lookup is a READ_REQUEST LOOKUP of name under the root from role from.
func (b *roleBus) lookup(from int, name string) (record.NormalControl, error) {
	w := b.w
	v := w.authority.Volumes[0].Volume
	q := record.ReadRequest{Kind: 1, Read: sim.UUID(w.seed, "read/"+name), Volume: v, View: w.view, Object: record.ObjectID{Home: v, Allocation: sim.UUID(1, "root")}, Name: &name,
		Credentials: record.Credentials{UID: roleOwner.UID, GID: roleOwner.GID}}
	return w.nodes[roleA].r.Reads().Serve(w.t.Context(), record.NormalControl{Header: b.header(from, roleA), Payload: q})
}

// refusedBeforeReady checks that nothing reaches the Machine, the origin or
// the read server: every inbound path is refused ErrNotReady.
func (b *roleBus) refusedBeforeReady(q record.Request, p Planning, stage string) {
	w := b.w
	a := w.nodes[roleA].r
	h := b.header(roleC, roleA)
	if _, err := a.Request(w.t.Context(), record.NormalControl{Header: h, Payload: q}, p); !errors.Is(err, ErrNotReady) {
		w.t.Fatalf("%s: REQUEST sequenced: %v", stage, err)
	}
	if err := a.Control(w.t.Context(), record.NormalControl{Header: h, Payload: record.Durable{}}); !errors.Is(err, ErrNotReady) {
		w.t.Fatalf("%s: DURABLE handled: %v", stage, err)
	}
	if _, err := b.lookup(roleC, "x"); !errors.Is(err, ErrNotReady) {
		w.t.Fatalf("%s: read served: %v", stage, err)
	}
	if _, err := w.nodes[roleC].r.Origin(); !errors.Is(err, ErrNotReady) {
		w.t.Fatalf("%s: origin built: %v", stage, err)
	}
}

// Three nodes with real role state: A builds the Machine, its committed
// view (from a real local store), memory recipient and read server on
// install; each origin is built on its READY session with M. Before the
// authority and before READY nothing is sequenced, handled or served. An
// admitted O (C) submits, A sequences through the real Machine, C's real
// origin stages, commits and replies once A published, and C's read on its
// READY session is answered from A's committed view at that cut. A's
// manifests carry its newest published cut (coverage from role state).
func TestThreeNodesRealMachineAndOrigin(t *testing.T) {
	for seed := uint64(1); seed <= 8; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { runRoles(t, seed) })
	}
}

func runRoles(t *testing.T, seed uint64) {
	w, b := newRoleWorld(t, seed)
	q, p := b.claim(roleC, "file")
	b.refusedBeforeReady(q, p, "before authority")
	w.install()
	b.refusedBeforeReady(q, p, "before READY")
	b.connectAll()
	first := b.manifest(roleA, b.sessions[[2]int{roleA, roleC}])
	if first.Visible != nil {
		t.Fatal("A's manifest names a cut before publishing")
	}
	b.request(q, p)
	b.wantUnresolvedWhileStaged(q.Operation)
	if err := b.drain(); err != nil {
		t.Fatal(err)
	}
	b.wantResolved()
	q2, p2 := b.claim(roleC, "second")
	b.request(q2, p2)
	if err := b.drain(); err != nil {
		t.Fatal(err)
	}
	b.wantSenderChecked()
	b.wantPublished(map[string]fsapi.ObjectID{"file": p.Allocation, "second": p2.Allocation}, q.Operation, q2.Operation)
	b.wantReturnAfterClose(q.Operation)
}

// request queues REQUEST C -> A on their session.
func (b *roleBus) request(q record.Request, p Planning) {
	b.enqueue(func() error {
		_, err := b.w.nodes[roleA].r.Request(b.w.t.Context(), record.NormalControl{Header: b.header(roleC, roleA), Payload: q}, p)
		return err
	})
}

// wantResolved: once A published C's slot, C's coverage lists no grant.
func (b *roleBus) wantResolved() {
	r := b.w.nodes[roleC].r
	if c, err := r.roles.coverage(r.hash, false); err != nil || len(c.Unresolved) != 0 {
		b.w.t.Fatalf("C's coverage after publication: %+v %v", c, err)
	}
}

// wantSenderChecked replays C's own fragment and its DURABLE for its choice
// on B's session: A refuses both, as frames from another sender.
func (b *roleBus) wantSenderChecked() {
	w := b.w
	a, h := w.nodes[roleA].r, b.header(roleB, roleA)
	if err := a.Data(w.t.Context(), h, b.sent[record.NormalFragmentKind]); !errors.Is(err, fsapi.Permission) {
		w.t.Fatalf("C's fragment accepted from B: %v", err)
	}
	choice, err := record.NormalReference(b.sent[record.NormalChoiceKind])
	if err != nil {
		w.t.Fatal(err)
	}
	d := record.Durable{Stream: choice.Stream, Through: choice.Sequence, Last: choice}
	if err := a.Control(w.t.Context(), record.NormalControl{Header: h, Payload: d}); !errors.Is(err, fsapi.Invalid) || !strings.Contains(err.Error(), "from its sender") {
		w.t.Fatalf("C's DURABLE accepted from B: %v", err)
	}
}

// wantUnresolvedWhileStaged delivers until C's origin staged A's grant and
// checks that C's coverage then lists that grant as unresolved.
func (b *roleBus) wantUnresolvedWhileStaged(op record.UUID) {
	w := b.w
	for len(b.queue) > 0 {
		f := b.queue[0]
		b.queue = b.queue[1:]
		if err := f(); err != nil {
			w.t.Fatal(err)
		}
		o, err := w.nodes[roleC].r.Origin()
		if err != nil {
			w.t.Fatal(err)
		}
		if st, _ := o.Status(op); st.State == origin.Staged {
			c, err := w.nodes[roleC].r.roles.coverage(w.nodes[roleC].r.hash, false)
			if err != nil || len(c.Unresolved) != 1 || c.Unresolved[0] != *st.Grant {
				w.t.Fatalf("C's coverage while staged: %+v %v", c, err)
			}
			return
		}
	}
	w.t.Fatal("C never staged A's grant")
}

// wantReturnAfterClose: wantPublished reconnected A-C, which closed the
// session C's origin was bound to. Nothing was in doubt, so the same origin
// went on. A session that ends with a REQUEST out gates it, and the next one
// does not lift that.
func (b *roleBus) wantReturnAfterClose(op record.UUID) {
	w := b.w
	r := w.nodes[roleC].r
	o, err := r.Origin()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := r.OriginGate(); err != nil {
		w.t.Fatalf("the origin did not return: %v", err)
	}
	q := b.claims[op] // the bound claim under a new identity
	q.Operation = sim.UUID(w.seed, "op/after")
	if _, err := o.Submit(w.t.Context(), q); err != nil {
		w.t.Fatalf("submit on the next session: %v", err)
	}
	b.queue = nil // the REQUEST is lost with the session
	b.connectAll()
	if again, err := r.Origin(); err != nil || again != o || r.Ready() != nil {
		w.t.Fatalf("the origin was rebuilt, or C is not READY: %v %v", err, r.Ready())
	}
	q.Operation = sim.UUID(w.seed, "op/after that")
	if _, err := o.Submit(w.t.Context(), q); !errors.Is(err, origin.ErrBlocked) || !errors.Is(r.OriginGate(), origin.ErrAway) {
		w.t.Fatalf("an origin in doubt accepted work: %v", err)
	}
}

// wantPublished checks C's origin replied, C's read is served at A's
// newest published cut, and A's next manifest names that cut.
func (b *roleBus) wantPublished(objects map[string]fsapi.ObjectID, ops ...record.UUID) {
	w := b.w
	o, err := w.nodes[roleC].r.Origin()
	if err != nil {
		w.t.Fatal(err)
	}
	for _, op := range ops {
		if st, _ := o.Status(op); st.State != origin.Replied || len(b.replies) != 0 {
			w.t.Fatalf("C's operation: %+v, replies %v", st, b.replies)
		}
	}
	cl, err := w.nodes[roleA].r.roles.closureFor(w.nodes[roleA].r.hash)
	if err != nil {
		w.t.Fatal(err)
	}
	cut, ok := cl.published.Newest()
	if !ok || cut.Slot.Serial != uint64(len(ops)) {
		w.t.Fatalf("A published %v", cut)
	}
	for name, object := range objects {
		reply, err := b.lookup(roleC, name)
		if err != nil {
			w.t.Fatalf("READY read: %v", err)
		}
		if r := reply.Payload.(record.ReadReply); r.Code != 0 || r.Object == nil || *r.Object != object || r.Cut != cut {
			w.t.Fatalf("read reply %+v", r)
		}
	}
	id, errs := w.connect(roleA, roleC)
	if errs[0] != nil || errs[1] != nil {
		w.t.Fatal(errs)
	}
	if m := b.manifest(roleA, id); m.Visible == nil || *m.Visible != cut || *m.Selected != cut {
		w.t.Fatal("A's manifest does not carry its newest published cut")
	}
	b.sessions[[2]int{roleA, roleC}] = id
}

func (b *roleBus) manifest(i int, id fsapi.UUID) record.SessionManifest {
	raw, err := b.w.nodes[i].r.Manifest(id)
	if err != nil {
		b.w.t.Fatal(err)
	}
	c, err := record.DecodeControl(raw)
	if err != nil {
		b.w.t.Fatal(err)
	}
	return c.Payload.(record.SessionManifest)
}

// simLimits bound the sim's committed views.
var simLimits = logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 64, Claims: 64, Handles: 256, Readers: 8, Dependencies: 64, Identities: 128}
