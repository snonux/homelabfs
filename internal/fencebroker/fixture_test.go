package fencebroker

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func uid(b byte) record.UUID { return record.UUID{0: 0x42, 15: b} }

func hashOf(b byte) record.Hash {
	var h record.Hash
	for i := range h {
		h[i] = b
	}
	return h
}

func seedKey(b byte) ed25519.PrivateKey {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = b
	}
	return ed25519.NewKeyFromSeed(seed)
}

var (
	brokerKey = seedKey(0x11)
	hostBoot  = uid(0x82)
	boot      = uid(0x83)
	t0        = time.Unix(1_800_000_000, 0)
)

func fixtureAllowlist() codec.Allowlist {
	targets := make([]codec.EnrolledTarget, 0, 3)
	for i, name := range codec.EnrolledNames {
		n := byte(i)
		targets = append(targets, codec.EnrolledTarget{
			Name: name, VM: uid(0x10 + n), Node: uid(0x20 + n), Cluster: uid(0x30),
			ConfigPath:   "/zroot/bhyve/homelabfs-lab/" + name + "/" + name + ".conf",
			ConfigSHA256: hashOf(0xc0 + n),
			Datasets:     []uint64{1000 + uint64(n)},
			Disks:        []record.Hash{hashOf(0xd0 + n)},
		})
	}
	var key [32]byte
	copy(key[:], brokerKey.Public().(ed25519.PublicKey))
	return codec.Allowlist{HostKeySHA256: hashOf(0xa1), Datastore: codec.Datastore, Root: codec.DatastoreRoot, AttestationKey: key, Targets: targets}
}

var encodedAllowlist = sync.OnceValues(func() ([]byte, error) { return codec.EncodeAllowlist(fixtureAllowlist()) })

func allowlistBytes(t testing.TB) []byte {
	t.Helper()
	b, err := encodedAllowlist()
	if err != nil {
		t.Fatal(err)
	}
	return slices.Clone(b)
}

// oldLaunch is the launch of the VM with index i that a request fences.
func oldLaunch(i byte) codec.NodeLaunch {
	return codec.NodeLaunch{Node: uid(0x20 + i), Incarnation: uid(0x60 + i), Launch: uid(0x68 + i)}
}

func authority(volume byte, epoch uint64) record.Authority {
	return record.Authority{
		Volume: uid(volume), Generation: uid(0x51), Configuration: uid(0x52),
		Epoch: epoch, Owner: uid(0x20), Partner: uid(0x21),
		Members:         []record.UUID{uid(0x20), uid(0x21), uid(0x22)},
		CoordinatorTerm: 7, OwnerIncarnation: uid(0x60), PartnerIncarnation: uid(0x61),
	}
}

var planDigest = hashOf(0x99)

// request builds a form-1 request fencing VM index vm with the given nonce.
func request(t testing.TB, vm, nonce byte) codec.Request {
	t.Helper()
	return codec.Request{
		Form: codec.Form1, Run: uid(0x70), PolicySHA256: codec.PolicyDigest(),
		AllowlistSHA256: sha256.Sum256(allowlistBytes(t)), Recovery: uid(0x71),
		Target: codec.Target{VM: uid(0x10 + vm), Launch: oldLaunch(vm)},
		Form1: codec.Form1Binding{
			PlanSHA256:   planDigest,
			Predecessors: []record.Authority{authority(0x01, 4), authority(0x02, 4)},
			Successors:   []record.Authority{authority(0x01, 5), authority(0x02, 5)},
		},
		ServingGenerations: []record.UUID{uid(0x73)},
		Views:              []record.UUID{uid(0x75), uid(0x76)},
		Nonce:              hashOf(nonce),
		Authorization:      record.Artifact{Kind: 6, ID: uid(0x77), Length: 512, SHA256: hashOf(0x66)},
	}
}

