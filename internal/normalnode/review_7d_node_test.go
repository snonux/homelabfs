package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"
	"unsafe"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// nodeOf7d is a Node over the roles and disks of node i of the pair, as it is behind C1 to I4: with its promise, the stored successor and
// what etcd says of it.
type nodeOf7d struct {
	*Node
	v     *successorServer
	ask   ActivatedSuccessor
	etcd  *etcdHolds
	store *keepstore.Takeovers
	disk  *vfs.Simulator // of the store
}

func (x *choosingRuns) node7d(i int, asks [2]ActivatedSuccessor, endpoint *transport.Endpoint, limits keepstore.Limits) *nodeOf7d {
	t := x.t
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	role := []int{roleB, roleC}[i]
	repl, self, rep := x.nodes[role].r, x.nodes[role].launch, x.node[i]
	control := []*vfs.Simulator{x.control, x.keeping.ofC}[i]
	for _, l := range x.launches[role] {
		if err := control.Mkdir(t.Context(), "incarnations", 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			t.Fatal(err)
		}
		must(vfs.PublishFile(t.Context(), control, "incarnations/tmp", "incarnations/"+l.Incarnation.String()+".json", []byte("{}"), nil))
	}
	life := new(cluster.Lifetime)
	f := reflect.ValueOf(life).Elem().FieldByName("identity")
	*(*cluster.Identity)(unsafe.Pointer(f.UnsafeAddr())) = cluster.Identity{Cluster: x.old.Cluster, Node: self.Node, Incarnation: self.Incarnation} //nolint:gosec // a lifetime of this world
	root, err := vfs.NewOS(t.Context(), t.TempDir())
	must(err)
	t.Cleanup(func() { _ = root.Close() })
	grants := &noGrant{}
	promises, err := promise.Open(t.Context(), root, promise.Config{Cluster: x.old.Cluster, Generation: x.old.RecoveryGeneration})
	must(err)
	line := promise.Lineage{Cluster: x.old.Cluster, Generation: x.old.RecoveryGeneration, Volume: x.old.Volumes[0].Volume}
	_, err = promises.Startup(t.Context(), line, nil, grants)
	must(err)
	_, err = promises.Promise(t.Context(), x.old, x.promise, grants)
	must(err)
	answers, err := participant.OpenStore(t.Context(), root, x.old.Cluster, self.Node)
	must(err)
	t.Cleanup(func() { _ = answers.Close() })
	door, err := participant.NewDoor(func() error { return nil }, noAttempts{}, time.Minute)
	must(err)
	quiet, err := NewReplication(self, nil)
	must(err)
	out := &nodeOf7d{Node: &Node{lifetime: life, endpoint: endpoint, repl: repl, promises: promises, grants: grants, journal: x.power[role], client: &Client{repl: quiet},
		takeover: &takeoverStart{root: control, answers: answers, door: door, successors: rep.successors}}, ask: asks[i]}
	out.takeover.trying(x.old)
	cfg := repl.roles.cfg
	cfg.Committed = EmptyBaseline{Shared: true} // that there is one: the roles make it (captured)
	out.catchUp.Store(&CatchUp{self: self, repl: quiet, journals: x.journalsOf(role), roles: cfg})
	repl.mu.Lock()
	repl.everInstalled, repl.before = false, out.beforeInstall // the rights of this world are no ones of a step
	repl.mu.Unlock()
	out.disk, err = vfs.NewSimulator(vfs.Config{})
	must(err)
	out.store, err = keepstore.OpenTakeovers(t.Context(), out.disk, "takeovers", limits)
	must(err)
	repl.roles.cfg.runs.takeovers = out.store

	next, volume := x.q.Successor, x.old.Volumes[0].Volume
	seen := record.SeenActivation{Attempt: x.promise.Transition, Authority: asks[i].Hash, Manifest: asks[i].Activation.Manifest, Revision: 9, Sequencer: next.Sequencer, Partner: next.OwnerPartner,
		Lineage: []record.Hash{asks[i].Predecessor}}
	out.ask.Activation, err = rep.successors.KeepActivation(seen)
	must(err)
	out.etcd = &etcdHolds{records: map[record.UUID]coord.ActivationRecord{volume: {Revision: 9, Activation: coord.Activation{Format: 1, Cluster: x.old.Cluster, Volume: volume, Attempt: seen.Attempt,
		Authority: hexHash(seen.Authority), Manifest: hexHash(seen.Manifest), Sequencer: coord.Launch(next.Sequencer), Partner: coord.Launch(next.OwnerPartner), Lineage: []string{hexHash(asks[i].Predecessor)}}}}}
	out.v = &successorServer{n: out.Node, etcd: out.etcd}
	out.v.work = out.v.serves
	out.v.ctx, out.v.stop = context.WithCancel(t.Context())
	t.Cleanup(out.v.stop)
	return out
}

