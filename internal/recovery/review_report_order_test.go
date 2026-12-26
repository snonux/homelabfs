package recovery

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Only the store and the sequencer may be called in RECONCILING.
type reviewReportPeer struct {
	Excluder
	Discovery
	Disk
	Frontend
	owner   record.Launch
	sent    []Submission
	intents int
}

var errReviewReportBusy = errors.New("old ledger busy")

func (p *reviewReportPeer) Intent(_ context.Context, _ record.UUID, phase Phase) error {
	if phase != Reconciling {
		return errors.New("wrong phase")
	}
	p.intents++
	return nil
}

func (p *reviewReportPeer) Reconcile(_ context.Context, s Submission) (Sealed, error) {
	p.sent = append(p.sent, s)
	if len(p.sent) == 2 {
		return Sealed{}, errReviewReportBusy
	}
	seal := record.LifetimeSeal{Authority: s.Reports[0].Payload.Authority, Old: s.Old, Successor: s.Successor, Attempt: s.Attempt, Exclusion: s.Exclusion, State: 1}
	for _, r := range s.Reports {
		seal.Reports = append(seal.Reports, r.Ref)
	}
	seal.Reports = sortedRefs(seal.Reports)
	stream := s.Reports[0].Stream
	stream.Origin = p.owner.Node
	raw, _, err := SealFrame(seal, stream, uint64(len(p.sent)), p.owner, record.Time{})
	return Sealed{Seal: raw, Durable: true}, err
}

func reviewReportScan(t *testing.T, stream record.OriginStream, l record.Launch, j byte) Scan {
	t.Helper()
	stream.Journal = record.UUID{j}
	rec := record.NormalRecord{Stream: stream, Sequence: 1, Creator: l, Operation: record.UUID{25},
		Payload: record.OriginOpen{Segment: record.UUID{26}, MaximumBytes: 2048}}
	raw, err := record.EncodeNormal(rec)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return Scan{Stream: stream, Frames: []Frame{{Ref: ref, Record: rec, Raw: raw}}, Inspection: segment.OriginInspection{Last: &ref, VerifiedThrough: 1}}
}

func reviewReportMachine(t *testing.T) (*Machine, *reviewReportPeer, record.Launch) {
	t.Helper()
	seed := orderMachine()
	c := seed.cfg
	old := c.Previous
	old.Incarnation = record.UUID{1}
	p := &reviewReportPeer{owner: record.Launch{Node: record.UUID{17}, Incarnation: record.UUID{18}}}
	c.Cluster, c.Closure = seed.scans[0].Stream.Cluster, record.UUID{20}
	c.Streams = []record.OriginStream{seed.scans[0].Stream}
	c.Store, c.Disk, c.Sequencer, c.Excluder, c.Discovery, c.Frontend = p, p, p, p, p, p
	c.PriorOrder = map[record.Launch]int{c.Previous: 2, old: 1}
	m, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	// The caller reuses its map after New. The machine must retain its snapshot.
	c.PriorOrder[old], c.PriorOrder[c.Previous] = 2, 1
	m.hash, m.exclusion, m.authority.Sequencer = seed.hash, seed.exclusion, p.owner
	s := c.Streams[0]
	m.authority.Cluster = s.Cluster
	m.authority.Volumes = []record.NormalVolume{{Volume: s.Volume, Generation: s.Generation, Configuration: s.Configuration, Epoch: s.Epoch}}
	m.advance(Reconciling)
	return m, p, old
}

// The oldest launch sorts first by UUID and both streams end at sequence one.
// The newest launch has two reports and must be submitted and sealed once,
// even when the next call fails and the phase is retried.
func TestReviewReportOrderThroughStep(t *testing.T) {
	m, p, old := reviewReportMachine(t)
	s, recent := m.cfg.Streams[0], m.cfg.Previous
	m.scans = []Scan{reviewReportScan(t, s, old, 41), reviewReportScan(t, s, recent, 42), reviewReportScan(t, s, recent, 43)}
	status, err := m.Step(t.Context())
	if !errors.Is(err, errReviewReportBusy) || status.Phase != Reconciling || len(p.sent) != 2 {
		t.Fatalf("first step %+v, %v, %d submissions", status, err, len(p.sent))
	}
	if p.sent[0].Old != recent || len(p.sent[0].Reports) != 2 || p.sent[1].Old != old || len(p.sent[1].Reports) != 1 {
		t.Fatal("wrong grouping or order across streams")
	}
	status, err = m.Step(t.Context())
	if err != nil || status.Phase != Installing || len(p.sent) != 3 || !reflect.DeepEqual(p.sent[1], p.sent[2]) || p.intents != 1 {
		t.Fatalf("retry %+v, %v, %d submissions, %d intents", status, err, len(p.sent), p.intents)
	}
}

// This stream encodes correctly, but its author never appears in PriorOrder.
func TestReviewReportRetryAfterUnknownLaunch(t *testing.T) {
	m, p, _ := reviewReportMachine(t)
	s, other := m.cfg.Streams[0], m.cfg.Previous
	other.Incarnation = record.UUID{87}
	m.scans = []Scan{reviewReportScan(t, s, m.cfg.Previous, 42), reviewReportScan(t, s, other, 43)}
	for range 3 {
		status, err := m.Step(t.Context())
		if err == nil || status.Phase != Reconciling || len(p.sent) != 0 || p.intents != 1 {
			t.Fatalf("unknown launch %+v, %v, %d submissions, %d intents", status, err, len(p.sent), p.intents)
		}
	}
}
