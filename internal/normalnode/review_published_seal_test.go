package normalnode

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

func reviewPublishedRefusal(t *testing.T, a *closure, x serialExclusion, proof, raw []byte, want error) {
	t.Helper()
	next := a.serial.Next()
	out, err := a.firstPublishedSeal(t.Context(), x, proof, raw, record.Time{})
	if !errors.Is(err, want) || out.Durable || out.Hold == recovery.Running || len(out.Seal)+len(out.Resend) != 0 ||
		a.serial.Next() != next || a.firstReceipt != nil {
		t.Fatalf("hold %v durable %v next %d was %d receipt %v error %v", out.Hold, out.Durable, a.serial.Next(), next, a.firstReceipt, err)
	}
}

// Keep the last result, all counts, the visible cut and the issued frontier
// intact. The first result in both the report and the frame store now differs
// from what A accepted on disk.
func TestReviewPublishedSealEarlierResult(t *testing.T) {
	_, a, x, s := firstSealInput(t, 9919)
	r := s.Reports[0]
	old := r.Payload.Results[0]
	f, err := record.DecodeNormal(r.Frames[old])
	if err != nil {
		t.Fatal(err)
	}
	f.Observed.Seconds++
	other, err := record.EncodeNormal(f)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(other)
	if err != nil || ref == old {
		t.Fatal("expected a changed result", err)
	}
	rec, err := record.DecodeNormal(r.Raw)
	if err != nil {
		t.Fatal(err)
	}
	p := rec.Payload.(record.LifetimeReport)
	p.Results[0] = ref
	rec.Payload = p
	changed, err := record.EncodeNormal(rec)
	if err != nil {
		t.Fatal(err)
	}
	a.frames.Forget(old)
	if err := a.frames.Retain(ref, other); err != nil {
		t.Fatal(err)
	}
	reviewPublishedRefusal(t, a, x, s.Attestation, changed, nil)
	a.frames.Forget(ref)
	if err := a.frames.Retain(old, r.Frames[old]); err != nil {
		t.Fatal(err)
	}
	if out, err := a.firstPublishedSeal(t.Context(), x, s.Attestation, r.Raw, record.Time{}); err != nil || !out.Durable {
		t.Fatal("unmodified report refused", err, out.Reason)
	}
}

// A's coverage advanced past the reported end. The retained ledger
// still matches the original submission byte for byte.
func TestReviewPublishedSealCoverage(t *testing.T) {
	c, a, x, s := firstSealInput(t, 9920)
	r := s.Reports[0]
	c.machine(func(cl *closure) {
		if err := cl.machine.SeedCoverage([]record.SourceCoverage{recovery.Coverage(s.Successor, r.Ref)}); err != nil {
			t.Error(err)
		}
	})
	reviewPublishedRefusal(t, a, x, s.Attestation, r.Raw, nil)
}

func TestReviewPublishedSealSequencerFrames(t *testing.T) {
	_, a, x, s := firstSealInput(t, 9921)
	r := s.Reports[0]
	count := 0
	for _, ref := range a.frames.Refs() {
		if ref.Stream != a.serial.Stream() {
			continue
		}
		count++
		raw, ok := a.frames.Frame(ref)
		if !ok {
			t.Fatal("missing initial ledger frame")
		}
		a.frames.Forget(ref)
		reviewPublishedRefusal(t, a, x, s.Attestation, r.Raw, nil)
		if err := a.frames.Retain(ref, raw); err != nil {
			t.Fatal(err)
		}
	}
	if count != 10 {
		t.Fatalf("two serial grants should have ten ledger frames, got %d", count)
	}
	if err := a.frames.Retain(r.Ref, r.Raw); err != nil {
		t.Fatal(err)
	}
	reviewPublishedRefusal(t, a, x, s.Attestation, r.Raw, nil)
}

func TestReviewPublishedSealExclusionAndGate(t *testing.T) {
	c, a, x, s := firstSealInput(t, 9922)
	raw := s.Reports[0].Raw
	reviewPublishedRefusal(t, a, x, nil, raw, nil)
	bad := x
	bad.emptyOnly = true
	reviewPublishedRefusal(t, a, bad, s.Attestation, raw, nil)
	bad = x
	bad.continuous = false
	reviewPublishedRefusal(t, a, bad, s.Attestation, raw, nil)
	stopAll(t, c.nodes[roleA].r, fence.SequencerGate)
	reviewPublishedRefusal(t, a, x, s.Attestation, raw, ErrGateStopped)
}

// A queued barrier leaves the machine between slots. Quiescence must
// still be checked in the same critical section.
func TestReviewPublishedSealQueuedBarrier(t *testing.T) {
	c := newClientWorldLimited(t, 9923, ClientOptions{Barriers: true, ReadTimeout: 5 * time.Second}, simLimits, rolls, withRights)
	c.writes(roleC, "first")
	c.net.settle()
	stopAll(t, c.nodes[roleC].r, fence.OriginChoice)
	s := clientSerialSubmission(t, c)
	r := s.Reports[0]
	q := sequencer.BarrierRequest{Operation: id(93), Origin: r.Stream, Launch: s.Old, Scope: sequencer.VolumeSync}
	c.machine(func(a *closure) {
		h := recovery.SerialHistory{Origin: s.Old, Frontiers: &recovery.SerialFrontiers{Issued: 1, Published: a.view.Frontiers().Visible}}
		if !a.retainedReport(&h, &r, serialExclusion{}) {
			t.Error("need a fully published report")
			return
		}
		r.Frames = nil
		if err := a.machine.SubmitBarrier(q); err != nil {
			t.Error(err)
			return
		}
		if !a.machine.Between() || a.machine.Quiescent() || a.retainedReport(&h, &r, serialExclusion{}) {
			t.Error("queued barrier ignored")
		}
		if !a.machine.CancelBarrier(q.Origin, q.Operation) || !a.retainedReport(&h, &r, serialExclusion{}) {
			t.Error("report refused after withdrawing queued barrier")
		}
	})
}
