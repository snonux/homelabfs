package normalnode

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

func savedReplicaPlan(t *testing.T) (*replicaPlan, recovery.InstallPlan, string) {
	t.Helper()
	ctx := t.Context()
	a := restartAuthority()
	n := proofNode(t, a)
	old, known, err := n.PreviousLaunch(ctx)
	if err != nil || !known {
		t.Fatalf("previous launch: %v", err)
	}
	next := record.Launch{Node: n.Identity().Node, Incarnation: n.Identity().Incarnation}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	intent := restartIntent{node: n, prior: old, successor: next, authority: hash, closure: a.Closure, attempt: id(173)}
	if err := intent.Intent(ctx, a.Closure, recovery.Excluding); err != nil {
		t.Fatal(err)
	}
	raw, err := segment.EncodeExclusionAttestation(segment.ExclusionAttestation{
		Cluster: a.Cluster, Old: old, Successor: next, Boot: id(173), LocalCache: segment.CacheBootChanged,
		Clients: segment.ClientsNone, Revocations: []record.Launch{a.Sequencer}})
	if err != nil {
		t.Fatal(err)
	}
	proof := sha256.Sum256(raw)
	if err := intent.saveExclusion(ctx, proof, raw); err != nil {
		t.Fatal(err)
	}
	p := recovery.InstallPlan{Reports: recovery.ReportIntent{Attempt: intent.attempt, Closure: a.Closure, Authority: hash,
		Attestation: raw, Exclusion: proof, Count: 1, Digest: record.Hash{1}}, Seals: 1, SealDigest: record.Hash{2}}
	if err := intent.saveReports(ctx, p.Reports); err != nil {
		t.Fatal(err)
	}
	replica := &replicaPlan{restartIntent: intent}
	if err := replica.save(ctx, p); err != nil {
		t.Fatal(err)
	}
	name := "restart-install-plan-v1-" + intent.attempt.String() + "-" + a.Closure.String() + ".json"
	return replica, p, filepath.Join(n.formation.control, name)
}

func TestRestartPlanMustSurviveUntilInstallation(t *testing.T) {
	ctx := t.Context()
	r, p, name := savedReplicaPlan(t)
	original, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(name, name+".aside"); err != nil {
		t.Fatal(err)
	}
	if err := r.Intent(ctx, r.closure, recovery.Installing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing install plan at consumption: %v", err)
	}
	if err := r.save(ctx, p); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing install plan on retry: %v", err)
	}
	if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("plan recreated: %v", err)
	}
	if got, err := os.ReadFile(name + ".aside"); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("original plan changed: %v", err)
	}
}

func TestRestartPlanConsumedOnce(t *testing.T) {
	r, p, _ := savedReplicaPlan(t)
	for i := range 2 {
		if i > 0 {
			if err := r.save(t.Context(), p); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.Intent(t.Context(), r.closure, recovery.Installing); err != nil {
			t.Fatal(err)
		}
		if err := r.Intent(t.Context(), r.closure, recovery.Installing); !errors.Is(err, ErrNotReady) {
			t.Fatalf("already consumed: %v", err)
		}
	}
}
