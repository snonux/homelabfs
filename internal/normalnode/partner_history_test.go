package normalnode

import (
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Use ordinary client writes with both origins. A's first and final
// selections belong to B. The successor and exclusion are fixtures.
func partnerHistory(t *testing.T) (recovery.SerialHistory, recovery.Submission, []recovery.Frame) {
	t.Helper()
	c := newClientWorld(t, 9674, 5*time.Second)
	c.writes(roleB, "b-one")
	c.writes(roleC, "c-one")
	c.writes(roleB, "b-two")
	c.writes(roleC, "c-two")
	c.writes(roleB, "b-three")
	c.net.settle()
	scan := func(i int) recovery.Scan {
		n := c.nodes[i]
		stream := originStream(c.authority, n.launch.Node, n.r.roles.cfg.Journal)
		s, err := recovery.ScanStream(t.Context(), c.disks[i], stream, segment.OriginLimits{})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := scan(roleA), scan(roleB)
	h := recovery.SerialHistory{Authority: c.authority, Stream: a.Stream, Origin: c.nodes[roleC].launch, Continuous: true, Frames: a.Frames}
	c.machine(func(cl *closure) {
		h.Frontiers = &recovery.SerialFrontiers{Next: cl.serial.Next(), Issued: uint64(len(cl.view.Claims())), Published: cl.view.Frontiers().Visible}
	})
	if h.Frontiers.Issued != 5 || len(b.Frames) != 9 {
		t.Fatal("wanted five publications with three from B")
	}
	return h, clientSerialSubmission(t, c), b.Frames
}

func TestSerialPartnerHistory(t *testing.T) {
	h, s, partner := partnerHistory(t)
	if h.Reconcile(s).Hold == recovery.Running {
		t.Fatal("accepted interleaving without B")
	}
	h.Partner = partner
	out := h.Reconcile(s)
	p := out.Seal
	if out.Hold != recovery.Running || p.IssuedThrough != 5 || len(out.Verdicts) != 2 || len(p.Grants) != 2 || len(p.Retained) != 6 || len(out.Resend)+len(p.Unresolved) != 0 {
		t.Fatalf("C seal from both streams: %v %q grants %d retained %d", out.Hold, out.Reason, len(p.Grants), len(p.Retained))
	}
	for _, f := range h.Frames {
		switch x := f.Record.Payload.(type) {
		case record.NormalGrant:
			if old := x.OriginLaunch == s.Old; slices.Contains(p.Grants, f.Ref) != old || old && out.Verdicts[f.Ref].Treatment != recovery.TreatKeep {
				t.Fatal("wrong grant in C's seal")
			}
		case record.MemoryAcceptance:
			if slices.Contains(p.Retained, f.Ref) != (x.Origin.Origin == s.Old.Node) {
				t.Fatal("wrong acceptance in C's seal")
			}
		}
	}
	if _, _, err := recovery.SealFrame(p, h.Stream, h.Frontiers.Next, h.Authority.Sequencer, record.Time{}); err != nil {
		t.Fatal(err)
	}
}

func TestSerialPartnerHistoryRequiresAllEvidence(t *testing.T) {
	h, s, partner := partnerHistory(t)
	h.Partner = partner
	if got := h.Reconcile(s); got.Hold != recovery.Running {
		t.Fatalf("fixture %v: %s", got.Hold, got.Reason)
	}
	refuse := func(h recovery.SerialHistory) {
		t.Helper()
		got := h.Reconcile(s)
		if got.Hold == recovery.Running || got.Seal.State != 0 || len(got.Verdicts) != 0 {
			t.Fatal("partial partner proof")
		}
	}
	for i := range partner {
		bad := h
		bad.Partner = slices.Delete(slices.Clone(partner), i, i+1)
		refuse(bad)
		bad.Partner = slices.Clone(partner)
		bad.Partner[i].Raw = slices.Clone(partner[i].Raw)
		bad.Partner[i].Raw[1] ^= 1
		refuse(bad)
		bad.Partner = slices.Clone(partner)
		bad.Partner[i].Ref.Creator.Incarnation[0] ^= 1
		refuse(bad)
	}
	h.Partner = append(slices.Clone(partner), partner[:3]...)
	refuse(h)
	h.Partner = make([]recovery.Frame, 4096)
	refuse(h)
	h.Partner = partner
	h.Frontiers.Published = nil
	refuse(h)
}
