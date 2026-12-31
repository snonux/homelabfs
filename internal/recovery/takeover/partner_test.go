package takeover

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// lostB is a world whose A lives and whose B does not.
func lostB(t *testing.T) (*world, Command) {
	t.Helper()
	w := newWorld(t)
	a := *w.nodes[id(nodeB)]
	a.facts.By = launch(nodeA, lifeA)
	w.nodes[id(nodeA)] = &a
	delete(w.nodes, id(nodeB))
	return w, Command{Volume: id(volume), LostNode: id(nodeB), Authority: w.hash, OwnerStays: true}
}

// A leads the attempt and becomes the first of the pair in its launch, C the second one. The trigger is in the log and in each ask.
func TestAnOwnerThatStaysAsksItselfAndC(t *testing.T) {
	w, cmd := lostB(t)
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
	if err != nil || len(all) != 1 || all[0].Found.Pair != [2]record.Launch{launch(nodeA, lifeA), launch(nodeC, lifeC)} || all[0].Found.Trigger != transition.TriggerReplace {
		t.Fatalf("%+v, %v", all, err)
	}
	if len(asked) != 4 || slices.ContainsFunc(asked, func(x transition.Trigger) bool { return x != transition.TriggerReplace }) {
		t.Fatal(asked)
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
		"C is named as lost":           {launch(nodeA, lifeA), func(_ *world, c *Command) { c.LostNode = id(nodeC) }, []string{BlockLostNotB}},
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

// An authority with transactions gets no new partner.
func TestNoNewPartnerBesideTransactions(t *testing.T) {
	var l lines
	a := record.NormalAuthority{Sequencer: launch(nodeA, lifeA), OwnerPartner: launch(nodeB, lifeB), ManifestSHA256: record.RunsManifest()}
	l.ownerStays(Command{LostNode: id(nodeB), OwnerStays: true}, a, a.Sequencer)
	if len(l) != 1 || l[0].Name != BlockTransaction {
		t.Fatal(l)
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
