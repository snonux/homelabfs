package authz

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Behind a takeover the partner is the node whose clients write, and only with AdmitLabTakeover. Nobody passes calls on then.
func TestTheClientsNodeBehindATakeover(t *testing.T) {
	first := authority()
	first.Admitted = first.Volumes[0].Replicas
	first.Volumes = append([]record.NormalVolume(nil), first.Volumes...)
	first.Volumes[0].Epoch = 1
	next := first
	next.Volumes = append([]record.NormalVolume(nil), first.Volumes...)
	next.Volumes[0].Epoch++
	if !record.FirstAuthority(first) || record.FirstAuthority(next) {
		t.Fatalf("the fixture: version %d, epoch %d", first.ManifestVersion, first.Volumes[0].Epoch)
	}
	for name, c := range map[string]struct {
		auth   record.NormalAuthority
		goesOn bool
		sender record.Launch
		want   bool
	}{
		"C at first":                          {first, true, nodeC, true},
		"B at first":                          {first, true, nodeB, false},
		"B behind it":                         {next, true, nodeB, true},
		"the third behind it":                 {next, true, nodeC, false},
		"B behind it without the key":         {next, false, nodeB, false},
		"the third, as ever, without the key": {next, false, nodeC, true},
	} {
		v := view{auth: &installed{authority: c.auth}, goesOn: c.goesOn, sender: c.sender, receiver: c.auth.Sequencer}
		if v.clientsNode() != c.want {
			t.Error(name)
		}
	}
	v := view{auth: &installed{authority: next}, goesOn: true, sender: nodeC, receiver: next.Sequencer, session: binding{frontend: true, ready: true}}
	if v.frontend(transport.Frame{}) == nil {
		t.Error("a call was passed on behind a takeover")
	}
}

// AdmitLabTakeover comes right after AdmitLabFrontend, or not at all. With it the next session of the same launch and the next
// authority are taken; without it neither is.
func TestALabFrontendGoesOn(t *testing.T) {
	raw, err := transport.EncodeNormalCapability(transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: transport.FrontendFeatures})
	if err != nil {
		t.Fatal(err)
	}
	auth := authority()
	auth.Admitted = auth.Volumes[0].Replicas
	next := auth
	next.Volumes = append([]record.NormalVolume(nil), auth.Volumes...)
	next.Volumes[0].Epoch++
	next.ManifestVersion++
	for _, on := range []bool{false, true} {
		a, err := New(auth.Sequencer)
		if err != nil {
			t.Fatal(err)
		}
		if a.AdmitLabTakeover() == nil {
			t.Error("taken without a frontend")
		}
		a.AdmitClientBarriers()
		if err := a.AdmitLabFrontend(); err != nil {
			t.Fatal(err)
		}
		if on {
			if err := a.AdmitLabTakeover(); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.Install(auth); err != nil {
			t.Fatal(err)
		}
		if a.AdmitLabTakeover() == nil {
			t.Error("taken after an installation")
		}
		if err := a.ExpectIncarnation(nodeC); err != nil {
			t.Fatal(err)
		}
		if err := a.Negotiate(ident(nodeC), id(0x90), raw); err != nil {
			t.Fatal(err)
		}
		if err := a.Declare(id(0x90), Sequencer|Memory, Origin); err != nil {
			t.Fatal(err)
		}
		if err := a.MarkReady(id(0x90)); err != nil {
			t.Fatal(err)
		}
		a.Drop(id(0x90))
		if err := a.Negotiate(ident(nodeC), id(0x91), raw); (err == nil) != on {
			t.Errorf("goes on %v: the next session: %v", on, err)
		}
		if err := a.Install(next); (err == nil) != on {
			t.Errorf("goes on %v: the next authority: %v", on, err)
		}
	}
}
