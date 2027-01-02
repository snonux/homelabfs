package takeover

// The rules of a cold start (docs/spec/Takeover/21-a-node-that-comes-back.md, "The cold start"). The whole of it runs in
// daemoncli (TestOneCommandRunsAColdStart).

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// allCold is a world in which both nodes run in a later launch than the authority knows.
func allCold(w *world) (b, c record.Launch) {
	b, c = launch(nodeB, 77), launch(nodeC, 78)
	w.nodes[b.Node].facts.By, w.nodes[c.Node].facts.By = b, c
	return b, c
}

func (w *world) coldly() Command {
	cmd := w.command()
	cmd.OnB, cmd.Cold = false, true
	return cmd
}

// The present launches become the pair, B's node first, wherever the command is given. The trigger is in the log, in etcd and in each ask.
func TestAColdStartTakesThePresentLaunches(t *testing.T) {
	for _, atB := range []bool{true, false} {
		w := newWorld(t)
		b, c := allCold(w)
		self := c
		if atB {
			self = b
		}
		s := w.sit(self, newDisk(t, 1, vfs.Lose, vfs.Lose))
		var asked []transition.Trigger
		for _, n := range w.nodes {
			n.onAsk = func(r participant.Request) { asked = append(asked, r.Trigger) }
		}
		_, err := s.Start(t.Context(), w.command())
		if r := new(Refused); !errors.As(err, &r) || !slices.ContainsFunc(r.Lines, func(l Line) bool { return l.Needs == NeedsCold }) {
			t.Fatalf("without the word of the operator: %v", err)
		}
		a := s.start(w.coldly())
		if got := s.run(a); got != atD5 {
			t.Fatal(got)
		}
		all, err := s.asks.Attempts()
		if err != nil || len(all) != 1 || all[0].Found.Pair != [2]record.Launch{b, c} || all[0].Found.Trigger != transition.TriggerCold {
			t.Fatalf("%+v, %v", all, err)
		}
		if len(asked) != 4 || slices.ContainsFunc(asked, func(x transition.Trigger) bool { return x != transition.TriggerCold }) {
			t.Fatal(asked)
		}
	}
}

// A B that lives knows what no disk does, so the word is refused, at both nodes, and nothing is written.
func TestNoColdStartWhileBLives(t *testing.T) {
	for _, s := range []func(*world) *seat{(*world).atB, (*world).atC} {
		w := newWorld(t)
		at, before := s(w), w.etcd.SaveRevision().Revision()
		if a, err := at.Start(t.Context(), w.coldly()); a != nil || !slices.Contains(names(err), BlockNotCold) || w.etcd.SaveRevision().Revision() != before || len(w.asked) != 0 {
			t.Fatalf("%v, %v", a, err)
		}
	}
}

// Only the wait for a record that the broker may have is no refusal at a cold start. What C3 can never do is one as ever, and so is
// a launch that no join record names.
func TestWhatTheLookOfAColdStartLetsPass(t *testing.T) {
	missing := WaitFor(NoRecordedStop+"3", errors.New("an old launch"))
	for _, r := range []struct {
		what string
		cold bool
		look error
		told record.Launch
		want string
	}{
		{"a record that the broker may have", true, missing, record.Launch{}, ""},
		{"the same with B alive", false, missing, record.Launch{}, BlockCannotFence},
		{"another reason", true, WaitFor("new-command", errors.New("this very guest")), record.Launch{}, BlockCannotFence},
		{"a launch without a join record", true, missing, launch(nodeC, 40), BlockDiscovery},
	} {
		w, b := fenced(t)
		self, cmd := launch(nodeC, lifeC), w.command()
		if r.cold {
			_, self = allCold(w)
			cmd = w.coldly()
		}
		w.close.Exclusion.Look = func(context.Context, record.NormalAuthority, [2]record.Launch) error { return r.look }
		w.close.Exclusion.Domains = func(ctx context.Context, a record.NormalAuthority, pair [2]record.Launch) ([]fence.Domain, error) {
			return b.tells(ctx, a, pair)
		}
		if r.told.Node.Valid() {
			w.nodes[id(nodeC)].facts.Launches = append(w.nodes[id(nodeC)].facts.Launches, r.told)
		}
		_, err := w.sit(self, newDisk(t, 1, vfs.Lose, vfs.Lose)).Start(t.Context(), cmd)
		if got := names(err); r.want == "" && err != nil || r.want != "" && !slices.Contains(got, r.want) {
			t.Errorf("%s: %v", r.what, err)
		}
	}
}

