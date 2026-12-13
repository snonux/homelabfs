package admit

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// E03, admission half (Emergency.md "E03: named admission and every exit
// edge"): the named peer stays recovery-only through a grant restart, lost
// replies and a crash at each grant and revoke step. The exit half is EM16.

// TestE03AdmitGrantFromPlan: the admit plan becomes exactly one
// recovery-only grant on the registry, bound to the plan.
func TestE03AdmitGrantFromPlan(t *testing.T) {
	w := newWorld(t)
	_, before := w.current()
	pb, ab := w.plan(planSpec{transition: 0x08, action: em.ActionAdmit, peer: &peerNew})
	a, err := w.ctl.Admit(t.Context(), pb, ab)
	if err != nil {
		t.Fatal(err)
	}
	g := a.Grant
	_, p2 := pin(2)
	_, p3 := pin(3)
	switch {
	case g.Role != em.GrantRecoveryOnly || g.Capabilities != em.CapRecoveryReceive|em.CapRecoveryReport:
		t.Fatalf("grant role %d capabilities %#x", g.Role, g.Capabilities)
	case g.Launch != peerNew || g.Source != id(nodeA) || g.Generation != id(0x23):
		t.Fatalf("grant launch %+v source %x", g.Launch, g.Source)
	case g.Predecessor != before || g.Plan != mustRef(t, pb) || g.Approval != mustRef(t, ab):
		t.Fatal("grant not bound to predecessor, plan and approval")
	case len(g.Scope.Closures) != 1 || g.Scope.Closures[0].Closure != id(0x99) || len(g.Scope.Unavailable) != 0:
		t.Fatalf("grant scope %+v", g.Scope)
	case len(g.TransferPins) != 2 || g.TransferPins[0] != p2 || g.TransferPins[1] != p3:
		t.Fatalf("grant pins %+v", g.TransferPins)
	case g.SessionRevision != 1 || g.Grant.IsZero() || g.Staging.IsZero() || g.Grant == g.Staging:
		t.Fatalf("grant session %d ids %x %x", g.SessionRevision, g.Grant, g.Staging)
	}
	c, ref := w.current()
	if ref != a.Control || len(c.Grants) != 1 || c.Grants[0] != a.Ref || c.Phase != em.PhaseEmergencyActive {
		t.Fatalf("control grants %v phase %d", c.Grants, c.Phase)
	}
	held, err := w.pins.Held(t.Context(), g.Grant)
	if err != nil || len(held) != 2 {
		t.Fatalf("held pins %v %v", held, err)
	}
	// The gate now pairs the survivor with exactly the granted incarnation
	// and keeps the other member barred.
	if got := w.closer.pinned(nodeB); got != fsapi.UUID(peerNew.Incarnation) {
		t.Fatalf("peer pinned to %x", got)
	}
	if got := w.closer.pinned(nodeC); got != gate.BarredIncarnation {
		t.Fatalf("barred member pinned to %x", got)
	}
}

// TestE03AdmitRefusals: every refused admit leaves the registry unchanged.
func TestE03AdmitRefusals(t *testing.T) {
	cases := []struct {
		name string
		spec planSpec
		prep func(*world)
		want error
	}{
		{"not an admit plan", planSpec{transition: 0x08, action: em.ActionRevoke, peer: &peerNew}, nil, ErrAction},
		{"no peer", planSpec{transition: 0x08, action: em.ActionAdmit}, nil, ErrPeer},
		{"old revoked launch", planSpec{transition: 0x08, action: em.ActionAdmit, peer: &oldPeer}, nil, ErrPeer},
		{"window closed", planSpec{transition: 0x08, action: em.ActionAdmit, peer: &peerNew},
			func(w *world) { w.now = em.Time{Seconds: 1700000600} }, ErrWindow},
		{"another generation", planSpec{transition: 0x08, action: em.ActionAdmit, peer: &peerNew, generation: 0x24}, nil, ErrPlan},
		{"scope differs", planSpec{transition: 0x08, action: em.ActionAdmit, peer: &peerNew, version: 2}, nil, ErrPlan},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			if tc.prep != nil {
				tc.prep(w)
			}
			_, before := w.current()
			pb, ab := w.plan(tc.spec)
			_, err := w.ctl.Admit(t.Context(), pb, ab)
			wantErr(t, err, tc.want)
			if _, after := w.current(); after != before {
				t.Fatal("refused admit changed the registry")
			}
		})
	}
}