// behindI4 has both nodes of the pair right before V1.
func behindI4of7d(t *testing.T, seed uint64, loss vfs.LossMode, at int, limits keepstore.Limits) (x *choosingRuns, n [2]*nodeOf7d) {
	t.Helper()
	rng := rand.New(rand.NewPCG(seed, 5))
	x = takenMix(t, seed, loss, at, rng)
	if x == nil {
		return nil, n
	}
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	asks, err := x.toI3()
	if err != nil {
		t.Fatal(err)
	}
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	endpoint := h.start().endpoint
	for i := range n {
		n[i] = x.node7d(i, asks, endpoint, limits)
	}
	return x, n
}

// opened is the world behind V1 at both, with the session of the two.
func (x *choosingRuns) opened7d(n [2]*nodeOf7d) {
	x.turned()
	x.authority = n[0].ask.Authority
	x.lineage = append(x.lineage, x.authority)
	x.net.open(roleA, roleB)
}

func (x *choosingRuns) closesOld() {
	for pair, id := range x.net.b.sessions {
		for _, i := range pair {
			x.nodes[i].r.CloseSession(id)
		}
		delete(x.net.b.sessions, pair)
	}
	x.net.settle()
}

// V1 as ServeSuccessor does it, at a Node over the roles of each of the pair. The door is taken at the first try, as by the ask of V1
// itself, and etcd is away at the next one, so the first V1 fails behind the end of the old roles. A repeat serves, and says the same again.
// Each answer comes again, and each write that was told is there.
func TestReview7dServeSuccessorOverANode(t *testing.T) {
	ran := 0
	for seed := range uint64(5) {
		x, n := behindI4of7d(t, 10010+seed, []vfs.LossMode{vfs.Lose, vfs.Keep}[seed%2], 40+int(seed)*27, keepstore.Limits{})
		if x == nil {
			continue
		}
		ran++
		x.closesOld()
		for i, m := range n {
			tries, before := 0, m.repl.before
			m.repl.before = func(ctx context.Context, a record.NormalAuthority) (func(bool), error) {
				if tries++; tries == 1 {
					m.etcd.err = errAway
					return nil, participant.ErrAsked
				}
				return before(ctx, a)
			}
			if _, err := m.v.ServeSuccessor(t.Context(), m.ask); !errors.Is(err, ErrServeWaits) {
				t.Fatalf("seed %d, node %d: %v", seed, i, err)
			}
			<-m.v.last.done
			if _, err := m.v.ServeSuccessor(t.Context(), m.ask); !errors.Is(err, ErrActivationUnread) {
				t.Fatalf("seed %d, node %d: %v", seed, i, err)
			}
			if m.repl.roles.succeeds(m.ask.Hash) != nil {
				t.Fatalf("seed %d, node %d: a start of a try that failed stays", seed, i)
			}
			m.etcd.err = nil
			for range 2 {
				s, err := m.v.ServeSuccessor(t.Context(), m.ask)
				if err != nil || s.View != m.ask.View || s.Last != m.ask.Through {
					t.Fatalf("seed %d, node %d: %+v, %v", seed, i, s, err)
				}
			}
			if tries != 2 {
				t.Fatalf("%d installs", tries)
			}
			if d, ok := m.store.Digest(m.ask.Hash); !ok || d != x.q.Agreed.Ledger || !m.repl.roles.hasBaseOf(m.ask.Authority, m.ask.Hash) {
				t.Fatalf("seed %d, node %d: the store has not what the successor began from", seed, i)
			}
			if k := m.repl.roles.succeeds(m.ask.Hash); !k.without(x.old.Sequencer.Node) || !k.follows(m.ask.Predecessor) {
				t.Fatalf("%+v", k)
			}
		}
		for i, m := range n { // each write that a client was told of, once
			if err := x.answered(m.repl.roles.succeeds(m.ask.Hash).runs.start); err != nil {
				t.Fatalf("seed %d, node %d: %v", seed, i, err)
			}
		}
		x.opened7d(n)
		if !x.work(3) {
			t.Fatal("dark")
		}
		x.after(3)
		w := x.asks("behind")
		if s := w.status(); s.State != origin.Replied || s.NoEffect || !x.shows("behind") {
			t.Fatalf("seed %d: %+v, %v", seed, s, w.err)
		}
		if op := x.asksOf(roleB, "of the partner"); !x.shows("of the partner") {
			t.Fatalf("seed %d: %v", seed, op)
		}
	}
	if ran < 3 {
		t.Fatal(ran)
	}
}

