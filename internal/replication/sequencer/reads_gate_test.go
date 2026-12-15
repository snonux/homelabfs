package sequencer_test

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// onSession moves a READ_REQUEST onto another transport session of O1.
func onSession(c record.NormalControl, session record.UUID) record.NormalControl {
	c.Header.Session = session
	return c
}

// laggingServer reads from lag's committed view but verifies AtLeast against
// ahead's published history: A has published a cut its read view has not
// reached yet. lag and ahead run the same deterministic commits.
func laggingServer(t *testing.T, lag, ahead *fixture) *sequencer.ReadServer {
	t.Helper()
	unix, err := fsservice.NewUnixPermissions(uid(41))
	if err != nil {
		t.Fatal(err)
	}
	s, err := sequencer.NewReadServer(sequencer.ReadConfig{Authority: lag.authority, View: lag.view, Observer: lag.planner, PermissionView: uid(41), Permissions: unix, History: ahead.net})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// behind sets up A whose read view is at first while A has already published
// second; it returns the server, first and second.
func behind(t *testing.T) (*sequencer.ReadServer, *fixture, record.SelectedRef, record.SelectedRef) {
	t.Helper()
	ahead, lag := newFixture(t), newFixture(t)
	second := ahead.published()
	lag.submit(launchO1, 1, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: "l", Data: []byte("target")})
	lag.step(sequencer.Granted)
	o := lag.origin(launchO1)
	o.complete(true)
	first := o.cut
	if first.Slot.Serial+1 != second.Slot.Serial {
		t.Fatalf("first %+v, second %+v", first, second)
	}
	return laggingServer(t, lag, ahead), lag, first, second
}

// A read behind a verified AtLeast is refused with no reply and gates only
// its own session: a later read on that session is refused too, even without
// AtLeast, while another session still reads. A never answers older.
func TestReadServerBehindGatesOnlyItsSession(t *testing.T) {
	s, lag, first, second := behind(t)
	gated, other := uid(81), uid(82)
	for _, q := range []record.ReadRequest{{Kind: readGetattr, Object: file, AtLeast: &second}, {Kind: readGetattr, Object: file}, {Kind: readGetattr, Object: file, AtLeast: &first}} {
		if reply, err := s.Serve(t.Context(), onSession(lag.readRequest(q), gated)); !errors.Is(err, sequencer.ErrReadBehind) || reply.Payload != nil {
			t.Fatalf("gated session %+v: %+v %v, want ErrReadBehind and no reply", q, reply, err)
		}
	}
	if r := serve(t, s, onSession(lag.readRequest(record.ReadRequest{Kind: readGetattr, Object: file, AtLeast: &first}), other)); r.Code != 0 || r.Cut != first {
		t.Fatalf("other session: %+v", r)
	}
	// The same session id from another admitted sender is another session.
	q := onSession(lag.readRequest(record.ReadRequest{Kind: readGetattr, Object: file}), gated)
	q.Header.Sender = launchO2
	if r := serve(t, s, q); r.Cut != first {
		t.Fatalf("other sender: %+v", r)
	}
}

// The gate lifts once A's committed view reaches the AtLeast that set it.
func TestReadServerGateLiftsWhenViewReachesAtLeast(t *testing.T) {
	s, lag, _, second := behind(t)
	gated := uid(81)
	if _, err := s.Serve(t.Context(), onSession(lag.readRequest(record.ReadRequest{Kind: readGetattr, Object: file, AtLeast: &second}), gated)); !errors.Is(err, sequencer.ErrReadBehind) {
		t.Fatalf("behind: %v", err)
	}
	lag.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Write, Handle: lag.appendHandle(), Data: []byte("ab")})
	lag.step(sequencer.Granted)
	o := lag.origin(launchO2)
	o.complete(true)
	if o.cut != second {
		t.Fatalf("view reached %+v, want %+v", o.cut, second)
	}
	if r := serve(t, s, onSession(lag.readRequest(record.ReadRequest{Kind: readGetattr, Object: file}), gated)); r.Code != 0 || r.Cut != second || r.Attr.Size != 2 {
		t.Fatalf("after lift: %+v", r)
	}
}

// An AtLeast A never published, or one whose certificate conflicts with what
// A published at that serial, is an invalid request: no reply, no gate on
// the session or the server.
func TestReadServerRefusesUnverifiedAtLeastWithoutGate(t *testing.T) {
	f := newFixture(t)
	cut := f.published()
	s := f.readServer()
	unknown, conflicting, otherLaunch, otherAuthority := cut, cut, cut, cut
	unknown.Slot.Serial++
	conflicting.Certificate.SHA256[0] ^= 1
	otherLaunch.Slot.Sequencer.Incarnation = uid(93) // an earlier life of A, which certified it
	otherLaunch.Certificate.Creator = otherLaunch.Slot.Sequencer
	otherAuthority.Slot.Authority[0] ^= 1
	const (
		never    = "AtLeast names a serial A never published"
		conflict = "AtLeast conflicts with the certificate A published"
		foreign  = "AtLeast names another authority or sequencer launch"
	)
	cases := map[string]struct {
		at   record.SelectedRef
		want string
	}{"unknown serial": {unknown, never}, "conflicting hash": {conflicting, conflict}, "other sequencer": {otherLaunch, foreign}, "other authority": {otherAuthority, foreign}}
	for name, c := range cases {
		reply, err := s.Serve(t.Context(), f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file, AtLeast: &c.at}))
		if !errors.Is(err, fsapi.Invalid) || !strings.Contains(err.Error(), c.want) || errors.Is(err, sequencer.ErrReadBehind) || reply.Payload != nil {
			t.Fatalf("%s: %+v %v, want an invalid request", name, reply, err)
		}
		if r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file, AtLeast: &cut})); r.Code != 0 || r.Cut != cut {
			t.Fatalf("%s: the session was gated: %+v", name, r)
		}
	}
}