// TestE03AdmitRefusalsAgainstState: an approval of another plan, a plan
// that no longer extends the current record, and a second peer.
func TestE03AdmitRefusalsAgainstState(t *testing.T) {
	t.Run("approval of another plan", func(t *testing.T) {
		w := newWorld(t)
		pb, _ := w.plan(planSpec{transition: 0x08, action: em.ActionAdmit, peer: &peerNew})
		_, ab := w.plan(planSpec{transition: 0x09, action: em.ActionAdmit, peer: &peerNew})
		_, err := w.ctl.Admit(t.Context(), pb, ab)
		wantErr(t, err, ErrApproval)
	})
	t.Run("stale predecessor", func(t *testing.T) {
		w := newWorld(t)
		pb, ab := w.plan(planSpec{transition: 0x08, action: em.ActionAdmit, peer: &peerNew})
		w.admit(0x09, peerNew)
		_, err := w.ctl.Admit(t.Context(), pb, ab)
		wantErr(t, err, ErrPredecessor)
	})
	t.Run("second peer while one is granted", func(t *testing.T) {
		w := newWorld(t)
		w.admit(0x08, peerNew)
		other := launch(nodeC, 0x68, 0x69)
		pb, ab := w.plan(planSpec{transition: 0x09, action: em.ActionAdmit, peer: &other})
		_, err := w.ctl.Admit(t.Context(), pb, ab)
		wantErr(t, err, ErrPeer)
	})
}

// TestE03AdmitCrashAtEachGrantStep crashes the admit after each step (pins
// held, registry publish part way, registry published, mirror written) and
// resumes with the same plan: the result is the identical grant, once.
func TestE03AdmitCrashAtEachGrantStep(t *testing.T) {
	ref := newWorld(t).admit(0x08, peerNew)
	steps := []struct {
		name  string
		crash func(*world)
		after func(*world)
	}{
		{"before pins", func(w *world) { w.pins.fail = errInjected }, nil},
		{"registry objects written, frontier not", func(w *world) { w.audit.FailPointerAfter(registry.FrontierName, 0) },
			func(w *world) { w.audit.FailPointerAfter("", 0); w.reopenRegistry() }},
		{"registry frontier written, CURRENT not", func(w *world) { w.host.FailPointerAfter(registry.CurrentName, 0) },
			func(w *world) { w.host.FailPointerAfter("", 0); w.reopenRegistry() }},
		{"registry published, mirror not", func(w *world) { w.coord.failNext(errInjected) }, nil},
		{"mirror written, sessions not installed", func(w *world) { w.sessions.fail = errInjected }, nil},
	}
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			w := newWorld(t)
			pb, ab := w.plan(planSpec{transition: 0x08, action: em.ActionAdmit, peer: &peerNew})
			s.crash(w)
			if _, err := w.ctl.Admit(t.Context(), pb, ab); err == nil {
				t.Fatal("crashed admit succeeded")
			}
			if s.after != nil {
				s.after(w)
			}
			// The survivor process restarts and repeats the same request.
			w.restartController()
			a, err := w.ctl.Admit(t.Context(), pb, ab)
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			c, _ := w.current()
			if a.Ref != ref.Ref || len(c.Grants) != 1 || c.Grants[0] != ref.Ref || c.Revision != 8 {
				t.Fatalf("resumed grant %x, want %x; grants %d revision %d", a.Ref.SHA256[:4], ref.Ref.SHA256[:4], len(c.Grants), c.Revision)
			}
			if got := w.closer.pinned(nodeB); got != fsapi.UUID(peerNew.Incarnation) {
				t.Fatalf("peer pinned to %x after resume", got)
			}
			if held, _ := w.pins.Held(t.Context(), a.Grant.Grant); len(held) != 2 {
				t.Fatalf("pins after resume: %v", held)
			}
		})
	}
}

// TestE03AdmitLostReply: the admit applied but its reply was lost. The
// repeated request returns the same admission and appends nothing, even
// after the approval window closed.
func TestE03AdmitLostReply(t *testing.T) {
	w := newWorld(t)
	pb, ab := w.plan(planSpec{transition: 0x08, action: em.ActionAdmit, peer: &peerNew})
	first, err := w.ctl.Admit(t.Context(), pb, ab)
	if err != nil {
		t.Fatal(err)
	}
	w.now = em.Time{Seconds: 1700009999}
	again, err := w.ctl.Admit(t.Context(), pb, ab)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := w.current()
	if again.Ref != first.Ref || again.Control != first.Control || len(c.Grants) != 1 || c.Revision != 8 {
		t.Fatalf("repeated admit: ref %v control %v grants %d", again.Ref == first.Ref, again.Control == first.Control, len(c.Grants))
	}
}

