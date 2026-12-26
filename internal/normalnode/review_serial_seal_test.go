package normalnode

import (
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/transport"
)

// C chose COMMIT and flushed it, but A never saw that choice before
// reconciliation. The original report names it both in Last and Choices.
func reviewUnseenChoice(t *testing.T) (*closure, serialExclusion, recovery.Submission) {
	t.Helper()
	c := newClientWorldLimited(t, 9744, ClientOptions{ReadTimeout: 5 * time.Second}, simLimits, rolls, withRights)
	var dropped atomic.Bool
	c.net.lose.set(func(f transport.Frame) bool {
		if f.Session != c.ac {
			return false
		}
		ref, err := record.NormalReference(f.Body)
		if err == nil && ref.Kind == record.NormalChoiceKind {
			dropped.Store(true)
		}
		return dropped.Load()
	})
	req, err := c.create(roleC, "commit")
	if err != nil {
		t.Fatal(err)
	}
	c.until("C sending the choice", dropped.Load)
	c.away(roleC, c.ac)
	if code := c.code(req); code != fsapi.IO {
		t.Fatalf("unseen COMMIT returned %v, want IO", code)
	}
	c.net.settle()
	stopAll(t, c.nodes[roleC].r, fence.OriginChoice)
	s := clientSerialSubmission(t, c)
	x := serialExclusion{authority: c.authority, old: c.nodes[roleC].launch, successor: s.Successor, attempt: s.Attempt, exclusion: s.Exclusion, continuous: true}
	p := s.Reports[0].Payload
	if len(p.Choices) != 1 || p.Last == nil || p.Choices[0] != *p.Last || len(p.Fragments) != 1 {
		t.Fatal("need the final durable choice")
	}
	cl := c.closureOfA()
	if _, ok := cl.frames.Frame(*p.Last); ok {
		t.Fatal("choice reached A")
	}
	return cl, x, s
}

func reviewSealOmitLast(t *testing.T, r *recovery.Report) {
	t.Helper()
	delete(r.Frames, *r.Payload.Last)
	r.Payload.Choices = nil
	rec, err := record.DecodeNormal(r.Raw)
	if err != nil {
		t.Fatal(err)
	}
	rec.Payload = r.Payload
	r.Raw, err = record.EncodeNormal(rec)
	if err != nil {
		t.Fatal(err)
	}
	r.Ref, err = record.NormalReference(r.Raw)
	if err != nil {
		t.Fatal(err)
	}
}

func TestReviewFirstSealLastChoice(t *testing.T) {
	cl, x, s := reviewUnseenChoice(t)
	reviewSealOmitLast(t, &s.Reports[0])
	n := cl.serial.Next()
	out, err := cl.firstSerialSeal(t.Context(), x, s, record.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Hold != recovery.Quarantined || out.Durable || len(out.Seal) != 0 || cl.serial.Next() != n {
		var unresolved int
		if rec, err := record.DecodeNormal(out.Seal); err == nil {
			unresolved = len(rec.Payload.(record.LifetimeSeal).Unresolved)
		}
		t.Fatalf("report admits a final COMMIT and omits its choice: hold %v, reason %q, durable %v, unresolved %d, next %d was %d", out.Hold, out.Reason, out.Durable, unresolved, cl.serial.Next(), n)
	}
}

func TestReviewFirstSealCompleteChoice(t *testing.T) {
	cl, x, s := reviewUnseenChoice(t)
	out, err := cl.firstSerialSeal(t.Context(), x, s, record.Time{})
	if err != nil || !out.Durable || out.Hold != recovery.Running || len(out.Resend) != 2 || out.Resend[0] != s.Reports[0].Payload.Fragments[0] || out.Resend[1] != *s.Reports[0].Payload.Last {
		t.Fatalf("complete report: %v %q durable %v resend %d err %v", out.Hold, out.Reason, out.Durable, len(out.Resend), err)
	}
}
