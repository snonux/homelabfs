package recovery_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func TestLedgerRequiresExactReportBytes(t *testing.T) {
	w := newWorld(t)
	w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
	l := w.ledger(w.previous())
	if r := recovery.Reconcile(l, w.submission()); r.Hold != recovery.Running || len(r.Seal.Reports) != 1 {
		t.Fatal("empty stream still has one report", r)
	}
	for _, issue := range []string{"empty group", "changed view", "foreign epoch", "different operation"} {
		t.Run(issue, func(t *testing.T) {
			s := w.submission()
			report := &s.Reports[0]
			switch issue {
			case "empty group":
				s.Reports = nil
			case "changed view":
				report.Payload.Torn = &record.TornTail{Stream: report.Stream, Sequence: 1, Length: 1, SHA256: record.Hash{1}}
			default:
				rec, err := record.DecodeNormal(report.Raw)
				if err != nil {
					t.Fatal(err)
				}
				if issue == "foreign epoch" {
					rec.Stream.Epoch++
				} else {
					rec.Operation = uid(0xe4)
				}
				report.Stream = rec.Stream
				if report.Raw, err = record.EncodeNormal(rec); err != nil {
					t.Fatal(err)
				}
				if report.Ref, err = record.NormalReference(report.Raw); err != nil {
					t.Fatal(err)
				}
			}
			if r := recovery.Reconcile(l, s); r.Hold != recovery.Quarantined || len(r.Seal.Reports) != 0 {
				t.Fatalf("hold %v, reports %d", r.Hold, len(r.Seal.Reports))
			}
		})
	}
}

// Last is evidence even when A did not receive the frame itself. A
// report by this launch cannot simultaneously omit that very frame.
func TestLedgerRequiresListedLast(t *testing.T) {
	for _, phase := range []phase{phaseStage, phaseChoice, phaseResult} {
		t.Run(phase.String(), func(t *testing.T) {
			w, _ := crashedAt(t, phase)
			l, s := w.ledger(w.previous()), w.submission()
			l.Grants[0].Choice = nil
			r := &s.Reports[0]
			delete(r.Frames, *r.Payload.Last)
			switch phase {
			case phaseStage:
				r.Payload.Fragments = nil
			case phaseChoice:
				r.Payload.Choices = nil
			case phaseResult:
				r.Payload.Results = nil
			}
			rec, err := record.DecodeNormal(r.Raw)
			if err != nil {
				t.Fatal(err)
			}
			rec.Payload = r.Payload
			if r.Raw, err = record.EncodeNormal(rec); err != nil {
				t.Fatal(err)
			}
			if r.Ref, err = record.NormalReference(r.Raw); err != nil {
				t.Fatal(err)
			}
			if got := recovery.Reconcile(l, s); got.Hold != recovery.Quarantined || got.Seal.State != 0 {
				t.Fatalf("omitted %v: hold %v, %q", r.Payload.Last.Kind, got.Hold, got.Reason)
			}
		})
	}
}

// A list is grouped by kind. Membership in it does not prove that the
// fragment was already durable when the choice was recorded.
func TestLedgerRequiresFragmentBeforeChoice(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phaseChoice); err != nil {
		t.Fatal(err)
	}
	w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
	l, s := w.ledger(w.previous()), w.submission()
	r := &s.Reports[0]
	rewrite := func(raw []byte, seq uint64, payload any) ([]byte, record.NormalRef) {
		t.Helper()
		rec, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		rec.Sequence = seq
		if payload != nil {
			rec.Payload = payload
		}
		out, err := record.EncodeNormal(rec)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := record.NormalReference(out)
		if err != nil {
			t.Fatal(err)
		}
		return out, ref
	}
	part, f := rewrite(r.Frames[*c.fragment], 2, nil)
	choice, ch := rewrite(r.Frames[*c.choice], 1, record.OriginChoice{Grant: c.grantRef, Slot: c.grant.Slot,
		Choice: 1, Prepared: c.prepared, Fragment: []record.NormalRef{f}})
	r.Payload.Fragments, r.Payload.Choices, r.Payload.Last = []record.NormalRef{f}, []record.NormalRef{ch}, &f
	r.Raw, r.Ref = rewrite(r.Raw, 3, r.Payload)
	r.Frames = map[record.NormalRef][]byte{f: part, ch: choice}
	l.Grants[0].Choice = nil
	if got := recovery.Reconcile(l, s); got.Hold != recovery.Quarantined || len(got.Resend) != 0 {
		t.Fatalf("out-of-order COMMIT got hold %v, resend %d", got.Hold, len(got.Resend))
	}
}
