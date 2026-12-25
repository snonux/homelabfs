package daemoncli

// Task 1d5: what becomes of an origin whose session with its memory recipient
// ends (docs/spec/Replication-protocol/02-reads-and-daemon-wiring.md, "An
// origin after its session"). Three real daemons over loopback; what production
// lacks to run an operation comes from the evidence cluster (9b5). Daemon 0 is
// A, 1 is B and 2 is C.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

func (e *evidenceCluster) sessionOf(m, peer int) fsapi.UUID {
	id, _ := e.serves[m].node.Replication().SessionWith(e.serves[peer].node.Identity().Node)
	return id
}

// next waits until daemon m has a READY session with peer other than old.
func (e *evidenceCluster) next(m, peer int, old fsapi.UUID) {
	e.t.Helper()
	e.await("the next session", func() bool {
		id := e.sessionOf(m, peer)
		return id.Valid() && id != old && e.serves[m].node.Replication().SessionReady(id)
	})
}

// fresh waits until B and C each have another READY session with A than now, and
// both have about half of shortIdle's timeout or more before them. One of them
// alone is not enough: A refuses C's REQUEST while B has no session, and C then
// stays gated ("Still open" in the document).
func (e *evidenceCluster) fresh() {
	e.t.Helper()
	var last [2]fsapi.UUID
	var since [2]time.Time // zero for the session of now
	for i := range last {
		last[i] = e.sessionOf(i+1, 0)
	}
	e.await("fresh sessions of B and C", func() bool {
		young := true
		for i := range last {
			if id := e.sessionOf(i+1, 0); id != last[i] {
				last[i], since[i] = id, time.Now()
			}
			young = young && last[i].Valid() && time.Since(since[i]) < 1100*time.Millisecond
		}
		return young && e.allReady()
	})
}

// cut ends daemon m's connections with peer; both nodes stay as they are.
func (e *evidenceCluster) cut(m, peer int) {
	e.t.Helper()
	id := e.serves[peer].node.Identity()
	if err := e.serves[m].node.Transport().ExpectIncarnation(id.Node, id.Incarnation); err != nil {
		e.t.Fatal(err)
	}
}

// gated requires that daemon m's origin refuses every write for a while.
//
// A session's end shows (SessionWith) before its hook has gated the origin (roleState.sessionClosed;
// originReturns closes that gap before a next session can carry anything). Between the two a
// write is refused as not sent, since there is no session to send it on: nothing leaves the
// node and the operation is taken back. So while daemon m has no session with A, and only until
// the gate is first seen, "not sent" is a refusal too. The gate must come, and from then on
// every write must be refused by it for the whole time; no write is ever taken.
func (e *evidenceCluster) gated(m int) {
	e.t.Helper()
	var err error
	e.await(fmt.Sprintf("the gate of daemon %d", m), func() bool {
		err = e.link(0, m, "refused", "refused")
		if errors.Is(err, origin.ErrBlocked) {
			return true
		}
		if !errors.Is(err, origin.ErrNotSent) || e.sessionOf(m, 0).Valid() {
			e.t.Fatalf("the origin of daemon %d is not gated: %v", m, err)
		}
		return false
	})
	for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if err := e.link(0, m, "refused", "refused"); !errors.Is(err, origin.ErrBlocked) {
			e.t.Fatalf("the origin of daemon %d is not gated: %v", m, err)
		}
	}
}

func shortIdle(o *serveOptions) { o.timeout = 2 * time.Second }

// A session that ends with nothing in doubt and returns between the same two
// launches under the same authority: the origin goes on without an install. A
// denied operation is not in doubt.
func TestSessionReturn(t *testing.T) {
	for _, idle := range []bool{false, true} {
		t.Run(map[bool]string{false: "lost connection", true: "idle"}[idle], func(t *testing.T) {
			var edits []func(*serveOptions)
			if idle {
				edits = append(edits, shortIdle)
			}
			e := newEvidenceCluster(t, 0, edits...)
			for m := 1; m <= 2; m++ {
				if idle {
					e.fresh()
				}
				for round, name := range []string{"first", "second", "third"} {
					name += e.configs[m].NodeID
					if err := e.link(0, m, name, "text"); err != nil {
						t.Fatalf("daemon %d, round %d: %v\n%s", m, round, err, e.logs[m])
					}
					e.patience = 100 * time.Millisecond
					if err := e.link(0, m, name, "text"); err == nil || !strings.Contains(err.Error(), "Code:") {
						t.Fatalf("a name was made twice: %v", err)
					}
					e.patience = 20 * time.Second
					if idle {
						e.fresh()
						continue
					}
					session, lost := e.sessionOf(m, 0), time.Now()
					e.cut(m, 0)
					e.next(m, 0, session)
					t.Logf("daemon %d: the next session after %v", m, time.Since(lost).Round(time.Millisecond))
					e.await("three daemons READY", e.allReady) // A too, which C's writes need
				}
			}
		})
	}
}