// commitFirst and commitSecond commit published()'s two operations one at a
// time on f and return each visible cut.
func commitFirst(f *fixture) record.SelectedRef {
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: "l", Data: []byte("target")})
	f.step(sequencer.Granted)
	o := f.origin(launchO1)
	o.complete(true)
	return o.cut
}

func commitSecond(f *fixture) record.SelectedRef {
	f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Write, Handle: f.appendHandle(), Data: []byte("ab")})
	f.step(sequencer.Granted)
	o := f.origin(launchO2)
	o.complete(true)
	return o.cut
}

// atBaseline is A whose read view is still at its baseline while A has
// published first and second; it returns the server, the lagging fixture and
// both cuts.
func atBaseline(t *testing.T) (*sequencer.ReadServer, *fixture, record.SelectedRef, record.SelectedRef) {
	t.Helper()
	ahead, lag := newFixture(t), newFixture(t)
	first := commitFirst(ahead)
	second := commitSecond(ahead)
	return laggingServer(t, lag, ahead), lag, first, second
}

// refused asserts that q on session is refused as behind, with no reply.
func refused(t *testing.T, s *sequencer.ReadServer, f *fixture, session record.UUID, q record.ReadRequest, what string) {
	t.Helper()
	if reply, err := s.Serve(t.Context(), onSession(f.readRequest(q), session)); !errors.Is(err, sequencer.ErrReadBehind) || reply.Payload != nil {
		t.Fatalf("%s: %+v %v, want ErrReadBehind and no reply", what, reply, err)
	}
}

// A gated session's read while A's view is still at the baseline does not
// lift the gate: it is refused as behind, and so is its next read at a cut
// still older than the gate.
func TestReadServerBaselineReadKeepsGate(t *testing.T) {
	s, lag, _, second := atBaseline(t)
	gated := uid(81)
	refused(t, s, lag, gated, record.ReadRequest{Kind: readGetattr, Object: file, AtLeast: &second}, "gating read at the baseline")
	refused(t, s, lag, gated, record.ReadRequest{Kind: readGetattr, Object: file}, "read at the baseline")
	if first := commitFirst(lag); first.Slot.Serial+1 != second.Slot.Serial {
		t.Fatalf("first %+v, second %+v", first, second)
	}
	refused(t, s, lag, gated, record.ReadRequest{Kind: readGetattr, Object: file}, "read at a cut older than the gate")
}

// The gate keeps the highest gating AtLeast: a gate at first raised by a read
// with AtLeast second still refuses once the view reaches only first, and
// lifts at second.
func TestReadServerGateKeepsHighestAtLeast(t *testing.T) {
	s, lag, first, second := atBaseline(t)
	gated := uid(81)
	refused(t, s, lag, gated, record.ReadRequest{Kind: readGetattr, Object: file, AtLeast: &first}, "gate at first")
	refused(t, s, lag, gated, record.ReadRequest{Kind: readGetattr, Object: file, AtLeast: &second}, "raise to second")
	if cut := commitFirst(lag); cut != first {
		t.Fatalf("view reached %+v, want %+v", cut, first)
	}
	refused(t, s, lag, gated, record.ReadRequest{Kind: readGetattr, Object: file}, "read at first under a gate at second")
	if cut := commitSecond(lag); cut != second {
		t.Fatalf("view reached %+v, want %+v", cut, second)
	}
	if r := serve(t, s, onSession(lag.readRequest(record.ReadRequest{Kind: readGetattr, Object: file}), gated)); r.Cut != second {
		t.Fatalf("after lift: %+v", r)
	}
}

// DropSession forgets a closed session's gate (the R11 duty): a later read
// reusing that session id is no longer gated, while another gated session
// stays gated.
func TestReadServerDropSessionForgetsItsGate(t *testing.T) {
	s, lag, first, second := behind(t)
	closed, open := uid(81), uid(82)
	for _, session := range []record.UUID{closed, open} {
		if _, err := s.Serve(t.Context(), onSession(lag.readRequest(record.ReadRequest{Kind: readGetattr, Object: file, AtLeast: &second}), session)); !errors.Is(err, sequencer.ErrReadBehind) {
			t.Fatalf("gate %v: %v", session, err)
		}
	}
	s.DropSession(closed)
	if r := serve(t, s, onSession(lag.readRequest(record.ReadRequest{Kind: readGetattr, Object: file}), closed)); r.Cut != first {
		t.Fatalf("dropped session still gated: %+v", r)
	}
	if _, err := s.Serve(t.Context(), onSession(lag.readRequest(record.ReadRequest{Kind: readGetattr, Object: file}), open)); !errors.Is(err, sequencer.ErrReadBehind) {
		t.Fatalf("other session lost its gate: %v", err)
	}
}
