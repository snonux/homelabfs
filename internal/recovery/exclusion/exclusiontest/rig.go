// Package exclusiontest is a fence broker for tests of C3: the real state machine and signatures (internal/fencebroker)
// over a store in RAM and a host with guests that only pretend to run. It is for tests only. It shows nothing about a real
// host, its supervisor, or the way of a request from a node to it.
package exclusiontest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/transport"
)

// ID is a UUID that no fixture of a takeover has.
func ID(kind, n byte) (u record.UUID) { u[0], u[1], u[15] = 0xf0, kind, n; return u }

// Clock is the time of the broker and of the node. It moves by Sleep and Advance alone.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *Clock) Now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *Clock) Advance(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.now = c.now.Add(d) }

// Sleep implements fencebroker.Clock.
func (c *Clock) Sleep(ctx context.Context, d time.Duration) error {
	c.Advance(d)
	return ctx.Err()
}

// NewTimer implements transport.Clock.
func (c *Clock) NewTimer(d time.Duration) transport.Timer { return transport.WallClock().NewTimer(d) }

// WithTimeout implements transport.Clock.
func (c *Clock) WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, d)
}

// Guest is one guest of the host.
type Guest struct {
	Target  codec.Target
	Running bool
	Hangs   bool // it does not follow a stop
	Unseen  bool // its supervisor did not see how it ended
	Permit  bool // anybody can start it, by a permit that the launch guard left
	Open    bool // its launch guard does not close every way
	Views   []record.UUID
	stops   int
}

// Rig is a host with its broker, and the client of one node.
type Rig struct {
	T         testing.TB
	Clock     *Clock
	Allowlist []byte
	Volume    record.UUID // every guest has a replica of it
	Key       ed25519.PrivateKey
	Guests    []*Guest
	Store     *fencebroker.MemStore
	Copy      *fencebroker.MemStore
	Broker    *fencebroker.Broker
	// Kernel is the machine of the guests and its boot, as the launch guard and the broker read it.
	Kernel fencebroker.Kernel
	// OldGuard: the launch guard is from before the record of a start, and writes none.
	OldGuard bool

	// Inventory is what tells the broker the roles of a guest, and Planned the roles that the plan of a run names for it. Without
	// them both are what the rig knows of the guest, so that no plan is ever refused.
	Inventory fencebroker.Collateral
	Planned   func(*Guest) []fencebroker.Role

	// Refuse is why no stop is approved, nil if one is.
	Refuse error
	// Before is called before each call of the client, with its name and the bytes or the question. An error is what
	// the client says; the call is not made.
	Before func(call string, sent any) error
	// After can take or change an answer.
	After func(call string, answer []byte, err error) ([]byte, error)
	// Asked and Sent are the questions and the requests that came to the broker, in their order.
	Asked []codec.StopQuestion
	Sent  [][]byte

	mu    sync.Mutex
	plans []fencebroker.Plan
}

