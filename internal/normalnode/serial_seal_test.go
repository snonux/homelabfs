package normalnode

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// The two calls run through real client roles and rolling journals. The
// previous client then stops. Only this fixture supplies the exclusion.
func firstSealInput(t *testing.T, seed uint64) (*clientWorld, *closure, serialExclusion, recovery.Submission) {
	t.Helper()
	c := newClientWorldLimited(t, seed, ClientOptions{ReadTimeout: 5 * time.Second}, simLimits, rolls, withRights)
	c.writes(roleC, "first")
	c.writes(roleC, "second")
	c.net.settle()
	stopAll(t, c.nodes[roleC].r, fence.OriginChoice)
	s := clientSerialSubmission(t, c)
	x := serialExclusion{authority: c.authority, old: c.nodes[roleC].launch, successor: s.Successor, attempt: s.Attempt, exclusion: s.Exclusion, continuous: true}
	return c, c.closureOfA(), x, s
}

func TestFirstSerialSeal(t *testing.T) {
	c, cl, x, s := firstSealInput(t, 9712)
	n := cl.serial.Next()
	out, err := cl.firstSerialSeal(t.Context(), x, s, record.Time{})
	if err != nil || !out.Durable || out.Hold != recovery.Running || len(out.Resend) != 0 {
		t.Fatalf("first seal %v %q durable %v: %v", out.Hold, out.Reason, out.Durable, err)
	}
	own, err := recovery.ScanStream(t.Context(), c.disks[roleA], cl.serial.Stream(), segment.OriginLimits{Instance: trimLimits.Instance})
	if err != nil {
		t.Fatal(err)
	}
	if uint64(len(own.Frames)) != n || !bytes.Equal(own.Frames[n-1].Raw, out.Seal) {
		t.Fatal("missing durable exact seal")
	}
	seal, ok := own.Frames[n-1].Record.Payload.(record.LifetimeSeal)
	if !ok || seal.IssuedThrough != 2 || len(seal.Retained) != 6 || seal.Attempt != x.attempt || seal.Old != x.old || seal.Successor != x.successor {
		t.Fatal("wrong durable decision")
	}
	again, err := cl.firstSerialSeal(t.Context(), x, s, record.Time{})
	if err != nil || again.Hold == recovery.Running || again.Durable || cl.serial.Next() != n+1 {
		t.Fatalf("second seal %v %q: %v", again.Hold, again.Reason, err)
	}
}

func TestFirstSerialSealRefusesBeforeAppend(t *testing.T) {
	c, cl, x, s := firstSealInput(t, 9713)
	n := cl.serial.Next()
	refuse := func(ctx context.Context, x serialExclusion, s recovery.Submission, want error) {
		t.Helper()
		out, err := cl.firstSerialSeal(ctx, x, s, record.Time{})
		if !errors.Is(err, want) || out.Hold == recovery.Running || out.Durable || len(out.Seal) != 0 || cl.serial.Next() != n {
			t.Fatalf("refusal: %v %q durable %v next %d: %v, want %v", out.Hold, out.Reason, out.Durable, cl.serial.Next(), err, want)
		}
	}
	bad := x
	bad.continuous = false
	refuse(t.Context(), bad, s, nil)
	bad = x
	bad.attempt = id(13)
	refuse(t.Context(), bad, s, nil)
	bad = x
	bad.assertions = []segment.DurableAssertion{{Stream: s.Reports[0].Stream, Through: s.Reports[0].Ref.Sequence}}
	refuse(t.Context(), bad, s, nil)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	refuse(canceled, x, s, context.Canceled)
	stopAll(t, c.nodes[roleA].r, fence.SequencerGate)
	refuse(t.Context(), x, s, ErrGateStopped)
}
