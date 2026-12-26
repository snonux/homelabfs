package normalnode

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// The append advanced the journal but its readback failed. Even after
// the backend recovers and can return those bytes, no reply was earned.
func TestReviewSealReplyReadback(t *testing.T) {
	wrap := func(rc *RoleConfig) {
		j := rc.Journals.(SegmentJournals)
		j.Backend = &reviewSealDisk{Backend: j.Backend}
		rc.Journals = j
	}
	c := newClientWorldLimited(t, 9854, ClientOptions{ReadTimeout: 5 * time.Second}, simLimits, wrap, rolls, withRights)
	c.writes(roleC, "first")
	c.net.settle()
	stopAll(t, c.nodes[roleC].r, fence.OriginChoice)
	s := clientSerialSubmission(t, c)
	x := serialExclusion{authority: c.authority, old: s.Old, successor: s.Successor, attempt: s.Attempt, exclusion: s.Exclusion, continuous: true}
	a := c.closureOfA()
	j := a.source.source.(*SharedJournal)
	disk := c.nodes[roleA].r.roles.cfg.Journals.(*SharedJournals).backend.(*reviewSealDisk)
	n := a.serial.Next()
	fault := &reviewSealFault{j: j, read: true, path: fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(j.Stream()), n)}
	disk.armed.Store(fault)
	out, err := a.firstSerialSeal(t.Context(), x, s, record.Time{})
	disk.armed.Store(nil)
	if !fault.hit.Load() || err == nil || out.Durable || a.serial.Next() != n+1 || a.firstReceipt != nil {
		t.Fatalf("fault hit %v err %v next %d receipt %v", fault.hit.Load(), err, a.serial.Next(), a.firstReceipt)
	}
	_ = reviewNoSealReply(t, a, x, s) // either a refused journal or no receipt
}

func reviewNoSealReply(t *testing.T, a *closure, x serialExclusion, s recovery.Submission) error {
	t.Helper()
	n := a.serial.Next()
	out, err := a.replayFirstSerialSeal(t.Context(), x, s)
	if out.Durable || out.Hold == recovery.Running || len(out.Seal) != 0 || len(out.Resend) != 0 || a.serial.Next() != n {
		t.Fatalf("invalid replay %+v err %v", out, err)
	}
	return err
}

// Change a valid report's frame identity without changing its decision.
func TestReviewSealReplyInputs(t *testing.T) {
	c, a, x, s := firstSealInput(t, 9855)
	first, err := a.firstSerialSeal(t.Context(), x, s, record.Time{Seconds: 8})
	if err != nil || !first.Durable {
		t.Fatal(err)
	}
	r := s.Reports[0]
	rec, err := record.DecodeNormal(r.Raw)
	if err != nil {
		t.Fatal(err)
	}
	rec.Observed.Seconds++
	r.Raw, err = record.EncodeNormal(rec)
	if err != nil {
		t.Fatal(err)
	}
	r.Ref, err = record.NormalReference(r.Raw)
	if err != nil || r.Ref == s.Reports[0].Ref {
		t.Fatal("expected another report", err)
	}
	changed := s
	changed.Reports = []recovery.Report{r}
	if err := reviewNoSealReply(t, a, x, changed); err != nil {
		t.Fatal(err)
	}
	weak := x
	weak.continuous = false
	if err := reviewNoSealReply(t, a, weak, s); err != nil {
		t.Fatal(err)
	}
	weak = x
	weak.assertions = []segment.DurableAssertion{{Stream: r.Stream, Through: r.Ref.Sequence}}
	if err := reviewNoSealReply(t, a, weak, s); err != nil {
		t.Fatal(err)
	}
	out, err := a.replayFirstSerialSeal(t.Context(), x, s)
	if err != nil || !out.Durable || !bytes.Equal(first.Seal, out.Seal) {
		t.Fatal("original replay", err)
	}
	stopAll(t, c.nodes[roleA].r, fence.SequencerGate)
	if err := reviewNoSealReply(t, a, x, s); !errors.Is(err, ErrGateStopped) {
		t.Fatal("stopped", err)
	}
}

// A pending COMMIT requires retransmission. Mutating a prior reply must
// have no effect on either returned reference or their order.
func TestReviewSealReplyPending(t *testing.T) {
	a, x, s := reviewUnseenChoice(t)
	first, err := a.firstSerialSeal(t.Context(), x, s, record.Time{})
	if err != nil || !first.Durable || len(first.Resend) != 2 {
		t.Fatal("pending COMMIT", err)
	}
	n := a.serial.Next()
	want := slices.Clone(first.Resend)
	first.Resend[0] = record.NormalRef{}
	for range 2 {
		out, err := a.replayFirstSerialSeal(t.Context(), x, s)
		if err != nil || !out.Durable || !bytes.Equal(first.Seal, out.Seal) || !slices.Equal(want, out.Resend) || a.serial.Next() != n {
			t.Fatalf("pending replay %+v %v", out, err)
		}
		out.Resend[1] = record.NormalRef{}
	}
}
