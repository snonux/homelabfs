package authz

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// switchFloor closes every authority whose first volume epoch is below min.
type switchFloor struct {
	mu  sync.Mutex
	min uint64
}

func (f *switchFloor) raise(e uint64) { f.mu.Lock(); f.min = e; f.mu.Unlock() }
func (f *switchFloor) Closed(a record.NormalAuthority) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a.Volumes[0].Epoch < f.min {
		return errors.New("closed")
	}
	return nil
}

// TestPromiseFloorClosesLiveSessions: a floor raised after READY refuses
// every frame and session right away, even after ExpectIncarnation.
func TestPromiseFloorClosesLiveSessions(t *testing.T) {
	floor := &switchFloor{}
	a, err := New(nodeA)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetPromiseFloor(floor); err != nil {
		t.Fatal(err)
	}
	if err := a.Install(authority()); err != nil {
		t.Fatal(err)
	}
	if err := a.ExpectIncarnation(nodeO); err != nil {
		t.Fatal(err)
	}
	session := id(0xd1)
	ready(t, a, nodeO, session)
	f := control(t, "cancel", nodeO, nodeA, session)
	if err := a.Check(ident(nodeO), f, transport.Incoming); err != nil {
		t.Fatalf("open authority refused: %v", err)
	}
	floor.raise(8) // a promise above epoch 7 was accepted
	assertClosed(t, a, session, f)
	succ := authority()
	succ.Volumes[0].Epoch = 8
	if err := a.Install(succ); err != nil {
		t.Fatalf("successor at the floor refused: %v", err)
	}
}

// assertClosed checks that every Authorizer entry point refuses.
func assertClosed(t *testing.T, a *Authorizer, session record.UUID, f transport.Frame) {
	t.Helper()
	if err := a.Check(ident(nodeO), f, transport.Incoming); err == nil {
		t.Fatal("frame admitted under a closed authority")
	}
	if a.Permitted(nodeO) != 0 || a.Permitted(nodeA) != 0 {
		t.Fatal("roles under a closed authority")
	}
	fresh := record.Launch{Node: nodeO.Node, Incarnation: id(0xac)}
	if err := a.ExpectIncarnation(fresh); err == nil {
		t.Fatal("ExpectIncarnation under a closed authority")
	}
	d, _ := transport.EncodeNormalCapability(runtimeCapability)
	if err := a.Negotiate(ident(nodeC), id(0xd2), d); err == nil {
		t.Fatal("negotiated under a closed authority")
	}
	if err := a.Declare(session, Origin, Origin); err == nil {
		t.Fatal("declared under a closed authority")
	}
	if _, err := a.Advertise(); err == nil {
		t.Fatal("advertised under a closed authority")
	}
	if err := a.Install(authority()); err == nil {
		t.Fatal("closed authority reinstalled")
	}
}

func TestPromiseFloorSetOnce(t *testing.T) {
	a, _ := New(nodeA)
	if err := a.SetPromiseFloor(nil); err == nil {
		t.Fatal("nil floor accepted")
	}
	if err := a.SetPromiseFloor(&switchFloor{}); err != nil {
		t.Fatal(err)
	}
	if err := a.SetPromiseFloor(&switchFloor{}); err == nil {
		t.Fatal("floor replaced")
	}
}

// TestRestartRefusesOldEpoch: the durable store binds the next lifetime. A
// new incarnation that loaded the floor cannot install the closed authority,
// and nothing negotiates under it, whatever ExpectIncarnation says.
var (
	storeCfg     = promise.Config{Cluster: id(1), Generation: id(3)}
	storeLineage = promise.Lineage{Cluster: id(1), Generation: id(3), Volume: id(0x11)}
)

// closingPromise is a promise at (8, 8) closing authority().
func closingPromise(t *testing.T) record.TransitionPromise {
	return record.TransitionPromise{Transition: id(0x99), PredecessorAuthority: authHash(t), RegistryRevision: 1, Epoch: 8, Term: 8,
		Exclusions: []record.NormalRef{ref(nodeO, 1, record.NormalCloseKind)}}
}

func TestRestartRefusesOldEpoch(t *testing.T) {
	ctx := context.Background()
	sim := acceptedStore(t)
	sim.Crash() // restart: a new incarnation of A
	s2, err := promise.Open(ctx, sim, storeCfg)
	if err != nil {
		t.Fatal(err)
	}
	restarted := record.Launch{Node: nodeA.Node, Incarnation: id(0x4f)}
	a, _ := New(restarted)
	if err := a.SetPromiseFloor(s2); err != nil {
		t.Fatal(err)
	}
	old := authority()
	old.Sequencer = restarted
	if err := a.Install(old); err == nil {
		t.Fatal("installed before the startup floor was complete")
	}
	if _, err := s2.Startup(ctx, storeLineage, nil, noGrant{}); err != nil {
		t.Fatal(err)
	}
	if err := a.Install(old); err == nil {
		t.Fatal("old epoch installed after restart")
	}
	if err := a.ExpectIncarnation(nodeO); err == nil {
		t.Fatal("expectation without an admissible authority")
	}
}

