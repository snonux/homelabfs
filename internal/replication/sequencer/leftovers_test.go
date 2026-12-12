package sequencer_test

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// A failing retained-frame store must not wedge the closure: the result is
// retained before the view selects and publishes, so a retry completes.
func TestProtectRetainFailureDoesNotWedge(t *testing.T) {
	f := newFixture(t)
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	f.step(sequencer.Granted)
	o1 := f.origin(launchO1)
	o1.stage()
	if err := f.machine.Choose(t.Context(), o1.choose(true)); err != nil {
		t.Fatal(err)
	}
	p := o1.protect()
	f.flaky.fail = func(ref record.NormalRef) bool { return ref.Kind == record.NormalResultKind }
	if err := f.machine.Protect(t.Context(), p); !errors.Is(err, fsapi.IO) {
		t.Fatalf("protect with a failing retain: %v", err)
	}
	if f.view.Frontiers().Visible != nil {
		t.Fatal("the view published a result A could not retain")
	}
	f.flaky.fail = nil
	if err := f.machine.Protect(t.Context(), p); err != nil {
		t.Fatalf("retry after the retain failure: %v", err)
	}
	if v := f.view.Frontiers().Visible; v == nil || *v != o1.cut {
		t.Fatalf("visible %v", v)
	}
	f.step(sequencer.Idle)
}

// A request whose grant frame cannot be encoded fails the same way every
// time. It is denied INVALID and consumes no slot instead of holding the head
// of the closure forever.
func TestDeterministicGrantBuildErrorIsDenied(t *testing.T) {
	f := newFixture(t)
	bad := record.Request{Operation: uid(150), Origin: f.stream(launchO1.Node), Credentials: record.Credentials{UID: owner.UID, GID: owner.GID, Groups: owner.Groups},
		Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, NamespaceVolume: volume, View: uid(41)}}} // no request identity
	if err := f.machine.Submit(sequencer.Request{Wire: bad, Launch: launchO1, Command: fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3, Mount: volume}, Cred: owner}); err != nil {
		t.Fatal(err)
	}
	f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 1})
	denied, err := f.machine.Step(t.Context())
	if err != nil || denied.Kind != sequencer.Denied || !errors.Is(denied.Code, fsapi.Invalid) {
		t.Fatalf("unencodable grant: %+v %v", denied, err)
	}
	if r := f.net.last(t, "reply"); r.to != launchO1 || r.reply.Code != uint16(fsapi.Invalid) {
		t.Fatalf("deny reply %+v", r)
	}
	if e := f.step(sequencer.Granted); e.Slot.Serial != 1 {
		t.Fatalf("next request %+v", e)
	}
}

// O=A: the owner-origin write names B as its distinct memory recipient and
// completes from B's acceptances.
func TestOwnerOriginNamesOwnerPartner(t *testing.T) {
	f := newFixture(t)
	f.submit(launchA, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	f.step(sequencer.Granted)
	if m := f.net.last(t, "grant"); m.to != launchA {
		t.Fatalf("owner-origin grant sent to %v", m.to)
	}
	a := f.origin(launchA)
	a.complete(true)
	if a.g.Recipient != launchB || a.g.OriginLaunch != launchA {
		t.Fatalf("owner-origin grant recipient %v", a.g.Recipient)
	}
	if v := f.view.Frontiers().Visible; v == nil || *v != a.cut {
		t.Fatalf("visible %v", v)
	}
}

// A choice must be O's own frame for the outstanding grant: one created by
// another origin, or naming another grant, resolves nothing.
func TestChoiceFromAnotherOriginOrGrantIsInvalid(t *testing.T) {
	f := newFixture(t)
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	f.step(sequencer.Granted)
	o1 := f.origin(launchO1)
	o1.stage()
	c := o1.choose(true)
	// The codec already refuses a choice whose fragment lies in another
	// origin's stream; what remains forgeable is another launch of O1.
	stale := record.Launch{Node: launchO1.Node, Incarnation: uid(99)}
	o1.sequence++
	forged, _ := f.encode(o1.stream, stale, o1.sequence, o1.g.Operation, record.OriginChoice{Grant: o1.grant, Slot: o1.g.Slot, Choice: 1, Prepared: &o1.accepted, Fragment: []record.NormalRef{o1.fragment}})
	fromO2 := c
	fromO2.Choice = forged
	if err := f.machine.Choose(t.Context(), fromO2); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("choice created by another launch of the origin: %v", err)
	}
	otherGrant := o1.grant
	otherGrant.SHA256[0] ^= 1
	other, _ := o1.own(record.OriginChoice{Grant: otherGrant, Slot: o1.g.Slot, Choice: 2, Fragment: []record.NormalRef{o1.fragment}})
	elsewhere := c
	elsewhere.Choice = other
	if err := f.machine.Choose(t.Context(), elsewhere); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("choice naming another grant: %v", err)
	}
	if err := f.machine.Choose(t.Context(), c); err != nil {
		t.Fatal(err)
	}
}

// Submission refuses an unadmitted origin and an operation that is already
// outstanding (not only queued).
func TestSubmitRefusesUnadmittedAndOutstanding(t *testing.T) {
	f := newFixture(t)
	stranger := record.Launch{Node: uid(90), Incarnation: uid(91)}
	req := sequencer.Request{Wire: record.Request{Operation: uid(140), Origin: f.stream(stranger.Node), Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}}}, Launch: stranger, Cred: owner}
	if err := f.machine.Submit(req); !errors.Is(err, fsapi.Permission) {
		t.Fatalf("unadmitted origin: %v", err)
	}
	op := f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	f.step(sequencer.Granted)
	dup := sequencer.Request{Wire: record.Request{Operation: op, Origin: f.stream(launchO1.Node), Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}}}, Launch: launchO1, Cred: owner}
	if err := f.machine.Submit(dup); !errors.Is(err, fsapi.Exists) {
		t.Fatalf("outstanding operation resubmitted: %v", err)
	}
}

// Resend in phase selected repeats the exact certificate. The second grant's
// cuts name the first selected slot and PUBLISHED reports it as visible.
func TestResendSelectedAndGrantCuts(t *testing.T) {
	f := newFixture(t)
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 1})
	f.step(sequencer.Granted)
	o1 := f.origin(launchO1)
	o1.stage()
	if err := f.machine.Choose(t.Context(), o1.choose(true)); err != nil {
		t.Fatal(err)
	}
	first := f.net.last(t, "selected").frame
	if err := f.machine.Resend(t.Context()); err != nil {
		t.Fatal(err)
	}
	if again := f.net.last(t, "selected").frame; f.net.count("selected") != 2 || !bytes.Equal(again, first) {
		t.Fatal("Resend in phase selected did not repeat the exact certificate")
	}
	if err := f.machine.Protect(t.Context(), o1.protect()); err != nil {
		t.Fatal(err)
	}
	if p := f.net.last(t, "published").pub; p.Visible != o1.cut || p.Selected != o1.cut || p.Generation != o1.cut.Slot.Serial {
		t.Fatalf("published %+v", p)
	}
	f.step(sequencer.Granted)
	o2 := f.origin(launchO2)
	o2.stage()
	if len(o2.g.Cuts) != 1 || o2.g.Cuts[0] != (record.NormalCut{Volume: volume, Selected: o1.cut}) {
		t.Fatalf("second grant cuts %+v", o2.g.Cuts)
	}
}