func encode(t testing.TB, r codec.Request) []byte {
	t.Helper()
	b, err := codec.EncodeRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// collateral is every role the fixture VMs host.
func collateral() []Role {
	return []Role{
		{Kind: RoleSequencer, Subject: uid(0x01)},
		{Kind: RoleReplica, Subject: uid(0x02)},
		{Kind: RoleEtcd, Subject: uid(0x90)},
		{Kind: RoleMount, Subject: uid(0x75)},
		{Kind: RoleMount, Subject: uid(0x76)},
	}
}

func fixturePlan() Plan {
	return Plan{
		Run: uid(0x70), Recovery: uid(0x71), Form: codec.Form1, PlanSHA256: planDigest,
		Targets: []PlanTarget{{VM: uid(0x10), Collateral: collateral()}, {VM: uid(0x11), Collateral: collateral()}},
	}
}

// fakeClock only moves when the fakes or Sleep move it.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }

func (c *fakeClock) Advance(d time.Duration) { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.Advance(d)
	return nil
}

// vmState is the fake host's view of one VM launch.
type vmState struct {
	running bool
	exitIn  int // observations until a signalled VM exits; <0 never (paused)
}

// fakeExecutor models the host supervisor. Knobs set per test.
type fakeExecutor struct {
	mu    sync.Mutex
	t     testing.TB
	clock *fakeClock
	store Reader
	vms   map[record.UUID]*vmState

	stopCalls, observeCalls int
	stopDelay, observeDelay time.Duration
	loseStopReply           int // next n Stop calls act but reply with an error
	failStop                int // next n Stop calls fail without acting
	exitAfter               int // observations after a signal until exit; <0 never
	staleLaunch             *codec.NodeLaunch
	notContinuous           bool
	hostBoot                record.UUID
	inventory               []Role
	inventoryErr            error
	onLook                  func() // called at each look, with the lock held
	present                 []codec.GuestViews
	up                      map[record.UUID]bool // for Look only: what runs on the host
	standing                func(Standing) (Standing, error)
	asked                   int // calls of Look
}

// Present says that the first VM has the views of its request in its old launch, or what
// the test set.
func (f *fakeExecutor) Present(_ context.Context, allow codec.Allowlist, _ codec.EnrolledTarget, _ record.UUID) ([]codec.GuestViews, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.present != nil {
		return slices.Clone(f.present), "inventory", f.inventoryErr
	}
	return presentAt(allow, oldLaunch(0), uid(0x75), uid(0x76)), "inventory", f.inventoryErr
}

// presentAt is an inventory of all guests with these views in the first, looked at in l.
func presentAt(allow codec.Allowlist, l codec.NodeLaunch, views ...record.UUID) (out []codec.GuestViews) {
	for i, t := range allow.Targets {
		g := codec.GuestViews{Target: codec.Target{VM: t.VM, Launch: oldLaunch(byte(i))}}
		if i == 0 {
			g.Target.Launch, g.Views = l, views
		}
		out = append(out, g)
	}
	return out
}

func newExecutor(t testing.TB, clock *fakeClock, store Reader) *fakeExecutor {
	return &fakeExecutor{t: t, clock: clock, store: store, vms: map[record.UUID]*vmState{}, up: map[record.UUID]bool{}, hostBoot: hostBoot, inventory: collateral()}
}

func (f *fakeExecutor) vm(id record.UUID) *vmState {
	v, ok := f.vms[id]
	if !ok {
		v = &vmState{running: true, exitIn: -2}
		f.vms[id] = v
	}
	return v
}

// Stop requires the durable tombstone revoking the launch before it acts.
func (f *fakeExecutor) Stop(_ context.Context, c Call) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCalls++
	f.clock.Advance(f.stopDelay)
	g, err := f.store.Get(guardPath(c.Target.VM))
	if err != nil {
		f.t.Errorf("stop signalled without a durable tombstone: %v", err)
		return err
	}
	tomb, err := decodeTombstone(g)
	if err != nil || !tomb.revokes(c.Launch) {
		f.t.Errorf("stop signalled before the tombstone revoked the launch: %v", err)
	}
	if f.failStop > 0 {
		f.failStop--
		return errors.New("transport: connection refused")
	}
	v := f.vm(c.Target.VM)
	if v.exitIn == -2 {
		v.exitIn = f.exitAfter
	}
	if f.loseStopReply > 0 {
		f.loseStopReply--
		return errors.New("transport: reply lost")
	}
	return nil
}

