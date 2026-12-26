package recovery

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The transport adapter drops the in-memory descriptor after sending.
// It returns a seal that references the original report but omits its tail.
type reviewDiscardTail struct{ *reviewReportPeer }

func (p reviewDiscardTail) Reconcile(ctx context.Context, s Submission) (Sealed, error) {
	s.Reports[0].Payload.Torn = nil
	return p.reviewReportPeer.Reconcile(ctx, s)
}

func TestReviewSealSubmissionCannotEraseTail(t *testing.T) {
	m, peer, _ := reviewReportMachine(t)
	s := m.cfg.Streams[0]
	m.scans = []Scan{{Stream: s}}
	m.scans[0].Inspection.Torn = &record.TornTail{Stream: s, Sequence: 1, Length: 13, SHA256: record.Hash{57}}
	m.cfg.Sequencer = reviewDiscardTail{peer}
	st, err := m.Step(t.Context())
	if err != nil || len(peer.sent) != 1 {
		t.Fatalf("submitted %d times, %v", len(peer.sent), err)
	}
	sent, err := record.DecodeNormal(peer.sent[0].Reports[0].Raw)
	if err != nil || sent.Payload.(record.LifetimeReport).Torn == nil {
		t.Fatal("sent bytes must still report the tail", err)
	}
	if st.Phase != Reconciling || st.Hold != Quarantined || st.Reason != "seal-torn" || len(m.seals) != 0 {
		t.Fatalf("seal omitted a reported tail after submission reuse: %+v", st)
	}
}

type reviewSealDiscovery struct{ answer Discovered }

func (d reviewSealDiscovery) Discover(context.Context) (Discovered, error) {
	return d.answer, nil
}

func TestReviewSealKeepsDiscoveredHistory(t *testing.T) {
	m, p, _ := reviewReportMachine(t)
	a := m.authority
	a.Registry, a.RegistryRevision = record.UUID{30}, 1
	a.Closure, a.ManifestVersion, a.RecoveryGeneration = m.cfg.Closure, 1, record.UUID{31}
	a.OwnerPartner = record.Launch{Node: record.UUID{32}, Incarnation: record.UUID{33}}
	a.Admitted = []record.UUID{m.cfg.Previous.Node, p.owner.Node, a.OwnerPartner.Node}
	a.Volumes[0].Replicas = a.Admitted
	a.FenceLineage = []record.Hash{{34}}
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.Discovery = reviewSealDiscovery{Discovered{Authority: a, Pointer: &Pointer{Authority: h, Sequencer: p.owner.Node,
		Partner: a.OwnerPartner.Node}, Reachable: true, Continuous: true}}
	m.revoked[p.owner.Node] = p.owner
	m.scans = []Scan{{Stream: m.cfg.Streams[0]}}
	m.advance(Discovering)
	if st, err := m.Step(t.Context()); err != nil || st.Phase != Reconciling || st.Hold != Running {
		t.Fatalf("discovery: %+v, %v", st, err)
	}
	a.Volumes[0].Epoch++ // Discovery has reused the backing array.
	if st, err := m.Step(t.Context()); err != nil || st.Phase != Installing || len(m.seals) != 1 {
		t.Fatalf("exact seal for discovered epoch: %+v, %v", st, err)
	}
}