// New has a guest for each node, each in its first launch and running. Allowlists name three guests at most.
func New(t testing.TB, cluster record.UUID, nodes ...record.UUID) *Rig {
	t.Helper()
	r := &Rig{T: t, Clock: &Clock{now: time.Unix(1_800_000_000, 0)}, Key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32)), Store: fencebroker.NewMemStore(), Copy: fencebroker.NewMemStore(),
		Kernel: fencebroker.Kernel{Host: record.Hash{4}, Boot: ID(4, 1)}}
	a := codec.Allowlist{HostKeySHA256: record.Hash{1}, Datastore: codec.Datastore, Root: codec.DatastoreRoot}
	copy(a.AttestationKey[:], r.Key.Public().(ed25519.PublicKey))
	for i, n := range nodes {
		name, b := codec.EnrolledNames[i], byte(i+1)
		a.Targets = append(a.Targets, codec.EnrolledTarget{Name: name, VM: ID(1, b), Node: n, Cluster: cluster, ConfigPath: "/zroot/bhyve/homelabfs-lab/" + name + ".conf",
			ConfigSHA256: record.Hash{2, b}, Datasets: []uint64{uint64(b)}, Disks: []record.Hash{{3, b}}})
		r.Guests = append(r.Guests, &Guest{Target: codec.Target{VM: ID(1, b), Launch: Launch(n, b)}, Running: true})
	}
	var err error
	if r.Allowlist, err = codec.EncodeAllowlist(a); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*fencebroker.MemStore{r.Store, r.Copy} {
		if err := s.Put(fencebroker.AllowlistPath, r.Allowlist); err != nil {
			t.Fatal(err)
		}
	}
	for _, g := range r.Guests {
		if err := r.starts(g); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// starts is the launch guard: it permits and records the launch that g has.
func (r *Rig) starts(g *Guest) error {
	store, err := fencebroker.WithCopy(r.Store, r.Copy)
	if err != nil {
		return err
	}
	if r.OldGuard {
		return fencebroker.PermitLaunch(store, g.Target.VM, g.Target.Launch)
	}
	return fencebroker.RecordStart(store, g.Target.VM, g.Target.Launch, r.Kernel)
}

// Forget makes the store one of an older guard, which recorded no start. It has to come before all that the broker does.
func (r *Rig) Forget() {
	r.T.Helper()
	names, err := r.Store.List("")
	if err != nil {
		r.T.Fatal(err)
	}
	for _, n := range names {
		if n != fencebroker.AllowlistPath {
			r.Store.Delete(n)
		}
	}
	r.OldGuard = true
}

// PowerCut ends every guest at once with the host, so that nobody saw how, and starts the host again. No guest runs then.
func (r *Rig) PowerCut() {
	r.T.Helper()
	r.mu.Lock()
	for _, g := range r.Guests {
		g.Running, g.Unseen = false, true
	}
	r.Kernel.Boot[15]++
	r.mu.Unlock()
	if r.Broker != nil {
		r.Restart()
	}
}

// Launch is the launch n of the guest of a node.
func Launch(node record.UUID, n byte) codec.NodeLaunch {
	return codec.NodeLaunch{Node: node, Incarnation: ID(2, n), Launch: ID(3, n)}
}

// Guest is that of a node.
func (r *Rig) Guest(node record.UUID) *Guest {
	i := slices.IndexFunc(r.Guests, func(g *Guest) bool { return g.Target.Launch.Node == node })
	return r.Guests[i]
}

// Stops counts the stops that the host got for a guest.
func (r *Rig) Stops(node record.UUID) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.Guest(node).stops
}

// Boot starts the guest of a node again by the launch guard: under a grant of the broker if it was fenced. Without one the guard refuses
// a fenced guest, and somebody goes round it.
func (r *Rig) Boot(node record.UUID, n byte, granted bool) codec.NodeLaunch {
	r.T.Helper()
	g, l := r.Guest(node), Launch(node, n)
	if granted {
		if err := r.Broker.AuthorizeRecoveryLaunch(r.T.Context(), g.Target.VM, l, artifact(100+int(n))); err != nil {
			r.T.Fatal(err)
		}
	}
	g.Target.Launch, g.Running, g.Unseen, g.Views = l, true, false, nil
	if err := r.starts(g); err != nil && (granted || !errors.Is(err, fencebroker.ErrInhibited)) {
		r.T.Fatal(err)
	}
	return l
}

// Kept is the store of the broker with its copy at one time.
type Kept struct{ store, copy *fencebroker.MemStore }

// Keep copies the store and its copy.
func (r *Rig) Keep() Kept { return Kept{r.clone(r.Store), r.clone(r.Copy)} }

// PutBack starts the broker over what the store and the copy held then. The host is as it is.
func (r *Rig) PutBack(k Kept) {
	r.Store, r.Copy = r.clone(k.store), r.clone(k.copy)
	r.Restart()
}

func (r *Rig) clone(s *fencebroker.MemStore) *fencebroker.MemStore {
	r.T.Helper()
	out := fencebroker.NewMemStore()
	names, err := s.List("")
	for _, n := range names {
		var raw []byte
		if raw, err = s.Get(n); err == nil {
			err = out.Put(n, raw)
		}
		if err != nil {
			break
		}
	}
	if err != nil {
		r.T.Fatal(err)
	}
	return out
}

// Fence is a stop of the guest of a node that has nothing to do with the attempt of a test, as a person has one recorded
// before a guest starts again.
func (r *Rig) Fence(node record.UUID, predecessor record.Authority) {
	r.T.Helper()
	r.FenceTo(node, predecessor, fencebroker.Completed)
}

// FenceTo is Fence, which has to end so.
func (r *Rig) FenceTo(node record.UUID, predecessor record.Authority, outcome fencebroker.Outcome) {
	r.T.Helper()
	if res, err := r.stop(node, predecessor); err != nil || res.Outcome != outcome {
		r.T.Fatal(res, err)
	}
}

// StopOf is Fence that may fail.
func (r *Rig) StopOf(node record.UUID, predecessor record.Authority) error {
	r.T.Helper()
	_, err := r.stop(node, predecessor)
	return err
}

