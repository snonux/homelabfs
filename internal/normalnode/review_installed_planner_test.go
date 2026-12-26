package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func reviewInstalledRequest(t *testing.T) (*roleBus, record.NormalControl) {
	t.Helper()
	w, b := newRoleWorldWith(t, 99107, func(_ int, cfg *RoleConfig) {
		cfg.ExactRequests = true
	})
	w.install()
	b.connectAll()
	q, p := b.claim(roleC, "target")
	q.Document.Internal.Intent = record.Intent{Kind: intentSymlink, Arguments: record.Symlink{
		Parent: p.Command.Parent, Name: p.Command.Name, Object: p.Allocation, Text: []byte("value"),
	}}
	m := record.NormalControl{Header: b.header(roleC, roleA), Payload: q}
	plan, err := w.nodes[roleA].r.planSnapshotRequest(t.Context(), m)
	if err != nil || plan.Command.Operation != fsapi.SymlinkOp || plan.Command.Mount != q.Origin.Volume ||
		plan.Command.Parent != p.Command.Parent || plan.Allocation != p.Allocation || string(plan.Command.Data) != "value" {
		t.Fatal("expected installed planning for a ready origin", plan, err)
	}
	return b, m
}

func TestReviewInstalledPlannerStaleOrigin(t *testing.T) {
	b, m := reviewInstalledRequest(t)
	a := b.w.nodes[roleA].r
	next := m.Header.Sender
	next.Incarnation = id(123)
	if err := a.ExpectIncarnation(next); err != nil {
		t.Fatal(err)
	}
	if a.auth.Permitted(m.Header.Sender) != 0 {
		t.Fatal("previous launch still expected")
	}
	if _, err := a.planSnapshotRequest(t.Context(), m); err == nil {
		t.Fatal("superseded sender retained its authority to plan")
	}
	if err := a.ExpectIncarnation(m.Header.Sender); err != nil {
		t.Fatal(err)
	}
	if a.auth.Permitted(m.Header.Sender) == 0 || !a.SessionReady(m.Header.Session) || a.auth.Ready(m.Header.Session) {
		t.Fatal("need a restored pin with a superseded binding still in the session table")
	}
	if _, err := a.planSnapshotRequest(t.Context(), m); !errors.Is(err, ErrNotReady) {
		t.Fatal("restoring the pin revived stale planning", err)
	}
}

func TestReviewInstalledPlannerDropAfterDecode(t *testing.T) {
	b, m := reviewInstalledRequest(t)
	a := b.w.nodes[roleA].r
	plan, err := a.planSnapshotRequest(t.Context(), m)
	if err != nil {
		t.Fatal(err)
	}
	cl, err := a.roles.closureFor(m.Header.Authority)
	if err != nil {
		t.Fatal(err)
	}
	before := cl.serial.Next()
	a.auth.Drop(m.Header.Session)
	if _, err := a.Request(t.Context(), m, plan); !errors.Is(err, ErrNotReady) || cl.serial.Next() != before {
		t.Fatalf("dropped session reached enqueue, next %d was %d, error %v", cl.serial.Next(), before, err)
	}
}

func TestReviewInstalledPlannerSession(t *testing.T) {
	b, m := reviewInstalledRequest(t)
	a := b.w.nodes[roleA].r
	for name, edit := range map[string]func(*record.ControlHeader){
		"closure":             func(h *record.ControlHeader) { h.Closure = id(210) },
		"authority":           func(h *record.ControlHeader) { h.Authority[0] ^= 1 },
		"other bound session": func(h *record.ControlHeader) { h.Session = b.header(roleB, roleA).Session },
		"sender":              func(h *record.ControlHeader) { h.Sender.Incarnation = id(211) },
		"receiver":            func(h *record.ControlHeader) { h.Receiver.Incarnation = id(212) },
	} {
		bad := m
		edit(&bad.Header)
		if _, err := a.planSnapshotRequest(t.Context(), bad); err == nil {
			t.Error(name)
		}
	}
	a.CloseSession(m.Header.Session)
	if _, err := a.planSnapshotRequest(t.Context(), m); err == nil {
		t.Fatal("planned after disconnect")
	}
}