// A second takeover in the same process: this node serves the successor of the first one by V1. The roles go before the door is asked,
// and then the try fails, as etcd is away. The node still has to be the one of that authority, or no repeat of V1 is ever taken.
func TestReview7dAFailedV1OfTheSecondTakeover(t *testing.T) {
	x, n := behindI4of7d(t, 10010, vfs.Lose, 90, keepstore.Limits{})
	x.closesOld()
	m := n[1] // it leads next
	if _, err := m.v.ServeSuccessor(t.Context(), m.ask); err != nil {
		t.Fatal(err)
	}
	next := m.ask.Authority
	next.Volumes = slices.Clone(next.Volumes)
	next.Volumes[0].Epoch++
	next.Sequencer, next.OwnerPartner = next.OwnerPartner, record.Launch{Node: x.old.Sequencer.Node, Incarnation: id(21)}
	m.repl.roles.inherited.Store(&succession{hash: ptHash(t, next), runs: &inheritedRuns{start: &runStart{hash: ptHash(t, next)}}}) // as enters does
	m.repl.before = func(context.Context, record.NormalAuthority) (func(bool), error) { return nil, participant.ErrAsked }
	if err := m.repl.install(t.Context(), next); !errors.Is(err, participant.ErrAsked) {
		t.Fatal(err)
	}
	if _, hash, ok := m.takeoverAuthority(); !ok || hash != m.ask.Hash {
		t.Errorf("this node served %x, and says now that it was under %x: V1 of the next takeover ends with ErrNotSuccessor at each repeat", m.ask.Hash[:4], hash[:4])
	}
}

// A store without room keeps nobody from serving, and the node says that it can be of no next pair.
func TestReview7dAFullStoreAtV1(t *testing.T) {
	x, n := behindI4of7d(t, 10010, vfs.Lose, 90, keepstore.Limits{Bytes: 4096})
	x.closesOld()
	for i, m := range n {
		if _, err := m.v.ServeSuccessor(t.Context(), m.ask); err != nil {
			t.Fatal(i, err)
		}
		if m.repl.roles.hasBaseOf(m.ask.Authority, m.ask.Hash) {
			t.Error(i, "it says that it has a base")
		}
		if err := m.TakeLateBase(); err == nil {
			t.Error(i, "and says nothing of the store")
		}
	}
	x.opened7d(n)
	if !x.work(3) {
		t.Fatal("dark")
	}
	x.after(3)
}
