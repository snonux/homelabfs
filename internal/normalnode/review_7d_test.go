package normalnode

import (
	"errors"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// served7d has both nodes of the pair under the successor, with the first of them as roleA.
func served7d(t *testing.T, seed uint64, at int) *choosingRuns {
	t.Helper()
	x := takenMix(t, seed, vfs.Lose, at, rand.New(rand.NewPCG(seed, 5)))
	if x == nil {
		t.Fatal("A selected nothing")
	}
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	asks, err := x.toI3()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.serves(asks); err != nil {
		t.Fatal(err)
	}
	return x
}

// What V1 made of the disk is what the successor begins with once. Behind its roles the disk has more: an install of the same authority
// after another one failed must not begin there again.
func TestReview7dAStartIsNotTakenTwice(t *testing.T) {
	for _, role := range []int{roleA, roleB} { // A is stopped by the slots that it gave out, B by nothing
		x := served7d(t, 9990, 90)
		if !x.work(3) {
			t.Fatal("dark")
		}
		w := x.asks("behind")
		if s := w.status(); s.State != origin.Replied {
			t.Fatalf("%+v", s)
		}
		r := x.nodes[role].r
		other := x.authority
		other.RegistryRevision++
		if err := r.Install(other); err == nil {
			t.Fatal("another authority is installed")
		}
		if err := r.Install(x.authority); err == nil {
			t.Errorf("role %d: the authority is installed again over the start of V1, and what was written since is not in it", role)
		}
	}
}

// A node without a place for the successor cannot serve one, with transactions as without, and says it before anything is closed.
func TestReview7dNoPlaceForASuccessor(t *testing.T) {
	n := &Node{takeover: &takeoverStart{noSuccessor: errors.New("no place")}, grants: &noGrant{}, client: &Client{}, repl: &Replication{etcdGate: &EtcdGate{},
		roles: &roleState{cfg: RoleConfig{rights: func(record.NormalAuthority, record.Hash) ([]*fence.Participant, error) { return nil, nil }, Journals: &SharedJournals{},
			runs: &runsConfig{takeovers: oneTakeover{}, ownWrites: true, othersWrites: true}}}}}
	if _, err := n.SuccessorServer(&etcdHolds{}); !errors.Is(err, ErrServeNotBuilt) {
		t.Errorf("a node with transactions and without a place for a successor says that it can serve one: %v", err)
	}
}

// The store of takeovers has no room. The spec: that keeps nobody from serving, and a node keeps copies without it.
func TestReview7dAFullStoreAtAStart(t *testing.T) {
	x, n, hash := toBeside(t)
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if n.repl.roles.cfg.runs.takeovers, err = keepstore.OpenTakeovers(t.Context(), disk, "takeovers", keepstore.Limits{Bytes: 4096}); err != nil {
		t.Fatal(err)
	}
	// Behind the look for the base it reads etcd, which is away here: only that may stop it.
	err = n.follows(t.Context(), &etcdHolds{err: errAway}, AuthorityChoice{Authority: x.q.Successor, Hash: hash, Successor: true})
	if errors.Is(err, keepstore.ErrFull) || !errors.Is(err, ErrActivationUnread) {
		t.Errorf("a node that starts again does not even keep copies: %v", err)
	}
}
