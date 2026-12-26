package normalnode

import (
	"bytes"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Only the canonical report and proof cross the simulated boundary.
// A must have every exact old frame itself before appending anything.
func TestPublishedSealFromRetainedFrames(t *testing.T) {
	_, a, x, s := firstSealInput(t, 9911)
	report := s.Reports[0]
	next := a.serial.Next()
	seal := func() recovery.Sealed {
		t.Helper()
		out, err := a.firstPublishedSeal(t.Context(), x, s.Attestation, report.Raw, record.Time{})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if len(report.Frames) != 6 {
		t.Fatal("expected two complete operations")
	}
	for ref, raw := range report.Frames {
		a.frames.Forget(ref)
		if out := seal(); out.Durable || out.Hold == recovery.Running || next != a.serial.Next() {
			t.Fatalf("missing frame %v: %+v", ref.Sequence, out)
		}
		if err := a.frames.Retain(ref, raw); err != nil {
			t.Fatal(err)
		}
	}
	out := seal()
	if !out.Durable || out.Hold != recovery.Running || len(out.Resend) != 0 || a.serial.Next() != next+1 {
		t.Fatalf("seal: %+v", out)
	}
	f, err := record.DecodeNormal(out.Seal)
	p, ok := f.Payload.(record.LifetimeSeal)
	if err != nil || !ok || p.State != 2 || p.IssuedThrough != 2 || len(p.Grants) != 2 || len(p.Retained) != 6 ||
		len(p.Unresolved) != 0 || len(p.Reports) != 1 || p.Reports[0] != report.Ref {
		t.Fatalf("wrong seal: %+v, %v", p, err)
	}
	if again := seal(); again.Durable || again.Hold == recovery.Running || next+1 != a.serial.Next() {
		t.Fatal("sealed twice")
	}
}

func TestPublishedSealRefusesEarlierCut(t *testing.T) {
	_, a, x, s := firstSealInput(t, 9912)
	r := s.Reports[0]
	f, err := record.DecodeNormal(r.Raw)
	if err != nil {
		t.Fatal(err)
	}
	p := r.Payload
	p.Fragments, p.Choices, p.Results = p.Fragments[:1], p.Choices[:1], p.Results[:1]
	p.VerifiedThrough, p.Last = 3, &p.Results[0]
	f.Sequence, f.Payload = 4, p
	first, err := record.EncodeNormal(f)
	if err != nil || bytes.Equal(first, r.Raw) {
		t.Fatal("expected valid shorter prefix", err)
	}
	next := a.serial.Next()
	out, err := a.firstPublishedSeal(t.Context(), x, s.Attestation, first, record.Time{})
	if err != nil || out.Durable || out.Hold == recovery.Running || a.serial.Next() != next {
		t.Fatalf("earlier prefix: %+v, %v", out, err)
	}
}
