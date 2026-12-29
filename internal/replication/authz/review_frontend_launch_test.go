package authz

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// After A took C's next launch: no old launch, no second session of the new one,
// also for sessions that were negotiated before.
func TestReviewFrontendLaunches(t *testing.T) {
	auth := authority()
	auth.Admitted = auth.Volumes[0].Replicas
	c := nodeC.Node
	if len(auth.Admitted) != 3 {
		t.Skipf("%d nodes", len(auth.Admitted))
	}
	a, err := New(auth.Sequencer)
	if err != nil {
		t.Fatal(err)
	}
	a.AdmitClientBarriers()
	if err := a.AdmitLabFrontend(); err != nil {
		t.Fatal(err)
	}
	if err := a.Install(auth); err != nil {
		t.Fatal(err)
	}
	raw, err := transport.EncodeNormalCapability(transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: transport.FrontendFeatures})
	if err != nil {
		t.Fatal(err)
	}
	one, two := record.Launch{Node: c, Incarnation: id(81)}, record.Launch{Node: c, Incarnation: id(82)}
	try := func(l record.Launch, s byte) error { return a.Negotiate(ident(l), id(s), raw) }
	up := func(s byte) error {
		if err := a.Declare(id(s), Sequencer|Memory, Origin); err != nil {
			return err
		}
		return a.MarkReady(id(s))
	}
	must := func(what string, err error, want bool) {
		t.Helper()
		if (err == nil) != want {
			t.Errorf("%s: %v", what, err)
		}
	}
	must("pin", a.ExpectIncarnation(one), true)
	must("one", try(one, 90), true)
	must("one up", up(90), true)
	must("one again", try(one, 91), false)
	must("two before its pin", try(two, 92), false)
	must("pin two", a.ExpectIncarnation(two), true)
	if a.Ready(id(90)) {
		t.Error("the old session is still READY")
	}
	must("old up again", up(90), false)
	must("two", try(two, 93), true)
	must("two, newer session", try(two, 94), true)
	must("the replaced session up", up(93), false)
	must("one", try(one, 95), false)
	must("two up", up(94), true)
	must("two again", try(two, 96), false)
	must("the same session again", try(two, 94), false)
	must("one at last", try(one, 97), false)
	a.Drop(id(94))
	must("two after its end", try(two, 98), false)
	must("one after two's end", try(one, 99), false)
}
