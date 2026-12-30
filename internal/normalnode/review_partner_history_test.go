package normalnode

import (
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

func reviewPartnerFrame(t *testing.T, f *recovery.Frame, payload any) {
	t.Helper()
	f.Record.Payload = payload
	raw, err := record.EncodeNormal(f.Record)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	f.Raw, f.Ref = raw, ref
}

// Rewrite the links right through A's visible frontier. Neither a stale
// reference nor a mismatched checksum should be the reason to refuse.
func reviewPartnerLast(t *testing.T, h recovery.SerialHistory, change string) recovery.SerialHistory {
	t.Helper()
	front := *h.Frontiers
	h.Frontiers = &front
	h.Frames, h.Partner = slices.Clone(h.Frames), slices.Clone(h.Partner)
	a, b := h.Frames[len(h.Frames)-3:], h.Partner[len(h.Partner)-2:]
	choice := b[0].Record.Payload.(record.OriginChoice)
	if change == "foreign fragment" {
		choice.Fragment = append([]record.NormalRef{h.Partner[0].Ref}, choice.Fragment...)
	}
	reviewPartnerFrame(t, &b[0], choice)
	target := func(f *recovery.Frame, ref record.NormalRef) {
		p := f.Record.Payload.(record.MemoryAcceptance)
		p.Target, p.Dependencies = ref, []record.NormalRef{ref}
		if change == "foreign dependency" && p.Phase == 3 {
			p.Dependencies = []record.NormalRef{h.Partner[2].Ref, ref}
		}
		if change == "longer durable prefix" && p.Phase == 3 {
			p.DurableThrough = uint64(len(h.Partner)) + 1
		}
		reviewPartnerFrame(t, f, p)
	}
	target(&a[0], b[0].Ref)
	selection := a[1].Record.Payload.(record.SlotSelection)
	selection.Choice, selection.Acceptance = b[0].Ref, a[0].Ref
	reviewPartnerFrame(t, &a[1], selection)
	result := b[1].Record.Payload.(record.NormalResult)
	result.Selected.Certificate = a[1].Ref
	if change == "wrong output" {
		result.Value.Code ^= 1
	}
	reviewPartnerFrame(t, &b[1], result)
	target(&a[2], b[1].Ref)
	front.Published = &result.Selected
	return h
}

func reviewPartnerHeld(t *testing.T, h recovery.SerialHistory, s recovery.Submission) {
	t.Helper()
	out := h.Reconcile(s)
	if out.Hold == recovery.Running || out.Seal.State != 0 || len(out.Verdicts)+len(out.Resend) != 0 {
		t.Fatalf("returned a decision for incomplete evidence: hold %v, state %d", out.Hold, out.Seal.State)
	}
}

func TestReviewPartnerHistoryLinks(t *testing.T) {
	h, s, b := partnerHistory(t)
	h.Partner = b
	if out := reviewPartnerLast(t, h, "").Reconcile(s); out.Hold != recovery.Running {
		t.Fatalf("relinked history: %v %q", out.Hold, out.Reason)
	}
	for _, change := range []string{"foreign fragment", "foreign dependency", "wrong output", "longer durable prefix"} {
		t.Run(change, func(t *testing.T) {
			reviewPartnerHeld(t, reviewPartnerLast(t, h, change), s)
		})
	}
	// B's final selection exists, but A only published the prior C slot.
	f := *h.Frontiers
	f.Published = h.Frames[len(h.Frames)-2].Record.Payload.(record.SlotSelection).Predecessor
	h.Frontiers = &f
	reviewPartnerHeld(t, h, s)
}

func TestReviewPartnerHistoryOrder(t *testing.T) {
	h, s, b := partnerHistory(t)
	h.Partner = slices.Clone(b)
	for i := range h.Partner {
		h.Partner[i].Record = record.NormalRecord{}
	}
	if out := h.Reconcile(s); out.Hold != recovery.Running {
		t.Fatalf("used caller's parsed records: %v %q", out.Hold, out.Reason)
	}
	for i := range 3 {
		h.Partner[i], h.Partner[i+3] = h.Partner[i+3], h.Partner[i]
	}
	reviewPartnerHeld(t, h, s)
	h.Partner = b
	other := s
	other.Reports = append(slices.Clone(s.Reports), s.Reports[0])
	reviewPartnerHeld(t, h, other)
	// B's word about its own disk says nothing about C's: since 2026-12-30 A keeps both, and
	// C came back beside a B that writes only if it does not count here. C's own word does.
	h.Assertions = []segment.DurableAssertion{{Stream: b[0].Ref.Stream, Through: 1}}
	if out := h.Reconcile(s); out.Hold != recovery.Running {
		t.Fatalf("B's word keeps C out: %v %q", out.Hold, out.Reason)
	}
	r := s.Reports[0]
	h.Assertions = append(h.Assertions, segment.DurableAssertion{Stream: r.Stream, Through: r.Payload.VerifiedThrough})
	if out := h.Reconcile(s); out.Hold != recovery.Running {
		t.Fatalf("C has what it said: %v %q", out.Hold, out.Reason)
	}
	h.Assertions[1].Through++
	reviewPartnerHeld(t, h, s)
}

func TestReviewPartnerHistoryScope(t *testing.T) {
	c := newClientWorld(t, 9681, 5*time.Second)
	scan := func(i int) []recovery.Frame {
		n := c.nodes[i]
		stream := originStream(c.authority, n.launch.Node, n.r.roles.cfg.Journal)
		s, err := recovery.ScanStream(t.Context(), c.disks[i], stream, segment.OriginLimits{})
		if err != nil {
			t.Fatal(err)
		}
		return s.Frames
	}
	h := recovery.SerialHistory{Authority: c.authority, Origin: c.nodes[roleC].launch, Continuous: true}
	check := func(hasB bool) {
		t.Helper()
		c.net.settle()
		h.Frames = scan(roleA)
		h.Stream = h.Frames[0].Ref.Stream
		c.machine(func(cl *closure) {
			h.Frontiers = &recovery.SerialFrontiers{Next: cl.serial.Next(), Issued: uint64(len(cl.view.Claims())), Published: cl.view.Frontiers().Visible}
		})
		s := clientSerialSubmission(t, c)
		h.Partner = nil
		if !hasB {
			if out := h.Reconcile(s); out.Hold != recovery.Running {
				t.Fatalf("C alone: %v %q", out.Hold, out.Reason)
			}
			h.Partner = []recovery.Frame{}
			reviewPartnerHeld(t, h, s)
			return
		}
		reviewPartnerHeld(t, h, s)
		h.Partner = scan(roleB)
		out := h.Reconcile(s)
		if out.Hold != recovery.Running || out.Seal.IssuedThrough != 4 || len(out.Seal.Grants) != 2 || len(out.Seal.Retained) != 6 {
			t.Fatalf("C around two B slots: %v %q", out.Hold, out.Reason)
		}
	}
	c.writes(roleC, "lead")
	check(false)
	c.writes(roleB, "middle-one")
	c.writes(roleB, "middle-two")
	c.writes(roleC, "last")
	check(true)
}
