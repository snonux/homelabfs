package normalnode

import (
	"bytes"
	"errors"
	"path"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// Use the simulator's shared rolling journals and rights. No client calls.
// The ordinary A-C session drains before the successor's restart hello.
func reviewInstallInput(t *testing.T) (RestartSessions, *closure, recovery.Submission) {
	t.Helper()
	wrap := func(rc *RoleConfig) {
		j := rc.Journals.(SegmentJournals)
		j.Backend = &reviewSealDisk{Backend: j.Backend}
		rc.Journals = j
	}
	c := newClientWorldLimited(t, 9972, ClientOptions{ReadTimeout: time.Second}, simLimits, wrap, rolls, withRights)
	if _, err := c.nodes[roleC].r.Origin(); err != nil {
		t.Fatal(err)
	}
	cl := c.closureOfA()
	stopAll(t, c.nodes[roleC].r, fence.OriginChoice)
	for _, i := range []int{roleA, roleC} {
		c.nodes[i].r.CloseSession(c.ac)
	}
	c.net.settle()
	sub := clientSerialSubmission(t, c)
	next := c.nodes[roleC].identity()
	next.Incarnation = sub.Successor.Incarnation
	s := RestartSessions{Node: &Node{repl: c.nodes[roleA].r, promises: new(promise.Store)}}
	desc, err := s.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Negotiate(next, id(198), desc); err != nil {
		t.Fatal(err)
	}
	return s, cl, sub
}

func reviewInstallLatched(t *testing.T, s RestartSessions, want record.Launch) {
	t.Helper()
	r := s.Node.repl
	if got, ok := r.auth.Expected(want.Node); !ok || got != want || !r.excluding(want.Node) {
		t.Fatalf("expected %v, got %v, latched %v", want, got, r.excluding(want.Node))
	}
}

func reviewInstallSealed(t *testing.T) (*RestartSeal, *closure, recovery.Submission) {
	t.Helper()
	s, cl, sub := reviewInstallInput(t)
	ticket, err := s.SealReplica(t.Context(), sub.Successor, sub.Old.Incarnation, sub.Attestation, sub.Reports[0].Raw)
	if err != nil {
		t.Fatal(err)
	}
	if cl.serial.Next() != 2 || ticket.report != sub.Reports[0].Ref {
		t.Fatal("first seal did not bind the proposed report")
	}
	reviewInstallLatched(t, s, sub.Old)
	return ticket, cl, sub
}

func TestReviewRestartInstallGate(t *testing.T) {
	s, cl, sub := reviewInstallInput(t)
	stopAll(t, s.Node.repl, fence.SequencerGate)
	ticket, err := s.SealReplica(t.Context(), sub.Successor, sub.Old.Incarnation, sub.Attestation, sub.Reports[0].Raw)
	if !errors.Is(err, ErrGateStopped) || ticket != nil || cl.serial.Next() != 1 {
		t.Fatalf("stopped before seal, next %d, err %v", cl.serial.Next(), err)
	}
	reviewInstallLatched(t, s, sub.Old)
}

func TestReviewRestartInstallGateAfterSeal(t *testing.T) {
	ticket, cl, sub := reviewInstallSealed(t)
	stopAll(t, ticket.sessions.Node.repl, fence.SequencerGate)
	if err := ticket.Activate(t.Context(), ticket.report.SHA256); !errors.Is(err, ErrGateStopped) || cl.serial.Next() != 2 {
		t.Fatalf("stopped between seal and installation, next %d, err %v", cl.serial.Next(), err)
	}
	reviewInstallLatched(t, ticket.sessions, sub.Old)
}

func TestReviewRestartInstallReadback(t *testing.T) {
	ticket, cl, sub := reviewInstallSealed(t)
	j := cl.source.source.(*SharedJournal)
	d := ticket.sessions.Node.repl.roles.cfg.Journals.(*SharedJournals).backend.(*reviewSealDisk)
	f := &reviewSealFault{j: j, read: true, path: path.Join(segment.OriginDirectory(j.Stream()), segment.FrameName(1))}
	d.armed.Store(f)
	err := ticket.Activate(t.Context(), ticket.report.SHA256)
	d.armed.Store(nil)
	if !f.hit.Load() || f.unlocked.Load() || err == nil || cl.serial.Next() != 2 {
		t.Fatalf("read failed %v, unlocked %v, err %v", f.hit.Load(), f.unlocked.Load(), err)
	}
	reviewInstallLatched(t, ticket.sessions, sub.Old)
}

func TestReviewRestartInstallChangedPin(t *testing.T) {
	ticket, _, sub := reviewInstallSealed(t)
	other := record.Launch{Node: sub.Old.Node, Incarnation: id(193)}
	if err := ticket.sessions.Node.repl.ExpectIncarnation(other); err != nil {
		t.Fatal(err)
	}
	if err := ticket.Activate(t.Context(), ticket.report.SHA256); err == nil {
		t.Fatal("installed over a changed expectation")
	}
	reviewInstallLatched(t, ticket.sessions, other)
}

func TestReviewRestartInstallExactReceipt(t *testing.T) {
	ticket, cl, sub := reviewInstallSealed(t)
	wrong := ticket.report.SHA256
	wrong[0] ^= 1
	if err := ticket.Activate(t.Context(), wrong); err == nil {
		t.Fatal("acknowledged different report")
	}
	reviewInstallLatched(t, ticket.sessions, sub.Old)
	again, err := ticket.sessions.SealReplica(t.Context(), sub.Successor, sub.Old.Incarnation, sub.Attestation, sub.Reports[0].Raw)
	if err == nil || again != nil || cl.serial.Next() != 2 {
		t.Fatal("a second session could issue a ticket from this seal")
	}

	// Simulate failure after updating the authorizer, before transport.
	// Ordinary sessions must stay blocked even with the new expectation.
	raw := ticket.Bytes()
	f, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	raw[0] ^= 1
	if bytes.Equal(raw, ticket.Bytes()) {
		t.Fatal("ticket exposed its seal")
	}
	if err := ticket.install(t.Context(), cl, f.Payload.(record.LifetimeSeal)); err != nil {
		t.Fatal(err)
	}
	reviewInstallLatched(t, ticket.sessions, sub.Successor)
}