// An operation whose outcome the origin does not know when the session ends
// keeps the origin gated: here A closes the session on a REQUEST that it has no
// plan for, as every daemon without a planner does (G-09). The session returns.
func TestSessionReturnInDoubt(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	session := e.sessionOf(2, 0)
	o, err := e.serves[2].node.Replication().Origin()
	if err != nil {
		t.Fatal(err)
	}
	operation := uuidN(0x61)
	if _, err := o.Submit(t.Context(), record.Request{Operation: operation, Origin: e.streamOf(2), Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1,
		NamespaceVolume: uuidN(7), View: e.serves[0].roles.PermissionView, Intent: record.Intent{Kind: 9, Arguments: record.Truncate{Object: evidenceFile, Size: 1}},
		ID: record.RequestID{Session: fsapi.SessionID{Principal: fsapi.Principal{Realm: uuidN(0x95), Subject: "test"}, Anchor: uuidN(7), Nonce: operation}, Number: 1}}}}); err != nil {
		t.Fatal(err)
	}
	e.next(2, 0, session)
	e.gated(2)
	// Its caller learns nothing: it waits for as long as it wants to.
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if st, err := o.Wait(ctx, operation); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("%+v %v", st, err)
	}
	if st, ok := o.Status(operation); !ok || st.State != origin.Submitted {
		t.Fatalf("%+v %v", st, ok)
	}
	// The node is READY all the same, so the log has to say it.
	e.await("the report", func() bool { return strings.Contains(e.logs[2].String(), "origin: origin: gated") })
	if err := e.link(0, 1, "from-b", "B goes on"); err != nil {
		t.Fatal(err)
	}
	// Another session does not help; an install of the same authority does.
	session = e.sessionOf(2, 0)
	e.cut(2, 0)
	e.next(2, 0, session)
	e.gated(2)
	session = e.sessionOf(2, 0)
	if err := e.serves[2].node.Replication().Install(e.auth); err != nil {
		t.Fatal(err)
	}
	e.next(2, 0, session)
	if err := e.link(0, 2, "installed", "a new origin"); err != nil {
		t.Fatal(err)
	}
}

// A restarted node is another launch, which the authority or A's expectation
// does not name: no session returns and nothing is ungated.
func TestSessionReturnNotAfterARestart(t *testing.T) {
	for m, name := range []string{"A", "B", "C"} {
		t.Run(name, func(t *testing.T) {
			e := newEvidenceCluster(t, 0)
			e.write()
			e.stopOne(m)
			if m == 0 { // it stays locked in this process (Node.Close)
				e.await("the sessions' end", func() bool { return !e.sessionOf(1, 0).Valid() && !e.sessionOf(2, 0).Valid() })
				e.gated(1)
				e.gated(2)
				return
			}
			e.startOne(m, e.options(nil))
			e.await("the new launch", func() bool { return e.serves[m].node.Replication().Installed() })
			time.Sleep(500 * time.Millisecond)
			if id := e.sessionOf(m, 0); id.Valid() || e.serves[m].node.Replication().Ready() == nil {
				t.Fatalf("the new launch has a session: %v", id)
			}
			if _, err := e.serves[m].node.Replication().Origin(); err == nil {
				t.Fatal("the new launch has an origin")
			}
			if m == 2 {
				if err := e.link(0, 1, "other", "B goes on"); err != nil {
					t.Fatal(err)
				}
				return
			}
			// Without all_origin_readiness A is not READY without B. It
			// closes C's session on C's REQUEST, which is then in doubt.
			e.patience = time.Second
			session := e.sessionOf(2, 0)
			if err := e.link(0, 2, "other", "C does not go on"); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("A served without B: %v", err)
			}
			e.next(2, 0, session)
			e.gated(2)
		})
	}
}
