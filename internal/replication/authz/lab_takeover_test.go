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

// With AdmitLabPartner the clients of B write under each authority, and A passes calls on to B under each, to C only under the first. Nobody passes
// one on between B and C, and B does not pass one on to the sequencer's own clients.
func TestThePartnerServesClientsToo(t *testing.T) {
	first := authority()
	first.Admitted = first.Volumes[0].Replicas
	first.Volumes = append([]record.NormalVolume(nil), first.Volumes...)
	first.Volumes[0].Epoch = 1
	next := first
	next.Volumes = append([]record.NormalVolume(nil), first.Volumes...)
	next.Volumes[0].Epoch++
	for name, c := range map[string]struct {
		auth            record.NormalAuthority
		sender          record.Launch
		receiver        record.Launch
		writes, passing bool
	}{
		"B at first":              {first, nodeB, first.Sequencer, true, true},
		"C at first":              {first, nodeC, first.Sequencer, true, true},
		"A to B":                  {first, first.Sequencer, nodeB, false, true},
		"A to C":                  {first, first.Sequencer, nodeC, true, true}, // the roles refuse a REQUEST of A
		"B to C":                  {first, nodeB, nodeC, false, false},
		"C to B":                  {first, nodeC, nodeB, false, false},
		"B behind a takeover":     {next, nodeB, next.Sequencer, true, true},
		"A to B behind it":        {next, next.Sequencer, nodeB, false, true},
		"the third behind it":     {next, nodeC, next.Sequencer, false, false},
		"to the third, behind it": {next, next.Sequencer, nodeC, false, false},
	} {
		v := view{auth: &installed{authority: c.auth}, goesOn: true, partnerToo: true, sender: c.sender, receiver: c.receiver}
		if v.clientsNode() != c.writes || v.passesOn() != c.passing {
			t.Errorf("%s: writes %v, passes on %v", name, v.clientsNode(), v.passesOn())
		}
	}
	a, err := New(first.Sequencer)
	if err != nil {
		t.Fatal(err)
	}
	a.AdmitClientBarriers()
	if err := a.AdmitLabFrontend(); err != nil {
		t.Fatal(err)
	}
	if a.AdmitLabPartner() == nil {
		t.Error("taken without AdmitLabTakeover")
	}
	if err := a.AdmitLabTakeover(); err != nil {
		t.Fatal(err)
	}
	if err := a.AdmitLabPartner(); err != nil {
		t.Error(err)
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

// A fourth node, which keeps no copy, has clients of its own under each authority. Nobody passes a call on to it or takes one from it, and its session is
// with the sequencer alone. Its authority is taken only by a frontend that goes on over a takeover.
func TestAFourthNodeHasClientsOfItsOwn(t *testing.T) {
	first := authority()
	d := record.Launch{Node: id(77), Incarnation: id(78)}
	first.Volumes = append([]record.NormalVolume(nil), first.Volumes...)
	first.Volumes[0].Epoch = 1
	three := append([]record.UUID(nil), first.Volumes[0].Replicas...)
	first.Admitted = append(append([]record.UUID(nil), three...), d.Node)
	next := first
	next.Volumes = append([]record.NormalVolume(nil), first.Volumes...)
	next.Volumes[0].Epoch++
	for name, c := range map[string]struct {
		auth             record.NormalAuthority
		sender, receiver record.Launch
		writes, passing  bool
	}{
		"D at first":           {first, d, first.Sequencer, true, false},
		"D behind a takeover":  {next, d, next.Sequencer, true, false},
		"A to D":               {first, first.Sequencer, d, true, false}, // the roles refuse a REQUEST of A
		"A to D behind it":     {next, next.Sequencer, d, false, false},
		"D to C":               {first, d, nodeC, false, false},
		"D to B":               {first, d, nodeB, false, false},
		"C beside D":           {first, nodeC, first.Sequencer, true, true},
		"the third, behind it": {next, nodeC, next.Sequencer, false, false},
	} {
		for _, partner := range []bool{false, true} {
			v := view{auth: &installed{authority: c.auth}, goesOn: true, partnerToo: partner, sender: c.sender, receiver: c.receiver}
			if v.clientsNode() != c.writes || v.passesOn() != c.passing {
				t.Errorf("%s: writes %v, passes on %v", name, v.clientsNode(), v.passesOn())
			}
		}
	}
	five := first
	five.Admitted = append(append([]record.UUID(nil), first.Admitted...), id(79))
	old := first
	old.Admitted = three
	for name, c := range map[string]struct {
		auth         record.NormalAuthority
		goesOn, want bool
	}{"three": {old, false, true}, "four": {first, false, false}, "four that goes on": {first, true, true}, "five": {five, true, false}} {
		if takesFrontend(c.auth, c.goesOn) != c.want {
			t.Errorf("%s: not %v", name, c.want)
		}
	}
}