func (r *Rig) stop(node record.UUID, predecessor record.Authority) (fencebroker.Result, error) {
	r.T.Helper()
	recovery := ID(5, byte(len(r.plans)+1))
	run, err := r.Run(r.T.Context(), recovery, codec.Target{})
	if err != nil {
		r.T.Fatal(err)
	}
	next := predecessor
	next.Epoch, next.CoordinatorTerm = next.Epoch+1, next.CoordinatorTerm+1
	raw, err := codec.EncodeRequest(codec.Request{Form: codec.Form1, Run: run, PolicySHA256: codec.PolicyDigest(), AllowlistSHA256: sha256.Sum256(r.Allowlist), Recovery: recovery,
		Target: r.Guest(node).Target, Form1: codec.Form1Binding{PlanSHA256: PlanDigest, Predecessors: []record.Authority{predecessor}, Successors: []record.Authority{next}},
		ServingGenerations: []record.UUID{ID(7, 1)}, Nonce: record.Hash{5, byte(len(r.plans))}, Authorization: artifact(200 + len(r.plans))})
	if err != nil {
		r.T.Fatal(err)
	}
	return r.Broker.Submit(r.T.Context(), raw)
}

func artifact(n int) record.Artifact {
	return record.Artifact{Kind: 6, ID: ID(6, byte(n)), Length: 9, SHA256: record.Hash{6, byte(n)}}
}

// PlanDigest is that of the plan of every run here.
var PlanDigest = record.Hash{0x99}

// Run implements exclusion.Orders: each attempt has a run of its own, and the broker process is started with its plan.
func (r *Rig) Run(_ context.Context, attempt record.UUID, _ codec.Target) (record.UUID, error) {
	run := attempt
	run[1] = 0xee
	if !slices.ContainsFunc(r.plans, func(p fencebroker.Plan) bool { return p.Run == run }) {
		p := fencebroker.Plan{Run: run, Recovery: attempt, Form: codec.Form1, PlanSHA256: PlanDigest}
		for _, g := range r.Guests {
			p.Targets = append(p.Targets, fencebroker.PlanTarget{VM: g.Target.VM, Collateral: r.roles(g)})
		}
		r.plans = append(r.plans, p)
		r.Restart()
	}
	return run, nil
}

func (r *Rig) roles(g *Guest) []fencebroker.Role {
	if r.Planned != nil {
		return r.Planned(g)
	}
	out := []fencebroker.Role{{Kind: fencebroker.RoleReplica, Subject: r.Volume}}
	for _, v := range g.Views {
		out = append(out, fencebroker.Role{Kind: fencebroker.RoleMount, Subject: v})
	}
	return out
}

// Restart is a new broker process over the same store.
func (r *Rig) Restart() {
	r.T.Helper()
	store, err := fencebroker.WithCopy(r.Store, r.Copy)
	if err != nil {
		r.T.Fatal(err)
	}
	inventory := r.Inventory
	if inventory == nil {
		inventory = host{r}
	}
	b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: store, Executor: host{r}, Collateral: inventory, Authorizer: host{r}, Clock: r.Clock, Key: r.Key,
		HostBoot: r.Kernel.Boot, Boot: ID(4, 200), Plans: r.plans, Kernel: func() (fencebroker.Kernel, error) { return r.Kernel, nil }})
	if err != nil {
		r.T.Fatal(err)
	}
	r.Broker = b
}

// Stop implements exclusion.Orders.
func (r *Rig) Stop(_ context.Context, _ exclusion.Order, earlier []record.Artifact) (record.Hash, record.Artifact, error) {
	if r.Refuse != nil {
		return record.Hash{}, record.Artifact{}, r.Refuse
	}
	return PlanDigest, artifact(len(earlier) + 1), nil
}

// host is what the broker sees of the machine and of the inventory.
type host struct{ *Rig }

func (h host) on(vm record.UUID) *Guest {
	i := slices.IndexFunc(h.Guests, func(g *Guest) bool { return g.Target.VM == vm })
	return h.Guests[i]
}

// Stop implements fencebroker.Executor.
func (h host) Stop(_ context.Context, c fencebroker.Call) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	g := h.on(c.Target.VM)
	if g.Target.Launch != c.Launch {
		return errors.New("another launch runs")
	}
	if g.stops++; !g.Hangs {
		g.Running = false
	}
	return nil
}