func TestReviewInstalledPlannerRoleAndStream(t *testing.T) {
	b, m := reviewInstalledRequest(t)
	a := b.w.nodes[roleA].r
	for name, edit := range map[string]func(*record.OriginStream){
		"cluster":       func(s *record.OriginStream) { s.Cluster = id(213) },
		"epoch":         func(s *record.OriginStream) { s.Epoch++ },
		"configuration": func(s *record.OriginStream) { s.Configuration = id(214) },
		"generation":    func(s *record.OriginStream) { s.Generation = id(215) },
		"journal":       func(s *record.OriginStream) { s.Journal = record.UUID{} },
		"origin":        func(s *record.OriginStream) { s.Origin = b.w.nodes[roleB].launch.Node },
	} {
		q := m.Payload.(record.Request)
		edit(&q.Origin)
		if _, err := a.planSnapshotRequest(t.Context(), record.NormalControl{Header: m.Header, Payload: q}); err == nil {
			t.Error(name)
		}
	}
	// A and B have a READY session in the reverse direction, but B
	// cannot use it to plan A's request under A's installed authority.
	q := m.Payload.(record.Request)
	m.Header = b.header(roleA, roleB)
	q.Origin = originStream(b.w.authority, m.Header.Sender.Node, a.roles.cfg.Journal)
	m.Payload = q
	partner := b.w.nodes[roleB].r
	if err := partner.Admit(m.Header); err != nil {
		t.Fatal(err)
	}
	if _, err := partner.planSnapshotRequest(t.Context(), m); err == nil {
		t.Fatal("partner planned a request")
	}
}

func TestReviewInstalledPlannerPrivateAttributes(t *testing.T) {
	b, m := reviewInstalledRequest(t)
	a := b.w.nodes[roleA].r
	q := m.Payload.(record.Request)
	mode, uid, gid := uint16(0640), uint32(12), uint32(13)
	q.Credentials.Groups = []uint32{20, 21}
	doc := q.Document.Internal
	doc.Intent = record.Intent{Kind: intentSetattr, Arguments: record.Setattr{
		Object: doc.Intent.Arguments.(record.Symlink).Parent, Mask: maskMode | maskUID | maskGID,
		Mode: &mode, UID: &uid, GID: &gid,
	}}
	m.Payload = q
	p, err := a.planSnapshotRequest(t.Context(), m)
	if err != nil {
		t.Fatal(err)
	}
	*p.Command.Attributes.Mode = 0700
	*p.Command.Attributes.UID = 30
	*p.Command.Attributes.GID = 31
	p.Cred.Groups[0] = 29
	if mode != 0640 || uid != 12 || gid != 13 || q.Credentials.Groups[0] != 20 {
		t.Fatal("planning changed the original request")
	}
	doc.View = id(217)
	if _, err := a.planSnapshotRequest(t.Context(), m); err == nil {
		t.Fatal("accepted another permission view")
	}
	doc.View = b.w.view
	q.Document.Class = 1
	q.Document.Internal = nil
	q.Document.Original = new(record.OriginalRequest)
	m.Payload = q
	if _, err := a.planSnapshotRequest(t.Context(), m); err == nil {
		t.Fatal("class 1 request accepted")
	}
}

func TestReviewInstalledPlannerOptIn(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		w := newSimWorld(t, 99108)
		n := &Node{repl: w.nodes[roleA].r}
		observed := false
		c := ReplicationConfig{PlanSnapshotRequests: enabled, SnapshotGate: true, Roles: &RoleConfig{ExactRequests: true},
			Carrier:  &CarrierOptions{Observe: func(record.NormalControl) { observed = true }},
			Promises: &PromiseOptions{}, Checkpoints: &CheckpointOptions{FromCatchUp: true}}
		configured, err := n.startCarrier(c)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.carrier.Close() })
		if (n.carrier.planner != nil) != enabled || n.client != nil || c.Carrier.Planner != nil || configured.Roles.Carrier != n.carrier {
			t.Fatalf("unexpected carrier with option %v", enabled)
		}
		n.carrier.observe(record.NormalControl{})
		if !observed {
			t.Fatal("existing observer lost")
		}
	}
}
