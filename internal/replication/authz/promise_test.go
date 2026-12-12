package authz

import (
	"context"
	"errors"
	"sync"
	"testing"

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
	succ := authority()
	succ.Volumes[0].Epoch = 8
	if err := a.Install(succ); err != nil {
		t.Fatalf("successor at the floor refused: %v", err)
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
func TestRestartRefusesOldEpoch(t *testing.T) {
	ctx := context.Background()
	sim, err := vfs.NewSimulator(vfs.Config{Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	cfg := promise.Config{Cluster: id(1), Generation: id(3)}
	l := promise.Lineage{Cluster: id(1), Generation: id(3), Volume: id(0x11)}
	s, err := promise.Open(ctx, sim, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Startup(ctx, l, nil, nil); err != nil {
		t.Fatal(err)
	}
	pred := authority()
	p := record.TransitionPromise{Transition: id(0x99), PredecessorAuthority: authHash(t), RegistryRevision: 1, Epoch: 8, Term: 8,
		Exclusions: []record.NormalRef{ref(nodeO, 1, record.NormalCloseKind)}}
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
	sim.Crash() // restart: a new incarnation of A
	s2, err := promise.Open(ctx, sim, cfg)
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
	if _, err := s2.Startup(ctx, l, nil, noGrant{}); err != nil {
		t.Fatal(err)
	}
	if err := a.Install(old); err == nil {
		t.Fatal("old epoch installed after restart")
	}
	if err := a.ExpectIncarnation(nodeO); err == nil {
		t.Fatal("expectation without an admissible authority")
	}
}

type noGrant struct{}

func (noGrant) GetGrant(context.Context, record.UUID) (coord.Allocation, error) {
	return coord.Allocation{}, coord.ErrNotFound
}
