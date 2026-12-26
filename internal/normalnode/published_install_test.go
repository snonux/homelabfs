package normalnode

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Cross the install intent with the actual old streams. Discovery,
// client exclusion and the delivery of the report and seal are modeled.
// Keep the endpoint latched and the successor held at registration.
type publishedPeer struct {
	sealPlanPeer
	ticket    *RestartSeal
	readback  []byte
	installed bool
}

func (p *publishedPeer) Reconcile(ctx context.Context, s recovery.Submission) (recovery.Sealed, error) {
	if !p.synced || len(s.Reports) != 1 || p.report != nil {
		return recovery.Sealed{}, ErrNotReady
	}
	p.report = bytes.Clone(s.Reports[0].Raw)
	out, err := p.a.firstPublishedSeal(ctx, p.proof, s.Attestation, p.report, record.Time{})
	p.seal = bytes.Clone(out.Seal)
	p.ticket.raw, p.ticket.attestation, p.ticket.report = p.seal, bytes.Clone(s.Attestation), s.Reports[0].Ref
	return out, err
}

func (p *publishedPeer) Append(ctx context.Context, stream record.OriginStream, raw []byte) (record.NormalRef, error) {
	var zero record.NormalRef
	if !bytes.Equal(raw, p.report) || stream != p.stream || p.readback != nil {
		return zero, ErrNotReady
	}
	src, err := segment.OpenRollingOriginSource(ctx, p.disk, stream, segment.OriginLimits{Instance: trimLimits.Instance})
	if err != nil {
		return zero, err
	}
	ref, err := src.Append(ctx, raw)
	if err != nil {
		return zero, err
	}
	p.readback, err = src.Read(ctx, ref)
	if err != nil || !bytes.Equal(raw, p.readback) || ref != p.ticket.report {
		return zero, errors.Join(err, ErrNotReady)
	}
	return ref, nil
}

func (p *publishedPeer) Register(ctx context.Context, next record.Launch) error {
	if next != p.proof.successor || p.readback == nil {
		return ErrNotReady
	}
	if err := p.ticket.installPublished(ctx, p.proof, p.readback); err != nil {
		return err
	}
	p.installed = true
	return errFakeUnwired
}

func (p *publishedPeer) machine(t *testing.T, n *Node) *recovery.Machine {
	t.Helper()
	x, a := p.proof, p.proof.authority
	p.answer = recovery.Discovered{Authority: a, Reachable: true, Continuous: true, Pointer: &recovery.Pointer{
		Authority: p.a.hash, Sequencer: a.Sequencer.Node, Partner: a.OwnerPartner.Node}}
	intent := restartIntent{node: n, prior: x.old, successor: x.successor, authority: p.a.hash, closure: a.Closure, attempt: x.attempt}
	plan := &replicaPlan{restartIntent: intent}
	m, err := recovery.New(recovery.Config{
		Cluster: a.Cluster, Closure: a.Closure, Previous: x.old, Successor: x.successor, Attempt: x.attempt,
		PriorOrder: map[record.Launch]int{x.old: 1}, Hints: recovery.Hints{Candidate: &a}, Admitted: a.Admitted,
		ListStreams:   func(context.Context) ([]record.OriginStream, error) { return []record.OriginStream{p.stream}, nil },
		SaveExclusion: intent.saveExclusion, SaveReportIntent: intent.saveReports, SyncReports: p.confirm, SaveInstallPlan: plan.save,
		Observed: func() record.Time { return record.Time{} }, Store: plan, Excluder: restartProof{a.Sequencer},
		Discovery: p, Disk: p, Sequencer: p, Frontend: p,
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func publishedAttempt(t *testing.T, seed uint64) (*clientWorld, *publishedPeer, *Node) {
	t.Helper()
	c, a, x, sub := firstSealInput(t, seed)
	n := sealPlanNode(t, &x)
	sessions := RestartSessions{Node: c.hosts[roleA]}
	peer := cluster.Identity{Node: x.successor.Node, Incarnation: x.successor.Incarnation, Cluster: x.authority.Cluster}
	descriptor, err := sessions.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	r := sessions.Node.Replication()
	sessionID, ok := r.SessionWith(peer.Node)
	if !ok {
		t.Fatal("missing C session")
	}
	c.away(roleC, sessionID)
	c.net.settle()
	if err := sessions.Negotiate(peer, id(108), descriptor); err != nil {
		t.Fatal(err)
	}
	ticket := &RestartSeal{sessions: sessions, prior: r.exclusion(peer.Node)}
	p := &publishedPeer{sealPlanPeer: sealPlanPeer{disk: c.disks[roleC], stream: sub.Reports[0].Stream, a: a, proof: x}, ticket: ticket}
	return c, p, n
}

func TestPublishedInstallThroughReadback(t *testing.T) {
	c, p, n := publishedAttempt(t, 9947)
	m := p.machine(t, n)
	st, err := RunRecovery(t.Context(), func(record.Hash, recovery.Status) error { return nil }, p.a.hash, m)
	if !errors.Is(err, errFakeUnwired) || !p.installed || st.Phase != recovery.Installing || st.Readiness().ServingReady {
		t.Fatalf("install %+v: %v", st, err)
	}
	p.checkPlan(t, n.formation.control)
	r := c.nodes[roleA].r
	if got, ok := r.auth.Expected(p.proof.old.Node); !ok || got != p.proof.successor || !r.excluding(got.Node) {
		t.Fatal("wrong expectation or ordinary latch released")
	}
	c.machine(func(cl *closure) {
		held := cl.machine.Coverage()
		if len(held) != 1 || held[0].Last != p.ticket.report || held[0].Through != 7 || held[0].Holder != p.proof.successor {
			t.Errorf("coverage %+v", held)
		}
	})
	if err := p.ticket.installPublished(t.Context(), p.proof, p.readback); err == nil {
		t.Fatal("installed twice")
	}
}