func (f *fakeExecutor) Observe(_ context.Context, c Call) (Observation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.observeCalls++
	f.clock.Advance(f.observeDelay)
	v := f.vm(c.Target.VM)
	if v.running && v.exitIn >= 0 {
		if v.exitIn == 0 {
			v.running = false
		} else {
			v.exitIn--
		}
	}
	launch := c.Launch
	if f.staleLaunch != nil {
		launch = *f.staleLaunch
	}
	return Observation{
		Launch: launch, Exited: !v.running, NoDomain: !v.running, NoReplacement: true,
		Continuous: !f.notContinuous, HostBoot: f.hostBoot, Stopped: f.clock.Now(),
	}, nil
}

// Look says that nothing opens a guest, unless the test says so, and shows one that a test started past or by the guard.
func (f *fakeExecutor) Look(_ context.Context, t codec.EnrolledTarget, _ time.Time) (Standing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	f.clock.Advance(f.observeDelay)
	s := Standing{HostBoot: f.hostBoot, NoPermit: true, Closed: true, NoProcess: !f.up[t.VM], NoContext: !f.up[t.VM]}
	if f.standing != nil {
		return f.standing(s)
	}
	return s, nil
}

func (f *fakeExecutor) Roles(_ context.Context, _ codec.Allowlist, _ codec.EnrolledTarget, _ codec.Request) (Found, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onLook != nil {
		f.onLook()
	}
	return Found{Roles: slices.Clone(f.inventory), Evidence: "inventory"}, f.inventoryErr
}

type authorizer struct{ err error }

func (a authorizer) Authorize(context.Context, codec.Request) (string, error) {
	return "authorization", a.err
}

type rig struct {
	t     testing.TB
	clock *fakeClock
	store *MemStore
	exec  *fakeExecutor
	auth  authorizer
	b     *Broker
}

func newRig(t testing.TB) *rig {
	t.Helper()
	store := NewMemStore()
	if err := store.Put(AllowlistPath, allowlistBytes(t)); err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{now: t0}
	r := &rig{t: t, clock: clock, store: store, exec: newExecutor(t, clock, store)}
	r.restart()
	return r
}

func (r *rig) config() Config {
	return Config{
		Profile: ProfileNative, Store: r.store, Executor: r.exec, Collateral: r.exec,
		Authorizer: r.auth, Clock: r.clock, Key: brokerKey, HostBoot: hostBoot, Boot: boot,
		Plans: []Plan{fixturePlan()},
	}
}

// restart builds a new broker over the same durable store, as after a
// broker process restart.
// submitTwice submits raw, and once more after its 120 s if a refusal leaves it open.
func (r *rig) submitTwice(raw []byte) (Result, error) {
	r.t.Helper()
	res, err := r.b.Submit(r.t.Context(), raw)
	if !errors.Is(err, ErrCollateral) {
		return res, err
	}
	if st, err := readState(r.store, sha256.Sum256(raw)); err != nil || st.Step.terminal() {
		r.t.Errorf("ended by an early refusal: %+v %v", st, err)
	}
	r.clock.Advance(TotalBudget)
	return r.b.Submit(r.t.Context(), raw)
}

func (r *rig) restart() {
	r.t.Helper()
	r.store.Restart()
	b, err := New(r.config())
	if err != nil {
		r.t.Fatalf("New: %v", err)
	}
	r.b = b
}

func (r *rig) audit() []AuditEvent {
	r.t.Helper()
	recs, err := r.b.Audit()
	if err != nil {
		r.t.Fatal(err)
	}
	ev := make([]AuditEvent, len(recs))
	for i, a := range recs {
		ev[i] = a.Event
	}
	return ev
}
