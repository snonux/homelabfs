package takeover

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// lostB is a world whose A lives and whose B does not.
func lostB(t *testing.T) (*world, Command) { return lostBeside(t, nodeB) }

// lostBeside is a world whose A lives and whose node lost does not, B or C.
func lostBeside(t *testing.T, lost byte) (*world, Command) {
	t.Helper()
	w := newWorld(t)
	a := *w.nodes[id(nodeB)]
	a.facts.By = launch(nodeA, lifeA)
	w.nodes[id(nodeA)] = &a
	delete(w.nodes, id(lost))
	return w, Command{Volume: id(volume), LostNode: id(lost), Authority: w.hash, OwnerStays: true}
}

// A leads the attempt and is the first of the pair in its launch, and the node that is not lost the second one. The trigger is in the log and in
// each ask.
func TestAnOwnerThatStaysAsksItselfAndTheOtherNode(t *testing.T) {
	later := launch(nodeB, 78)
	for what, r := range map[string]struct {
		lost    byte
		partner record.Launch
		trigger transition.Trigger
	}{
		"B is lost":                      {nodeB, launch(nodeC, lifeC), transition.TriggerReplace},
		"C is lost":                      {nodeC, launch(nodeB, lifeB), transition.TriggerThird},
		"C is lost, B was started again": {nodeC, later, transition.TriggerThird},
	} {
		t.Run(what, func(t *testing.T) {
			w, cmd := lostBeside(t, r.lost)
			w.nodes[r.partner.Node].facts.By = r.partner
			s := w.sit(launch(nodeA, lifeA), newDisk(t, 1, vfs.Lose, vfs.Lose))
			var asked []transition.Trigger
			for _, n := range w.nodes {
				n.onAsk = func(r participant.Request) { asked = append(asked, r.Trigger) }
			}
			a := s.start(cmd)
			if got := s.run(a); got != atD5 {
				t.Fatal(got)
			}
			all, err := s.asks.Attempts()
			if err != nil || len(all) != 1 || all[0].Found.Pair != [2]record.Launch{launch(nodeA, lifeA), r.partner} || all[0].Found.Trigger != r.trigger {
				t.Fatalf("%+v, %v", all, err)
			}
			if len(asked) != 4 || slices.ContainsFunc(asked, func(x transition.Trigger) bool { return x != r.trigger }) {
				t.Fatal(asked)
			}
		})
	}
}

// What is refused is named, and nothing is written for it.
func TestWhereAnOwnerDoesNotStay(t *testing.T) {
	for what, r := range map[string]struct {
		self record.Launch
		set  func(*world, *Command)
		want []string
	}{
		"at C":                         {launch(nodeC, lifeC), func(*world, *Command) {}, []string{BlockNotOnA}},
		"at a later launch of A":       {launch(nodeA, 77), func(w *world, _ *Command) { w.nodes[id(nodeA)].facts.By = launch(nodeA, 77) }, []string{BlockOwnLaunch}},
		"a stranger is named as lost":  {launch(nodeA, lifeA), func(_ *world, c *Command) { c.LostNode = id(99) }, []string{BlockLostNotB}},
		"A is named as lost":           {launch(nodeA, lifeA), func(_ *world, c *Command) { c.LostNode = id(nodeA) }, []string{BlockLostNotB}},
		"with --cold":                  {launch(nodeA, lifeA), func(_ *world, c *Command) { c.Cold = true }, []string{BlockNotCold}},
		"without the word":             {launch(nodeA, lifeA), func(_ *world, c *Command) { c.OwnerStays = false }, []string{BlockLostNode, BlockOnA}},
		"C knows no such attempt":      {launch(nodeA, lifeA), func(w *world, _ *Command) { w.nodes[id(nodeC)].facts.Asks = record.AsksLast - 1 }, []string{BlockOlderBuild}},
		"A has a block, such as a run": {launch(nodeA, lifeA), func(w *world, _ *Command) { w.nodes[id(nodeA)].facts.Blocks = []Line{{Name: "TRANSACTION"}} }, []string{"TRANSACTION"}},
	} {
		w, cmd := lostB(t)
		r.set(w, &cmd)
		s := w.sit(r.self, newDisk(t, 1, vfs.Lose, vfs.Lose))
		before := w.etcd.SaveRevision().Revision()
		a, err := s.Start(t.Context(), cmd)
		if got := names(err); a != nil || !slices.Equal(got, r.want) || w.etcd.SaveRevision().Revision() != before || len(w.asked) != 0 {
			t.Errorf("%s: %v, want %v (%v)", what, got, r.want, err)
		}
	}
}

