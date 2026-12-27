//go:build linux

package daemoncli

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Check an internal submission on the owner origin itself. A's readiness
// observation alone would not detect a missed Away on B's disconnect.
func reviewAbsentOwner(t *testing.T, e *evidenceCluster, b record.ControlHeader, intent record.Intent, id byte) {
	t.Helper()
	r := e.serves[0].node.Replication()
	pin, known := r.Authorizer().Expected(b.Sender.Node)
	if !known || pin != b.Sender || r.Ready() != nil || !errors.Is(r.OwnerOriginReady(), normalnode.ErrNotReady) ||
		r.SessionReady(b.Session) || !errors.Is(r.Admit(b), normalnode.ErrNotReady) {
		t.Fatalf("unexpected owner gate or B binding: %+v", pin)
	}
	o, err := r.Origin()
	if err != nil {
		t.Fatal(err)
	}
	stream, op := e.streamOf(0), uuidN(id)
	session := fsapi.SessionID{Principal: fsapi.Principal{Realm: uuidN(216), Subject: "owner"}, Anchor: stream.Volume, Nonce: op}
	doc := record.InternalRequest{Version: 1, NamespaceVolume: stream.Volume, View: e.serves[0].roles.PermissionView,
		ID: record.RequestID{Session: session, Number: 1}, Intent: intent}
	q := record.Request{Operation: op, Origin: stream, Document: record.RequestDocument{Class: 2, Internal: &doc}}
	_, err = o.Submit(t.Context(), q)
	if _, admitted := o.Status(op); admitted || !errors.Is(err, origin.ErrBlocked) || !errors.Is(err, origin.ErrAway) {
		t.Fatalf("A's origin after B left: admitted %v, error %v", admitted, err)
	}
}

// Stop B before even the first publication on C. Only C's pin can
// change at the restart. Both ends must still name the same authority.
func TestReviewOrderedAbsentOwnerGate(t *testing.T) {
	s, m, o, a := coordinatedMembers(t, true)
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: s, auth: a}, patience: 20 * time.Second}
	r := s.serves[0].node.Replication()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	b := record.ControlHeader{Authority: h, Closure: a.Closure, Sender: a.OwnerPartner, Receiver: a.Sequencer}
	s.await("B admitted on A", func() bool {
		session, up := r.SessionWith(b.Sender.Node)
		b.Session = session
		return up && r.OwnerOriginReady() == nil && r.Admit(b) == nil && r.OriginGate() == nil
	})
	s.stopOne(1)
	s.await("owner origin gated after B left", func() bool { return errors.Is(r.OriginGate(), origin.ErrAway) })
	base, _, err := s.serves[0].roles.Committed.(normalnode.EmptyBaseline).BaselineFor(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	file := fsapi.ObjectID{Home: base.Image.Root.Home, Allocation: uuidN(225)}
	create := record.Intent{Kind: 1, Arguments: record.Create{Parent: base.Image.Root, Name: "remote", Object: file, Exclusive: true, RequestedMode: 0600}}
	write := func(data string) record.Intent {
		return record.Intent{Kind: 8, Arguments: record.Write{Object: file, Data: []byte(data)}}
	}
	reviewAbsentOwner(t, e, b, create, 220)
	orderedMutation(t, e, create)
	orderedMutation(t, e, write("from C"))
	_, o, _, stream := stopOrderedOrigin(t, e, m, o)
	reviewAbsentOwner(t, e, b, write("from A"), 221)
	o.orderedPublished = true
	s.startOne(2, o)
	reviewAbsentRejoin(t, e, o, stream, h)
	reviewAbsentOwner(t, e, b, write("from A"), 222)
	orderedMutation(t, e, write("next C"))
	cut := orderedWriteCut(t, e, o, e.streamOf(2), 3, 3)
	orderedReadBytes(t, e, file, cut, []byte("next C"))
	reviewAbsentOwner(t, e, b, write("from A"), 223)
}

func reviewAbsentRejoin(t *testing.T, e *evidenceCluster, o serveOptions, stream record.OriginStream, h record.Hash) {
	t.Helper()
	a, c := e.serves[0], e.serves[2]
	e.await("C under original A", func() bool { return c.node.Replication().Ready() == nil })
	for _, srv := range []*replicationServe{a, c} {
		closure, digest, ok := srv.node.Replication().InstalledAuthority()
		if !ok || digest != h || closure != e.auth.Closure || srv.node.Client() != nil {
			t.Fatal("authority changed or a client was exposed")
		}
	}
	local, err := recovery.ScanStream(t.Context(), c.journal, stream, o.journals)
	if err != nil || len(local.Frames) != 7 || stream == e.streamOf(2) {
		t.Fatalf("old C stream: %d frames, %v", len(local.Frames), err)
	}
	id := c.node.Identity()
	pin, known := a.node.Replication().Authorizer().Expected(stream.Origin)
	report, ok := local.Frames[6].Record.Payload.(record.LifetimeReport)
	if !ok || !known || pin != (record.Launch{Node: id.Node, Incarnation: id.Incarnation}) || report.Successor != pin ||
		report.Old == pin || report.Old != local.Frames[5].Ref.Creator || report.Authority != h ||
		report.Last == nil || *report.Last != local.Frames[5].Ref || report.VerifiedThrough != 6 {
		t.Fatalf("C report or successor pin: %+v %+v", report, pin)
	}
	own, err := recovery.ScanStream(t.Context(), a.journal, e.streamOf(0), o.journals)
	if err != nil || len(own.Frames) == 0 {
		t.Fatalf("A stream: %v", err)
	}
	seal, ok := own.Frames[len(own.Frames)-1].Record.Payload.(record.LifetimeSeal)
	if !ok || seal.Authority != h || seal.Old != report.Old || seal.Successor != pin || seal.Attempt != report.Attempt ||
		len(seal.Reports) != 1 || seal.Reports[0] != local.Frames[6].Ref || seal.IssuedThrough != 2 || seal.State != 2 {
		t.Fatalf("A seal: %+v", seal)
	}
}