// TestE03AdmitGrantRestart: a restart of either side revalidates the exact
// grant and the current incarnation. The same launch continues; a changed
// incarnation is refused until a new admit grants it.
func TestE03AdmitGrantRestart(t *testing.T) {
	w := newWorld(t)
	a := w.admit(0x08, peerNew)
	// Survivor restart: a new process over the durable registry; the
	// simulated pin store starts empty.
	closes := w.closer.closes()
	w.pins.Pins = NewMemPins()
	w.reopenRegistry()
	g, err := w.ctl.Resume(t.Context())
	if err != nil || g == nil || g.Grant != a.Grant.Grant {
		t.Fatalf("resume: %+v %v", g, err)
	}
	if held, _ := w.pins.Held(t.Context(), a.Grant.Grant); len(held) != 2 {
		t.Fatalf("pins after survivor restart: %v", held)
	}
	if w.closer.closes() == closes {
		t.Fatal("resume did not reinstall the session policy")
	}
	// Reconnect of the granted launch revalidates.
	if _, err := w.ctl.Revalidate(t.Context(), a.Grant.Grant, peerNew); err != nil {
		t.Fatal(err)
	}
	// A restarted peer has a new incarnation: no handshake edit admits it.
	_, err = w.ctl.Revalidate(t.Context(), a.Grant.Grant, peerNewer)
	wantErr(t, err, ErrIncarnation)
	_, err = OpenPeer(peerConfig(peerNewer), w.peerEvidence(), a.Grant.Grant)
	wantErr(t, err, ErrIncarnation)
	_, err = w.ctl.Revalidate(t.Context(), id(0xee), peerNew)
	wantErr(t, err, ErrNoGrant)
	// The peer restarted in the same launch (a daemon reconnect) reopens.
	p, err := OpenPeer(peerConfig(peerNew), w.peerEvidence(), a.Grant.Grant)
	if err != nil || p.Serving() {
		t.Fatalf("reopen: %v", err)
	}
	// Reconciled authorization for the new incarnation: revoke, then admit.
	if _, err := w.revoke(0x09, peerNew); err != nil {
		t.Fatal(err)
	}
	b := w.admit(0x0a, peerNewer)
	if b.Grant.Grant == a.Grant.Grant || b.Grant.SessionRevision <= a.Grant.SessionRevision+1 {
		t.Fatalf("second grant %x session %d", b.Grant.Grant, b.Grant.SessionRevision)
	}
	if _, err := w.ctl.Revalidate(t.Context(), b.Grant.Grant, peerNewer); err != nil {
		t.Fatal(err)
	}
	_, err = w.ctl.Revalidate(t.Context(), a.Grant.Grant, peerNew)
	wantErr(t, err, ErrRevoked)
}

// TestE03AdmitRevokePersistsFirst crashes the revoke after each step. The
// revocation is durable before any session closes; sessions close on the
// retry; transfer pins stay held throughout.
func TestE03AdmitRevokePersistsFirst(t *testing.T) {
	steps := []struct {
		name      string
		crash     func(*world)
		after     func(*world)
		persisted bool
	}{
		{"registry objects written, frontier not", func(w *world) { w.audit.FailPointerAfter(registry.FrontierName, 0) },
			func(w *world) { w.audit.FailPointerAfter("", 0); w.reopenRegistry() }, false},
		{"registry frontier written, CURRENT not", func(w *world) { w.host.FailPointerAfter(registry.CurrentName, 0) },
			func(w *world) { w.host.FailPointerAfter("", 0); w.reopenRegistry() }, true},
		{"persisted, sessions not closed", func(w *world) { w.sessions.fail = errInjected }, nil, true},
		{"sessions closed, mirror not updated", func(w *world) { w.coord.failNext(errInjected) }, nil, true},
	}
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			w := newWorld(t)
			a := w.admit(0x08, peerNew)
			pb, ab := w.plan(planSpec{transition: 0x09, action: em.ActionRevoke, peer: &peerNew})
			req := RevokeRequest{Plan: pb, Approval: ab, Reason: em.RevokeAdministrator, Evidence: evidenceRef()}
			s.crash(w)
			if _, err := w.ctl.Revoke(t.Context(), req); err == nil {
				t.Fatal("crashed revoke succeeded")
			}
			if s.after != nil {
				s.after(w)
			}
			if c, _ := w.current(); (len(c.Revocations) == 1) != s.persisted {
				t.Fatalf("revocations after crash: %d", len(c.Revocations))
			}
			w.restartController()
			r, err := w.ctl.Revoke(t.Context(), req)
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			checkRevoked(t, w, a, r)
		})
	}
}