// An authority with transactions gets a new partner as one without them does.
func TestANewPartnerBesideTransactions(t *testing.T) {
	var l lines
	a := record.NormalAuthority{Sequencer: launch(nodeA, lifeA), OwnerPartner: launch(nodeB, lifeB), ManifestSHA256: record.RunsManifest()}
	l.ownerStays(Command{LostNode: id(nodeB), OwnerStays: true}, a, a.Sequencer)
	if len(l) != 0 {
		t.Fatal(l)
	}
}

// The third node can be given up by an A that stays, and B can, also beside a fourth node. That one cannot: it keeps no copy, and each attempt gives it up.
func TestWhoIsGivenUpBesideAFourthNode(t *testing.T) {
	a := record.NormalAuthority{Sequencer: launch(nodeA, lifeA), OwnerPartner: launch(nodeB, lifeB), Admitted: []record.UUID{id(nodeA), id(nodeB), id(nodeC)}}
	a.Volumes = []record.NormalVolume{{Replicas: a.Admitted}}
	four := a
	four.Admitted = append(slices.Clone(a.Admitted), id(9))
	for _, c := range []struct {
		a    record.NormalAuthority
		lost byte
		want []string
	}{{a, nodeB, nil}, {a, nodeC, nil}, {a, 9, []string{BlockLostNotB}}, {four, nodeB, nil}, {four, nodeC, nil}, {four, 9, []string{BlockLostNotB}}} {
		var l lines
		l.ownerStays(Command{LostNode: id(c.lost), OwnerStays: true}, c.a, a.Sequencer)
		if got := names(&Refused{Lines: l}); !slices.Equal(got, c.want) {
			t.Errorf("node %d of %d: %v, want %v", c.lost, len(c.a.Admitted), got, c.want)
		}
	}
}

// S4 of such an attempt takes no word about the clients of a sequencer, and what is not proven yet can pass.
func TestEquivalentsBesideAnOwnerThatStays(t *testing.T) {
	s := withoutB(t)
	s.OwnerStays, s.Excluded, s.Missing = true, []record.Launch{s.Authority.OwnerPartner}, []record.Launch{s.Authority.OwnerPartner}
	_, err := Equivalents(true, func(context.Context, Survey) (survey.KeptWord, error) { panic("asked what B kept") })(t.Context(), s)
	var p *passing
	if !errors.As(err, &p) || !errors.Is(err, survey.ErrNotProven) {
		t.Fatal(err)
	}
}

// A node that was away since the takeover that made the authority has no launch in it, so there is no end that a successor could stand on. That is
// said before anything is stopped.
func TestALostNodeThatNeverJoined(t *testing.T) {
	joined := []fence.Domain{{Key: fence.Key{Launch: launch(nodeA, lifeA)}}, {Key: fence.Key{Launch: launch(nodeB, lifeB)}}}
	c := &Controller{cfg: Config{Close: &CloseConfig{Exclusion: &Exclusion{Domains: func(context.Context, record.NormalAuthority, [2]record.Launch) ([]fence.Domain, error) {
		return joined, nil
	}}}}}
	for lost, want := range map[byte][]string{nodeB: nil, nodeC: {BlockNeverJoined}} {
		var l lines
		c.ranOnce(t.Context(), &l, id(lost), seen{})
		if got := names(&Refused{Lines: l}); !slices.Equal(got, want) {
			t.Errorf("node %d: %v", lost, got)
		}
	}
}
