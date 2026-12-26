package daemoncli

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Only the remote answers are simulated. Keep the daemon's own boot check,
// launch history, journal inventory, local verification and intent store.
type passPeer struct {
	recovery.Excluder
	a   record.NormalAuthority
	got []recovery.Submission
}

func (p *passPeer) Revoke(_ context.Context, nodes []record.UUID) ([]record.Launch, error) {
	if len(nodes) != 1 || nodes[0] != p.a.Sequencer.Node {
		return nil, errors.New("unexpected wait set")
	}
	return []record.Launch{p.a.Sequencer}, nil
}

func (p *passPeer) GetActivation(_ context.Context, v record.UUID) (coord.ActivationRecord, error) {
	h, err := record.NormalAuthorityHash(p.a)
	act := coord.Activation{Format: 1, Cluster: p.a.Cluster, Volume: v, Attempt: uuidN(51),
		Authority: hex.EncodeToString(h[:]), Manifest: hex.EncodeToString(h[:]),
		Sequencer: coord.Launch(p.a.Sequencer), Partner: coord.Launch(p.a.OwnerPartner),
		Lineage: []string{hex.EncodeToString(p.a.FenceLineage[0][:])}}
	return coord.ActivationRecord{Revision: 93, Activation: act}, err
}

func (p *passPeer) Discover(context.Context) (recovery.Discovered, error) {
	return recovery.Discovered{Reachable: true, Continuous: true, Authority: p.a}, nil
}

func (p *passPeer) Reconcile(_ context.Context, s recovery.Submission) (recovery.Sealed, error) {
	p.got = append(p.got, s)
	return recovery.Sealed{}, nil // no durable seal
}

func orderedStartFixture(t *testing.T, c Config, value byte) *replicationServe {
	t.Helper()
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		t.Fatal(err)
	}
	opts := defaultServeOptions
	opts.orderLaunches = true
	opts.replicaBoot = func() string { return fmt.Sprintf("%032x", value) }
	service, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewJSONHandler(io.Discard, nil)), opts)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func reportService(t *testing.T) (*replicationServe, Config, record.Launch, string, []byte, *passPeer, normalnode.RestartConfig) {
	t.Helper()
	s := newServeCluster(t)
	c := s.configs[0]
	restartKeys(&c)
	writeAllOrigin(t, configName(c), c)
	first := orderedStartFixture(t, c, 7)
	prev, journal := first.node.Identity(), first.roles.Journal
	closeSolo(t, first)
	a := installPlainOrigin(t, s)
	v := a.Volumes[0]
	stream := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: prev.Node, Journal: journal}
	old := record.Launch{Node: prev.Node, Incarnation: prev.Incarnation}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 1, Operation: uuidN(101), Creator: old, Payload: record.OriginOpen{Segment: uuidN(70), MaximumBytes: 1024}})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(c.ControlDir, "normal-journal", segment.OriginDirectory(stream))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, segment.FrameName(1))
	if err := os.WriteFile(name, raw, 0600); err != nil {
		t.Fatal(err)
	}
	service := orderedStartFixture(t, c, 8)
	t.Cleanup(func() { closeSolo(t, service) })
	cfg := service.restartConfig()
	p := &passPeer{Excluder: cfg.Excluder, a: a}
	cfg.Activations, cfg.Excluder, cfg.Discovery, cfg.Sequencer = p, p, p, p
	return service, c, old, name, raw, p, cfg
}

func TestOrderedRestartPassToSealWait(t *testing.T) {
	service, c, old, name, raw, p, cfg := reportService(t)
	dir := filepath.Dir(name)
	st, err := service.node.RunRestart(t.Context(), cfg)
	if err != nil || st.Phase != recovery.Reconciling || st.Hold != recovery.Waiting || st.Reason != "seal" || !st.RecoveryReady {
		t.Fatalf("status %+v err %v", st, err)
	}
	checkSealWait(t, service, p, c.ControlDir, old, raw)
	if got, err := os.ReadFile(name); err != nil || !bytes.Equal(raw, got) {
		t.Fatalf("original journal changed: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("unexpected writes: %v %v", entries, err)
	}
}

func checkSealWait(t *testing.T, service *replicationServe, p *passPeer, control string, old record.Launch, raw []byte) {
	t.Helper()
	if len(p.got) != 1 || len(p.got[0].Reports) != 1 {
		t.Fatal("expected one report and submission")
	}
	s := p.got[0]
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	r := s.Reports[0]
	if s.Old != old || s.Successor.Incarnation != service.node.Identity().Incarnation || r.Stream != ref.Stream || r.Ref.Sequence != 2 || r.Payload.Last == nil || *r.Payload.Last != ref || r.Payload.VerifiedThrough != 1 {
		t.Fatalf("unexpected report %+v", r.Payload)
	}
	file := "restart-reconciling-v1-" + s.Attempt.String() + "-" + p.a.Closure.String() + ".json"
	if st, err := os.Stat(filepath.Join(control, file)); err != nil || st.Mode() != 0600 || st.Size() == 0 {
		t.Fatalf("missing private intent: %v %v", st, err)
	}
	if st, known := service.node.Readiness().Status(p.a.Closure); !known || st.Reason != "seal" || st.Readiness().ServingReady || !errors.Is(service.node.Replication().Ready(), normalnode.ErrNotReady) {
		t.Fatalf("waiting for seal: %+v", st)
	}
}
