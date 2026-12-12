package promise

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

func id(n byte) record.UUID { var u record.UUID; u[15] = n; return u }

var (
	cluster1 = id(1)
	gen1     = id(3)
	vol1     = id(0x11)
	vol2     = id(0x21)
	cfg      = Config{Cluster: cluster1, Generation: gen1}
)

// authority returns a predecessor authority over vols, each at epoch.
func authority(epoch uint64, vols ...record.UUID) record.NormalAuthority {
	a := record.NormalAuthority{Cluster: cluster1, Registry: id(2), RegistryRevision: 1, RecoveryGeneration: gen1, Closure: id(4), ManifestVersion: 1,
		Admitted:  []record.UUID{id(0x44), id(0x66), id(0x88)},
		Sequencer: record.Launch{Node: id(0x44), Incarnation: id(0x45)}, OwnerPartner: record.Launch{Node: id(0x66), Incarnation: id(0x67)},
		FenceLineage: []record.Hash{sha256.Sum256([]byte("fence"))}}
	for i, v := range vols {
		a.Volumes = append(a.Volumes, record.NormalVolume{Volume: v, Generation: gen1, Configuration: id(0x30 + byte(i)), Epoch: epoch,
			Replicas: []record.UUID{id(0x44), id(0x66), id(0x88)}})
	}
	return a
}

func hashOf(t testing.TB, a record.NormalAuthority) record.Hash {
	t.Helper()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// promiseFor builds the promise of transition tr closing pred at (e, t, rr).
func promiseFor(t testing.TB, pred record.NormalAuthority, tr byte, e, term, rr uint64) record.TransitionPromise {
	return record.TransitionPromise{Transition: id(tr), PredecessorAuthority: hashOf(t, pred), RegistryRevision: rr, Epoch: e, Term: term,
		Exclusions: []record.NormalRef{{Stream: record.OriginStream{Cluster: cluster1, Volume: vol1, Generation: gen1, Configuration: id(0x30), Epoch: 1, Origin: id(0x44), Journal: id(0x46)},
			Sequence: 1, Creator: record.Launch{Node: id(0x44), Incarnation: id(0x45)}, Kind: record.NormalCloseKind, SHA256: sha256.Sum256([]byte{tr})}}}
}

// grants is a fake linearizable GetGrant source.
type grants struct {
	m   map[fsapi.UUID]coord.Allocation
	err error
}

func (g *grants) GetGrant(_ context.Context, v fsapi.UUID) (coord.Allocation, error) {
	if g.err != nil {
		return coord.Allocation{}, g.err
	}
	a, ok := g.m[v]
	if !ok {
		return coord.Allocation{}, coord.ErrNotFound
	}
	return a, nil
}

func (g *grants) set(v record.UUID, conf record.UUID, e, term uint64) {
	if g.m == nil {
		g.m = map[fsapi.UUID]coord.Allocation{}
	}
	g.m[v] = coord.Allocation{Revision: int64(10 + e), Grant: coord.Grant{Format: 1, Cluster: cluster1, Volume: v, Owner: id(0x44), Incarnation: id(0x45),
		History: cluster.History{Generation: gen1, Configuration: conf, Epoch: e, CoordinatorTerm: term}, PolicyRevision: 2}}
}

func noGrants() *grants { return &grants{} }

func newSim(t testing.TB, mode vfs.LossMode, seed uint64) *vfs.Simulator {
	t.Helper()
	data := mode
	ns := mode
	if ns == vfs.Tear {
		ns = vfs.Random
	}
	s, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: data, NamespaceLoss: ns})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// openReady opens a store and completes startup for the lineages of vols.
func openReady(t testing.TB, root Root, g GrantReader, vols ...record.UUID) *Store {
	t.Helper()
	s, err := Open(context.Background(), root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vols {
		if st, err := s.Startup(context.Background(), Lineage{cluster1, gen1, v}, nil, g); err != nil || st == StartupWaiting || st == StartupQuarantined {
			t.Fatalf("startup %v: %v %v", v, st, err)
		}
	}
	return s
}

func mustPromise(t testing.TB, s *Store, pred record.NormalAuthority, p record.TransitionPromise, g GrantReader, want Outcome) Result {
	t.Helper()
	r, err := s.Promise(context.Background(), pred, p, g)
	if err != nil || r.Outcome != want {
		t.Fatalf("promise (%d,%d): got %v %v, want %v", p.Epoch, p.Term, r.Outcome, err, want)
	}
	return r
}

func effective(t testing.TB, s *Store, v record.UUID) (uint64, uint64) {
	t.Helper()
	f, err := s.Floor(Lineage{cluster1, gen1, v})
	if err != nil {
		t.Fatal(err)
	}
	return f.Effective()
}

func isQuarantined(err error) bool { return errors.Is(err, ErrQuarantined) }