// acceptedStore returns a simulator whose store holds closingPromise.
func acceptedStore(t *testing.T) *vfs.Simulator {
	ctx := context.Background()
	sim, err := vfs.NewSimulator(vfs.Config{Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	cfg, l := storeCfg, storeLineage
	s, err := promise.Open(ctx, sim, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Startup(ctx, l, nil, nil); err != nil {
		t.Fatal(err)
	}
	pred, p := authority(), closingPromise(t)
	// Startup without etcd is WAITING: nothing is admitted yet.
	if _, err := s.Promise(ctx, pred, p, nil); !errors.Is(err, promise.ErrIncomplete) {
		t.Fatalf("promise before the startup floor: %v", err)
	}
	if _, err := s.Startup(ctx, l, nil, noGrant{}); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Promise(ctx, pred, p, nil); err != nil || r.Outcome != promise.Accepted {
		t.Fatalf("promise: %v %v", r.Outcome, err)
	}
	return sim
}

type noGrant struct{}

func (noGrant) GetGrant(context.Context, record.UUID) (coord.Allocation, error) {
	return coord.Allocation{}, coord.ErrNotFound
}

// blockedGrant blocks GetGrant until release is closed.
type blockedGrant struct {
	entered, release chan struct{}
	alloc            coord.Allocation
}

func (b *blockedGrant) GetGrant(context.Context, record.UUID) (coord.Allocation, error) {
	b.entered <- struct{}{}
	<-b.release
	return b.alloc, nil
}

// TestCheckDoesNotBlockOnPromiseGrantRead is review round 1's BLOCKING case
// at the authz level: a counter-floor Promise waiting on etcd must not stall
// frame checks under the authority it does not close.
func TestCheckDoesNotBlockOnPromiseGrantRead(t *testing.T) {
	ctx := context.Background()
	sim, _ := vfs.NewSimulator(vfs.Config{Seed: 1})
	s, err := promise.Open(ctx, sim, storeCfg)
	if err != nil {
		t.Fatal(err)
	}
	g := grantAt(9, 9)
	if st, err := s.Startup(ctx, storeLineage, nil, constGrant{g}); err != nil || st != promise.StartupRecoveryOnly {
		t.Fatalf("startup %v %v", st, err)
	}
	a, _ := New(nodeA)
	if err := a.SetPromiseFloor(s); err != nil {
		t.Fatal(err)
	}
	succ := authority()
	succ.Volumes[0].Epoch = 9
	if err := a.Install(succ); err != nil {
		t.Fatal(err)
	}
	_ = a.ExpectIncarnation(nodeO)
	session := id(0xd5)
	ready(t, a, nodeO, session)
	b := &blockedGrant{entered: make(chan struct{}, 1), release: make(chan struct{}), alloc: g}
	pred := authority()
	p := closingPromise(t)
	p.Epoch, p.Term = 9, 9
	go func() { _, _ = s.Promise(ctx, pred, p, b) }()
	<-b.entered
	defer close(b.release)
	done := make(chan Role, 1)
	go func() {
		// The frame's header names the fixture authority, so Check refuses it
		// on content; what matters is that it returns and roles stay live.
		_ = a.Check(ident(nodeO), control(t, "cancel", nodeO, nodeA, session), transport.Incoming)
		done <- a.Permitted(nodeO)
	}()
	select {
	case r := <-done:
		if r == 0 {
			t.Fatal("open successor lost its roles")
		}
	case <-time.After(30 * time.Second): // for ever, if it waits: the release comes after this
		t.Fatal("Check BLOCKED while Promise waits in GetGrant")
	}
}

type constGrant struct{ a coord.Allocation }

func (c constGrant) GetGrant(context.Context, record.UUID) (coord.Allocation, error) { return c.a, nil }

func grantAt(e, term uint64) coord.Allocation {
	return coord.Allocation{Revision: 20, Grant: coord.Grant{Format: 1, Cluster: id(1), Volume: id(0x11), Owner: nodeA.Node, Incarnation: nodeA.Incarnation,
		History: cluster.History{Generation: id(3), Configuration: id(0x50), Epoch: e, CoordinatorTerm: term}, PolicyRevision: 1}}
}
