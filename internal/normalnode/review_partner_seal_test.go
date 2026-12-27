package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// B publishes twice after C's last choice. Read B's own disk independently
// of the retained bytes on A.
func reviewPartnerDisk(t *testing.T, c *clientWorld) []recovery.Frame {
	t.Helper()
	c.writes(roleB, "partner-one")
	c.writes(roleB, "partner-two")
	c.net.settle()
	b := c.nodes[roleB]
	stream := originStream(c.authority, b.launch.Node, b.r.roles.cfg.Journal)
	scan, err := recovery.ScanStream(t.Context(), c.disks[roleB], stream, segment.OriginLimits{Instance: trimLimits.Instance})
	if err != nil || len(scan.Frames) != 6 {
		t.Fatalf("B frames %d: %v", len(scan.Frames), err)
	}
	return scan.Frames
}

func reviewPartnerRetain(t *testing.T, a *closure, f recovery.Frame) {
	t.Helper()
	if err := a.frames.Retain(f.Ref, f.Raw); err != nil {
		t.Fatal(err)
	}
}

// The first result has another result after it. Replacing it leaves
// both the last covered frame and the visible cut unchanged.
func reviewPartnerChanged(t *testing.T, f recovery.Frame) recovery.Frame {
	t.Helper()
	raw := reviewPublishedRetimed(t, f.Raw)
	ref, err := record.NormalReference(raw)
	if err != nil || ref == f.Ref || ref.Kind != record.NormalResultKind {
		t.Fatalf("wanted a second valid result at B's first result position: %v", err)
	}
	return recovery.Frame{Ref: ref, Raw: raw}
}

func TestReviewPartnerSealWholePrefix(t *testing.T) {
	c, a, x, s := firstSealInput(t, 9981)
	b := reviewPartnerDisk(t, c)
	report := s.Reports[0]
	refuse := func() { reviewPublishedRefusal(t, a, x, s.Attestation, report.Raw, nil) }
	for _, f := range b {
		a.frames.Forget(f.Ref)
		refuse()
		reviewPartnerRetain(t, a, f)
	}
	other := reviewPartnerChanged(t, b[2])
	reviewPartnerRetain(t, a, other)
	refuse() // two frames at B's position three
	a.frames.Forget(b[2].Ref)
	refuse() // one contiguous prefix, different from A's acceptance
	a.frames.Forget(other.Ref)
	reviewPartnerRetain(t, a, b[2])
	reviewPublishedRefusal(t, a, x, s.Attestation, nil, nil)
	old := report.Payload.Choices[0]
	a.frames.Forget(old)
	refuse() // a complete B stream cannot substitute for a missing C choice
	reviewPartnerRetain(t, a, recovery.Frame{Ref: old, Raw: report.Frames[old]})

	out, err := a.firstPublishedSeal(t.Context(), x, s.Attestation, report.Raw, record.Time{})
	if err != nil || !out.Durable || out.Hold != recovery.Running {
		t.Fatalf("restored prefix: %v, %s", err, out.Reason)
	}
	frame, err := record.DecodeNormal(out.Seal)
	seal, ok := frame.Payload.(record.LifetimeSeal)
	if err != nil || !ok || seal.IssuedThrough != 4 || len(seal.Grants) != 2 || len(seal.Retained) != 6 ||
		len(seal.Reports) != 1 || seal.Reports[0] != report.Ref {
		t.Fatalf("C seal: %+v %v", seal, err)
	}
}

// Drop B's first result between the seal and installation. C must still
// append and read its report, but A must withhold the successor pin.
func reviewPartnerPending(t *testing.T, seed uint64) (*clientWorld, *publishedPeer, []recovery.Frame) {
	t.Helper()
	c, p, n := publishedAttempt(t, seed)
	b := reviewPartnerDisk(t, c)
	m := p.machine(t, n)
	for range 8 {
		st, err := m.Step(t.Context())
		if err != nil {
			t.Fatal(st, err)
		}
		if st.Phase == recovery.Installing {
			break
		}
	}
	if m.Status().Phase != recovery.Installing || p.a.firstReceipt == nil || p.readback != nil {
		t.Fatal("wanted the seal before C's readback", m.Status())
	}
	p.a.frames.Forget(b[2].Ref)
	st, err := m.Step(t.Context())
	if !errors.Is(err, ErrNotReady) || p.installed || p.readback == nil || st.Phase != recovery.Installing || st.Readiness().ServingReady {
		t.Fatalf("installation after losing B evidence: %+v, %v", st, err)
	}
	reviewPublishedHeld(t, c.nodes[roleA].r, p, p.proof.old)
	return c, p, b
}

func TestReviewPartnerSealInstallCoverage(t *testing.T) {
	c, p, b := reviewPartnerPending(t, 9982)
	r := c.nodes[roleA].r
	install := func() error { return p.ticket.installPublished(t.Context(), p.proof, p.readback) }
	check := func(next bool) {
		t.Helper()
		var sources []record.SourceCoverage
		c.machine(func(cl *closure) { sources = cl.machine.Coverage() })
		if len(sources) != 2 {
			t.Fatalf("coverage %+v", sources)
		}
		for _, s := range sources {
			switch {
			case s.Stream == b[5].Ref.Stream:
				if s.Holder != c.authority.OwnerPartner || s.Last != b[5].Ref || s.Through != 6 || len(s.Dependencies) != 0 {
					t.Fatalf("B coverage changed: %+v", s)
				}
			case s.Stream != p.stream:
				t.Fatal("foreign coverage")
			case next:
				if s.Holder != p.proof.successor || s.Last != p.ticket.report || s.Through != 7 || len(s.Dependencies) != 0 {
					t.Fatalf("wrong successor coverage: %+v", s)
				}
			case s.Holder != p.proof.old || s.Through != 6:
				t.Fatalf("C coverage advanced before installation: %+v", s)
			}
		}
	}
	check(false)
	other := reviewPartnerChanged(t, b[2])
	reviewPartnerRetain(t, p.a, other)
	if err := install(); err == nil {
		t.Fatal("changed partner result accepted")
	}
	reviewPublishedHeld(t, r, p, p.proof.old)
	check(false)
	p.a.frames.Forget(other.Ref)
	reviewPartnerRetain(t, p.a, b[2])
	if err := install(); err != nil {
		t.Fatal(err)
	}
	reviewPublishedHeld(t, r, p, p.proof.successor)
	check(true)
}

func TestReviewPartnerSealLaterPublication(t *testing.T) {
	c, p, b := reviewPartnerPending(t, 9983)
	reviewPartnerRetain(t, p.a, b[2])
	tip := *p.a.firstReceipt
	c.writes(roleB, "later")
	c.net.settle()
	if p.a.serial.Next() <= tip.Sequence+1 || c.published() != 5 {
		t.Fatal("wanted a later B publication on A")
	}
	if err := p.ticket.installPublished(t.Context(), p.proof, p.readback); err == nil {
		t.Fatal("installed a seal below the current tip")
	}
	reviewPublishedHeld(t, c.nodes[roleA].r, p, p.proof.old)
}
