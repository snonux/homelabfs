package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/transport"
)

type restartProof struct{ peer record.Launch }

func (p restartProof) Revoke(context.Context, []record.UUID) ([]record.Launch, error) {
	return []record.Launch{p.peer}, nil
}

func (p restartProof) Local(context.Context) (recovery.LocalFacts, bool, error) {
	return recovery.LocalFacts{Boot: id(91), LocalCache: segment.CacheUnmounted, Clients: segment.ClientsNone}, true, nil
}

func proofNode(t *testing.T, a record.NormalAuthority) *Node {
	t.Helper()
	cfg, _ := setup(t)
	cfg.OrderLaunches = true
	auth := filepath.Join(t.TempDir(), "authority")
	if err := InstallAuthorityFile(auth, a); err != nil {
		t.Fatal(err)
	}
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: auth, Readiness: &ReadinessOptions{}}
	old, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Transport.Network = transport.TCP{}
	n, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func TestRestartProofBeforeListing(t *testing.T) {
	a := restartAuthority()
	n := proofNode(t, a)
	f := &fakeRestart{}
	c := f.config()
	c.RecordExclusion, c.ListAfterExclusion, c.Store = true, true, nil
	c.Previous, c.Excluder = n.PreviousLaunch, restartProof{a.Sequencer}
	listed := false
	stop := errors.New("stop at listing")
	c.Streams = func(_ context.Context, got record.NormalAuthority, old record.Launch) ([]record.OriginStream, error) {
		listed = true
		pattern := filepath.Join(n.formation.control, "restart-proof-v1-"+got.Closure.String()+"-*")
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) != 1 {
			t.Fatalf("journal reached with proof files %v, %v", files, err)
		}
		raw, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		proof, err := segment.DecodeExclusionAttestation(raw)
		if err != nil || proof.Cluster != a.Cluster || proof.Old != old || proof.Successor.Incarnation != n.Identity().Incarnation ||
			proof.Boot != id(91) || len(proof.Revocations) != 1 || proof.Revocations[0] != a.Sequencer {
			t.Fatalf("wrong proof %+v %v", proof, err)
		}
		if ok, _ := filepath.Match(pattern+fmt.Sprintf("-%x", sha256.Sum256(raw)), files[0]); !ok {
			t.Fatalf("proof digest in %s", files[0])
		}
		return nil, stop
	}
	if s, err := n.RunRestart(t.Context(), c); !errors.Is(err, stop) || !listed || s.RecoveryReady {
		t.Fatalf("%v %v, listed %t", s, err, listed)
	}
}