// The word that no sequencer has clients counts at a cold start only, and only as long as the build gives it. Without it the attempt waits.
func TestEquivalentsOfAColdStart(t *testing.T) {
	for _, r := range []struct{ cold, word, over bool }{{true, true, true}, {true, false, false}, {false, true, false}, {false, false, false}} {
		d := surveyed3(t)
		self, cmd := launch(nodeC, lifeC), d.command()
		d.papers[id(nodeB)].noRAM = true
		d.close.Survey.Equivalents = func(ctx context.Context, s Survey) ([]selection.Equivalent, error) {
			s.Cold = r.cold
			return Equivalents(r.word, nil)(ctx, s)
		}
		s := d.sit(self, newDisk(t, 1, vfs.Lose, vfs.Lose))
		a := s.start(cmd)
		got := ""
		if r.over { // B lives in this world and denies the word, so the word was given
			got = s.stops(a)
		} else {
			got = s.waits(a)
		}
		if own := "(own-writes:" + launch(nodeA, lifeA).Incarnation.String() + ")"; r.over && got != "QUARANTINED"+own || !r.over && got != "WAITING"+own {
			t.Errorf("%+v: %s", r, got)
		}
	}
}

// Under an authority with transactions the word that no sequencer has clients is never taken, also at a cold start: a transaction is a
// work of the sequencer's own. There S4 rests on the set that B wrote, and nobody asks for that under another authority.
func TestEquivalentsWithTransactions(t *testing.T) {
	for _, r := range []struct {
		runs, cold bool
		kept       survey.KeptWord
		want       selection.OwnWrites // unknown is a wait
	}{
		{true, true, survey.KeptWord{}, selection.OwnUnknown},
		{true, false, survey.KeptWord{}, selection.OwnUnknown},
		{true, true, survey.KeptWord{Whole: true, Frames: 2}, selection.OwnKept},
		{true, false, survey.KeptWord{Whole: true}, selection.OwnKept},
		{false, true, survey.KeptWord{}, selection.OwnNone},
		{false, false, survey.KeptWord{}, selection.OwnUnknown},
	} {
		s, asked := withoutB(t), 0
		if s.Cold = r.cold; r.runs {
			s.Authority.ManifestSHA256 = record.RunsManifest()
		}
		out, err := Equivalents(true, func(context.Context, Survey) (survey.KeptWord, error) { asked++; return r.kept, nil })(t.Context(), s)
		if (asked > 0) != r.runs {
			t.Errorf("%+v: asked %d times for the set", r, asked)
		}
		if r.want == selection.OwnUnknown {
			if WaitReason(err) != "own-writes:"+s.Authority.Sequencer.Incarnation.String() {
				t.Errorf("%+v: %+v, %v", r, out, err)
			}
			continue
		}
		if err != nil || len(out) != 1 || out[0].Own != r.want {
			t.Errorf("%+v: %+v, %v", r, out, err)
		}
	}
	s := withoutB(t)
	s.Authority.ManifestSHA256 = record.RunsManifest()
	broken := errors.New("broken")
	if _, err := Equivalents(true, func(context.Context, Survey) (survey.KeptWord, error) { return survey.KeptWord{Whole: true}, broken })(t.Context(), s); !errors.Is(err, broken) {
		t.Error("a set that cannot be read is taken")
	}
}

// withoutB is what S4 has if A is gone, and B and C are other launches than under the authority.
func withoutB(t *testing.T) Survey {
	t.Helper()
	a := record.NormalAuthority{Sequencer: launch(nodeA, lifeA), OwnerPartner: launch(nodeB, lifeA), Admitted: []record.UUID{id(nodeA), id(nodeB), id(nodeC)}}
	s := Survey{Authority: a, Excluded: []record.Launch{a.Sequencer}, Missing: []record.Launch{a.Sequencer}}
	for _, l := range []record.Launch{launch(nodeB, lifeB), launch(nodeC, lifeC)} {
		s.Sets = append(s.Sets, survey.Set{Records: []record.OriginCloseReport{{Origin: l, Reporter: l, State: 3, LostRAM: true}}})
	}
	return s
}