// checkRevoked: exactly one revocation of a's grant is published, the peer
// is barred and off the mirror, and its transfer pins are still held.
func checkRevoked(t *testing.T, w *world, a Admission, r Revoked) {
	t.Helper()
	c, _ := w.current()
	if len(c.Revocations) != 1 || c.Revocations[0] != r.Ref || len(c.Grants) != 1 || c.Revision != 9 {
		t.Fatalf("revocations %d grants %d revision %d", len(c.Revocations), len(c.Grants), c.Revision)
	}
	if r.Revocation.ExcludedLaunch != peerNew || r.Revocation.Grant != a.Ref || r.Revocation.SessionRevision != 2 {
		t.Fatalf("revocation %+v", r.Revocation)
	}
	if got := w.closer.pinned(nodeB); got != gate.BarredIncarnation {
		t.Fatalf("revoked peer pinned to %x", got)
	}
	if m, _ := w.coord.mirror(t.Context()); len(m.Recovery) != 0 {
		t.Fatalf("mirror still lists %v", m.Recovery)
	}
	if held, _ := w.pins.Held(t.Context(), a.Grant.Grant); len(held) != 2 {
		t.Fatalf("revocation released pins: %v", held)
	}
	_, err := w.ctl.Revalidate(t.Context(), a.Grant.Grant, peerNew)
	wantErr(t, err, ErrRevoked)
}

// TestE03AdmitRevocationKeepsPins: only an explicit reconciliation that
// covers every pin under the current record releases them. The package has
// no clock that could release a pin.
func TestE03AdmitRevocationKeepsPins(t *testing.T) {
	w := newWorld(t)
	a := w.admit(0x08, peerNew)
	if _, err := w.revoke(0x09, peerNew); err != nil {
		t.Fatal(err)
	}
	w.now = em.Time{Seconds: 1 << 40} // far past every deadline
	if _, err := w.ctl.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	if held, _ := w.pins.Held(t.Context(), a.Grant.Grant); len(held) != 2 {
		t.Fatalf("pins after deadline: %v", held)
	}
	_, cur := w.current()
	pins := a.Grant.TransferPins
	err := w.ctl.ReleasePins(t.Context(), Reconciled{Grant: a.Grant.Grant, Control: cur, Covered: pins[:1]})
	wantErr(t, err, ErrPinned)
	err = w.ctl.ReleasePins(t.Context(), Reconciled{Grant: a.Grant.Grant, Control: a.Control, Covered: pins})
	wantErr(t, err, ErrPinned)
	if held, _ := w.pins.Held(t.Context(), a.Grant.Grant); len(held) != 2 {
		t.Fatalf("refused release dropped pins: %v", held)
	}
	if err := w.ctl.ReleasePins(t.Context(), Reconciled{Grant: a.Grant.Grant, Control: cur, Covered: slices.Clone(pins)}); err != nil {
		t.Fatal(err)
	}
	if held, _ := w.pins.Held(t.Context(), a.Grant.Grant); len(held) != 0 {
		t.Fatalf("pins after reconciliation: %v", held)
	}
}

// TestE03AdmitRevokeRefusals: a revoke needs a current grant of exactly the
// named launch, and a repeated revoke with other evidence is a conflict.
func TestE03AdmitRevokeRefusals(t *testing.T) {
	w := newWorld(t)
	_, err := w.revoke(0x08, peerNew)
	wantErr(t, err, ErrNoGrant)
	w.admit(0x08, peerNew)
	_, err = w.revoke(0x09, peerNewer)
	wantErr(t, err, ErrNoGrant)
	pb, ab := w.plan(planSpec{transition: 0x09, action: em.ActionRevoke, peer: &peerNew})
	req := RevokeRequest{Plan: pb, Approval: ab, Reason: em.RevokeAdministrator, Evidence: evidenceRef()}
	bad := req
	bad.Evidence = em.ObjectRef{Kind: em.KindPlan, Length: 900, SHA256: hash(0xe8)}
	_, err = w.ctl.Revoke(t.Context(), bad)
	wantErr(t, err, ErrEvidence)
	if _, err := w.ctl.Revoke(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	other := req
	other.Evidence.SHA256 = hash(0xe9)
	_, err = w.ctl.Revoke(t.Context(), other)
	wantErr(t, err, ErrConflict)
	// A revoked launch is never granted again.
	pb, ab = w.plan(planSpec{transition: 0x0a, action: em.ActionAdmit, peer: &peerNew})
	_, err = w.ctl.Admit(t.Context(), pb, ab)
	wantErr(t, err, ErrPeer)
}
