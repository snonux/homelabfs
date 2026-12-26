package normalnode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Use the actual disk and view of the client roles. The test supplies
// discovery, revocation, the previous launch and the ordered inventory.
// The new control directory is private to the simulated successor.
type sealPlanPeer struct {
	discoveryPeer
	disk         segment.Backend
	stream       record.OriginStream
	a            *closure
	proof        serialExclusion
	synced       bool
	loseReply    bool
	report, seal []byte
}

func (p *sealPlanPeer) Scan(ctx context.Context, s record.OriginStream) (recovery.Scan, error) {
	return recovery.ScanStream(ctx, p.disk, s, segment.OriginLimits{Instance: trimLimits.Instance})
}

// These roles use synchronous appends. Recheck the inspected bytes while
// C is stopped before allowing A to see a single submission.
func (p *sealPlanPeer) confirm(ctx context.Context, want []recovery.ReportPrefix) error {
	scan, err := p.Scan(ctx, p.stream)
	if err != nil {
		return err
	}
	if len(want) != 1 || want[0] != scan.Prefix() || want[0].Through == 0 {
		return errors.New("origin changed")
	}
	p.synced = true
	return nil
}

func (p *sealPlanPeer) Reconcile(ctx context.Context, s recovery.Submission) (recovery.Sealed, error) {
	if p.loseReply && p.report != nil && len(s.Reports) == 1 && bytes.Equal(s.Reports[0].Raw, p.report) {
		return p.a.replayFirstSerialSeal(ctx, p.proof, s)
	}
	if !p.synced || len(s.Reports) != 1 || p.report != nil {
		return recovery.Sealed{}, errors.New("unexpected submission")
	}
	p.report = bytes.Clone(s.Reports[0].Raw)
	out, err := p.a.firstSerialSeal(ctx, p.proof, s, record.Time{})
	p.seal = bytes.Clone(out.Seal)
	if p.loseReply && out.Durable && err == nil {
		return recovery.Sealed{}, errInjected
	}
	return out, err
}

func sealPlanNode(t *testing.T, x *serialExclusion) *Node {
	t.Helper()
	dir := t.TempDir()
	manifest := fmt.Appendf(nil, `{"format_version":1,"node_id":%q}`, x.old.Node.String())
	if err := errors.Join(os.Chmod(dir, 0700), os.WriteFile(filepath.Join(dir, "node.json"), manifest, 0600)); err != nil {
		t.Fatal(err)
	}
	life, err := cluster.Start(t.Context(), dir, x.authority.Cluster, x.old.Node)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := life.Close(); err != nil {
			t.Error(err)
		}
	})
	x.successor = record.Launch{Node: x.old.Node, Incarnation: life.Identity().Incarnation}
	a := segment.ExclusionAttestation{Cluster: x.authority.Cluster, Old: x.old, Successor: x.successor, Boot: id(91),
		LocalCache: segment.CacheUnmounted, Clients: segment.ClientsNone, Revocations: []record.Launch{x.authority.Sequencer}}
	x.exclusion, err = segment.ExclusionAttestationHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return &Node{lifetime: life, formation: &formationStore{control: dir}}
}

func (p *sealPlanPeer) restart(t *testing.T, n *Node) *recovery.Machine {
	t.Helper()
	x := p.proof
	a := x.authority
	p.answer = recovery.Discovered{Authority: a, Reachable: true, Continuous: true, Pointer: &recovery.Pointer{
		Authority: p.a.hash, Sequencer: a.Sequencer.Node, Partner: a.OwnerPartner.Node}}
	intent := restartIntent{node: n, prior: x.old, successor: x.successor, authority: p.a.hash, closure: a.Closure, attempt: x.attempt}
	m, err := recovery.New(recovery.Config{
		Cluster: a.Cluster, Closure: a.Closure, Previous: x.old, Successor: x.successor, Attempt: x.attempt,
		PriorOrder: map[record.Launch]int{x.old: 1}, Hints: recovery.Hints{Candidate: &a}, Admitted: a.Admitted,
		ListStreams:   func(context.Context) ([]record.OriginStream, error) { return []record.OriginStream{p.stream}, nil },
		SaveExclusion: intent.saveExclusion, SaveReportIntent: intent.saveReports, SyncReports: p.confirm, SaveInstallPlan: intent.saveInstallPlan,
		Observed: func() record.Time { return record.Time{} }, Store: intent, Excluder: restartProof{a.Sequencer},
		Discovery: p, Disk: p, Sequencer: p, Frontend: p,
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSerialSealBindsSuccessorPlan(t *testing.T) {
	c, a, x, sub := firstSealInput(t, 9817)
	n := sealPlanNode(t, &x)
	p := &sealPlanPeer{disk: c.disks[roleC], stream: sub.Reports[0].Stream, a: a, proof: x}
	m := p.restart(t, n)
	before, err := p.Scan(t.Context(), p.stream)
	if err != nil {
		t.Fatal(err)
	}
	next := a.serial.Next()
	for range 2 {
		status, err := RunRecovery(t.Context(), func(record.Hash, recovery.Status) error { return nil }, a.hash, m)
		if err == nil || !strings.Contains(err.Error(), "unsupported restart intent") || status.Phase != recovery.Installing || status.Readiness().ServingReady {
			t.Fatalf("did not stop at INSTALLING: %+v %v", status, err)
		}
		after, err := p.Scan(t.Context(), p.stream)
		if err != nil || before.Prefix() != after.Prefix() {
			t.Fatal("origin changed", err)
		}
		scan, err := recovery.ScanStream(t.Context(), c.disks[roleA], a.serial.Stream(), segment.OriginLimits{Instance: trimLimits.Instance})
		if err != nil || uint64(len(scan.Frames)) != next || !bytes.Equal(scan.Frames[next-1].Raw, p.seal) {
			t.Fatal("expected exactly one matching seal", err)
		}
		p.checkPlan(t, n.formation.control)
	}
}

func (p *sealPlanPeer) checkPlan(t *testing.T, dir string) {
	t.Helper()
	path := "restart-install-plan-v1-" + p.proof.attempt.String() + "-" + p.proof.authority.Closure.String() + ".json"
	data, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]string
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"phase": "INSTALLING", "digest": planSum(p.report), "seals": "1", "seal_digest": planSum(p.seal), "resend": "0", "declines": "0"} {
		if fields[key] != want {
			t.Errorf("%s = %s want %s", key, fields[key], want)
		}
	}
}

func TestSerialSealLostReply(t *testing.T) {
	c, a, x, sub := firstSealInput(t, 9818)
	n := sealPlanNode(t, &x)
	p := &sealPlanPeer{disk: c.disks[roleC], stream: sub.Reports[0].Stream, a: a, proof: x, loseReply: true}
	m := p.restart(t, n)
	next := a.serial.Next()
	run := func() (recovery.Status, error) {
		return RunRecovery(t.Context(), func(record.Hash, recovery.Status) error { return nil }, a.hash, m)
	}
	status, err := run()
	if !errors.Is(err, errInjected) || status.Phase != recovery.Reconciling || a.serial.Next() != next+1 {
		t.Fatalf("first reply %+v %v", status, err)
	}
	status, err = run()
	if err == nil || !strings.Contains(err.Error(), "unsupported restart intent") || status.Phase != recovery.Installing || status.Readiness().ServingReady || a.serial.Next() != next+1 {
		t.Fatalf("replay %+v %v", status, err)
	}
	p.checkPlan(t, n.formation.control)
}