// Observe implements fencebroker.Executor.
func (h host) Observe(_ context.Context, c fencebroker.Call) (fencebroker.Observation, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	g := h.on(c.Target.VM)
	mine := g.Target.Launch == c.Launch
	gone := mine && !g.Running
	return fencebroker.Observation{Launch: c.Launch, Exited: gone, NoDomain: gone, NoReplacement: mine, Continuous: !g.Unseen, HostBoot: h.Kernel.Boot, Stopped: h.Clock.Now()}, nil
}

// ArmLaunch implements brokerrun.Host: only a launch that runs can be watched from now on.
func (h host) ArmLaunch(_ context.Context, c fencebroker.Call) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if g := h.on(c.Target.VM); !g.Running || g.Target.Launch != c.Launch {
		return errors.New("this launch does not run")
	}
	return nil
}

// Host is the way of a broker process to the guests, which is also what it finds in them.
type Host interface {
	fencebroker.Executor
	fencebroker.Looker
	fencebroker.Collateral
	ArmLaunch(ctx context.Context, c fencebroker.Call) error
}

// Host gives it for a broker of the test's own.
func (r *Rig) Host() Host { return host{r} }

// Look implements fencebroker.Looker. A guest that runs is there, whoever started it.
func (h host) Look(_ context.Context, t codec.EnrolledTarget, _ time.Time) (fencebroker.Standing, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	g := h.on(t.VM)
	return fencebroker.Standing{HostBoot: h.Kernel.Boot, NoPermit: !g.Permit, Closed: !g.Open, NoProcess: !g.Running, NoContext: !g.Running}, nil
}

// Roles implements fencebroker.Collateral.
func (h host) Roles(_ context.Context, _ codec.Allowlist, t codec.EnrolledTarget, _ codec.Request) (fencebroker.Found, error) {
	return fencebroker.Found{Roles: h.roles(h.on(t.VM)), Evidence: "inventory"}, nil
}

// Present implements fencebroker.Collateral.
func (h host) Present(context.Context, codec.Allowlist, codec.EnrolledTarget, record.UUID) (out []codec.GuestViews, _ string, _ error) {
	for _, g := range h.Guests {
		out = append(out, codec.GuestViews{Target: g.Target, Views: slices.Clone(g.Views)})
	}
	return out, "inventory", nil
}

// Authorize implements fencebroker.Authorizer.
func (h host) Authorize(context.Context, codec.Request) (string, error) { return "authorization", nil }

func (r *Rig) before(call string, sent any) error {
	if r.Before == nil {
		return nil
	}
	return r.Before(call, sent)
}

func (r *Rig) after(call string, answer []byte, err error) ([]byte, error) {
	if r.After == nil {
		return answer, err
	}
	return r.After(call, answer, err)
}

// Client gives the client of the broker for a node.
func (r *Rig) Client() exclusion.Broker { return client{r} }

type client struct{ r *Rig }

// Submit implements exclusion.Broker.
func (c client) Submit(ctx context.Context, request []byte) (exclusion.Result, error) {
	if err := c.r.before("submit", request); err != nil {
		return exclusion.Result{}, err
	}
	c.r.Sent = append(c.r.Sent, bytes.Clone(request))
	res, err := c.r.Broker.Submit(ctx, request)
	if err != nil {
		err = fmt.Errorf("%w: %w", exclusion.ErrRefused, err)
	}
	if err == nil && res.Outcome == fencebroker.Completed && record.Hash(sha256.Sum256(res.Attestation)) != res.Ref {
		c.r.T.Error("the broker names another attestation")
	}
	raw, err := c.r.after("submit", res.Attestation, err)
	if err != nil {
		return exclusion.Result{}, err
	}
	return exclusion.Result{Attestation: raw, Unknown: res.Outcome == fencebroker.Unknown, Reason: res.Reason}, nil
}

// RecordedStop implements exclusion.Broker.
func (c client) RecordedStop(ctx context.Context, q codec.StopQuestion) ([]byte, error) {
	if err := c.r.before("question", q); err != nil {
		return nil, err
	}
	c.r.Asked = append(c.r.Asked, q)
	raw, err := c.r.Broker.RecordedStop(ctx, q)
	if errors.Is(err, fencebroker.ErrNotFound) {
		err = fmt.Errorf("%w: %w", exclusion.ErrNotStopped, err)
	}
	return c.r.after("question", raw, err)
}

// Current implements exclusion.Broker.
func (c client) Current(_ context.Context, vm record.UUID, l codec.NodeLaunch, g codec.GuardBinding) error {
	if err := c.r.before("guard", g); err != nil {
		return err
	}
	_, err := c.r.after("guard", nil, c.r.Broker.Current(vm, l, g))
	return err
}
