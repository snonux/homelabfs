package sequencer_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// submitOn queues a Truncate that arrived on session.
func (f *fixture) submitOn(session record.UUID, from record.Launch, op byte) record.UUID {
	f.t.Helper()
	claim := uid(100 + op)
	wire := record.Request{Operation: claim, Origin: f.stream(from.Node), Credentials: record.Credentials{UID: owner.UID, GID: owner.GID, Groups: owner.Groups},
		Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: record.RequestID{Session: fsapi.SessionID{Principal: fsapi.Principal{Realm: uid(60), Subject: "u"}, Anchor: volume, Nonce: uid(61)}, Number: uint64(op)},
			NamespaceVolume: volume, View: uid(41)}}}
	if err := f.machine.Submit(sequencer.Request{Wire: wire, Launch: from, Session: session, Command: fsapi.Command{Operation: fsapi.Truncate, Mount: volume, Object: file, Size: int64(op)}, Cred: owner}); err != nil {
		f.t.Fatal(err)
	}
	return claim
}

func (f *fixture) withdraw(session record.UUID) {
	f.t.Helper()
	if err := f.machine.Withdraw(session); err != nil {
		f.t.Fatal(err)
	}
}

// Withdraw takes back the queued requests of one session, a newer session of
// the same node keeps its own, and an outstanding grant stays.
func TestWithdrawTakesBackOneSessionsQueue(t *testing.T) {
	f := newFixture(t)
	old, now := uid(90), uid(91)
	granted := f.submitOn(old, launchO1, 1)
	f.step(sequencer.Granted)
	gone := []record.UUID{f.submitOn(old, launchO1, 2), f.submitOn(old, launchO1, 3)}
	kept := []record.UUID{f.submitOn(now, launchO1, 4), f.submitOn(record.UUID{}, launchO2, 5)}
	f.withdraw(record.UUID{}) // names no session
	f.withdraw(old)
	for _, id := range gone {
		if f.machine.InUse(id) {
			t.Fatalf("%v is still queued", id)
		}
	}
	for _, id := range append(kept, granted) {
		if !f.machine.InUse(id) {
			t.Fatalf("%v was withdrawn", id)
		}
	}
	f.withdraw(old)
	f.origin(launchO1).complete(true)
	for range kept {
		e := f.step(sequencer.Granted)
		from := launchO1
		if e.Operation == kept[1] {
			from = launchO2
		}
		f.origin(from).complete(true)
	}
	f.step(sequencer.Idle) // no lease of the withdrawn ones is left
	if !f.machine.Quiescent() {
		t.Fatal("work is left")
	}
}

// A dispatched request that waits for room is withdrawn too, and the next one
// gets its turn; one whose candidate the view holds stays.
func TestWithdrawTakesBackTheWaitingRequest(t *testing.T) {
	f := newFixture(t)
	source := &fullSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	f.submitOn(uid(90), launchO1, 1)
	f.step(sequencer.Waiting)
	f.withdraw(uid(91))
	if f.machine.Quiescent() {
		t.Fatal("another session's end withdrew the request")
	}
	f.withdraw(uid(90))
	if !f.machine.Quiescent() {
		t.Fatal("the waiting request is still there")
	}
	source.full = false
	f.submitOn(uid(91), launchO2, 2)
	f.step(sequencer.Granted)
	f.origin(launchO2).complete(true)
}

func TestWithdrawKeepsAStagedRequest(t *testing.T) {
	f := newFixture(t)
	source := &blindSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	id := f.submitOn(uid(90), launchO1, 1)
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	f.withdraw(uid(90))
	if !f.machine.InUse(id) {
		t.Fatal("withdrew a request whose candidate the view holds")
	}
	source.full = false
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
}
