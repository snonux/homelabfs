package nativesuite

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Independent review of task m15: attacks on the part upgrade. Each test says what ought to
// hold; "(Holds.)" marks those that found nothing.

func reviewM15Not(t *testing.T, name, word string, s *story) {
	t.Helper()
	if v := Judge(Extra[0], s.p, goodServices()); v.Word == word {
		t.Errorf("%s: %s %q", name, v.Word, v.Why)
	}
}

func reviewM15Is(t *testing.T, name, word string, s *story) {
	t.Helper()
	if v := Judge(Extra[0], s.p, goodServices()); v.Word != word {
		t.Errorf("%s: %s %q, want %s", name, v.Word, v.Why, word)
	}
}

func reviewM15Probe(s *story) int {
	return slices.IndexFunc(s.p.Nodes[2].Events, func(e Event) bool { return e.What == "probe" })
}

// A record that was not fetched is no fault of the program: whoever refused the greeting, or
// sent it, is then unknown. The run was good, so it has to be INCONCLUSIVE, not FAILED.
func TestReviewM15AMissingRecordIsNoFault(t *testing.T) {
	for n, name := range []string{"A, that refused", "B", "C, that greeted"} {
		s := goodUpgrade()
		s.p.Nodes[n] = NodeRecord{}
		reviewM15Is(t, "no record of "+name, Inconclusive, s)
	}
}

// ssh was lost during the probe: A refused and wrote it down, C's own line is not there. Nobody
// can know more, and nothing is wrong.
func TestReviewM15NoAnswerDuringTheProbe(t *testing.T) {
	s := goodUpgrade()
	s.p.Outcome = Outcome{"no-answer", "guest 2, tool probe: timeout"}
	end := s.p.Nodes[2].Events[reviewM15Probe(s)].T
	for n := range s.p.Nodes {
		r := &s.p.Nodes[n]
		r.Events = slices.DeleteFunc(r.Events, func(e Event) bool { return e.What == "probe" || e.T.After(end) })
		r.Refusals, r.Frames = nil, nil
	}
	reviewM15Is(t, "no answer during the probe", Inconclusive, s)
}

// A run that lost ssh in an early step. (Holds.)
func TestReviewM15NoAnswerInAStep(t *testing.T) {
	s := goodUpgrade()
	s.p.Outcome = Outcome{"no-answer", "guest 1: timeout"}
	for n := range s.p.Nodes {
		r := &s.p.Nodes[n]
		from, _ := r.stage("new-B-C")
		r.Events = slices.DeleteFunc(r.Events, func(e Event) bool { return e.T.After(from.from) })
		r.Samples, r.Ready, r.Seeds = r.Samples[:2], r.Ready[:2], r.Seeds[:3]
		r.Refusals, r.Refused, r.Frames = nil, nil, nil
	}
	reviewM15Is(t, "no answer in new-B-C", Inconclusive, s)
}

// The refusal has to be of what was spoiled. These two texts carry the wanted word and are about
// something else: closure-v3 is refused before any file is looked at (the text is what the real
// daemon said over a copy with that folder), the others name a file that nobody spoiled.
func TestReviewM15RefusedForWhatNobodySpoiled(t *testing.T) {
	const closure = "homelabfs: version inventory: UNSUPPORTED_VERSION: closure checkpoint inventory unavailable"
	for name, c := range map[string]struct {
		at   int
		text string
	}{
		"cluster-format, closure":      {0, closure},
		"journal-format, closure":      {1, closure},
		"cluster-format, an old frame": {0, "homelabfs: version inventory: normal-journal/origin-v3/x/s1.hfsn S6 family=3 version=4.0 UNSUPPORTED_VERSION: frame 0: journal format 3: normal version"},
		"journal-format, cluster.json": {1, "homelabfs: version inventory: cluster.json S27 family=0 version=2.0 UNSUPPORTED_VERSION: control binding version 2"},
	} {
		s := goodUpgrade()
		s.p.Nodes[1].Refusals[c.at].Text = c.text
		reviewM15Not(t, name, Held, s)
	}
}

// What the real daemon says in the three cases has to be enough, also after a repair. (Holds.)
func TestReviewM15TheRealTexts(t *testing.T) {
	s := goodUpgrade()
	for n := range s.p.Nodes {
		r := s.p.Nodes[n].Refusals
		r[0].Text = "homelabfs: version inventory: cluster.json S27 family=0 version=17.0 UNSUPPORTED_VERSION: control binding version 17"
		r[1].Text = "homelabfs: version inventory: normal-journal/origin-v3/c/v/g/k/e00000000000000000001/o/j/s00000000000000000001.hfsn S6 family=3 version=4.0 UNSUPPORTED_VERSION: frame 0: journal format 3: normal version"
		r[2].Text = "homelabfs: version inventory: normal-journal/origin-v3/c/v/g/k/e00000000000000000001/o/j/s00000000000000000001.hfsn S6 family=3 version=3.0 FOREIGN: frame 0 belongs to another stream"
	}
	reviewM15Is(t, "the real texts", Held, s)
}

// A refused B, a real peer, before C greeted it, and hung up on C's greeting without a word (as it
// does for a wrong identity). One line in the log is there, but not that of the greeting: its peer
// is of version 3, not 4. That is a fault twice, never HELD.
func TestReviewM15ARealPeersRefusalIsNotTheProbes(t *testing.T) {
	s := goodUpgrade()
	from, _ := s.p.Nodes[0].stage("all-new")
	s.p.Nodes[0].Refused = []versionRefusal{{Time: from.from.Add(100 * time.Millisecond), Outcome: "UNSUPPORTED_VERSION",
		Reason: "capability refused: feature sets differ (local 3:3.0/1, peer 3:3.0/3)"}}
	reviewM15Not(t, "a real peer was refused", Held, s)
}

// "A refuses it by that name and nothing else changes": all three lose READY at the greeting and
// get it back only after 40 s. That is far more than a blink, and the record shows it.
func TestReviewM15TheProbeTookReadyAway(t *testing.T) {
	s := goodUpgrade()
	probe := s.p.Nodes[2].Events[reviewM15Probe(s)].T
	for n := range s.p.Nodes {
		r := &s.p.Nodes[n]
		for i := range r.Events {
			if r.Events[i].T.After(probe) {
				r.Events[i].T = r.Events[i].T.Add(time.Minute)
			}
		}
		r.Ready = append(r.Ready, daemonLine{Time: probe.Add(time.Second), Ready: false}, daemonLine{Time: probe.Add(41 * time.Second), Ready: true})
	}
	reviewM15Not(t, "READY was away for 40 s after the greeting", Held, s)
}

// A step proves something only with a journal that is new in it: not the first one again, and none
// that all had before. (Seed and the driver's order make neither today; the judge ought not to lean on it.)
func TestReviewM15AStepWithoutANewJournal(t *testing.T) {
	s := goodUpgrade()
	for n := range s.p.Nodes {
		for k := range s.p.Nodes[n].Seeds {
			s.p.Nodes[n].Seeds[k] = s.p.Nodes[n].Seeds[0]
		}
	}
	reviewM15Not(t, "one journal for all steps", Held, s)

	s = goodUpgrade()
	for n := range s.p.Nodes {
		s.p.Nodes[n].Samples[0].Copies = s.p.Nodes[n].Samples[3].Copies
	}
	reviewM15Not(t, "all journals were delivered by the old builds", Held, s)
}

// Faults that have to be seen in each step and on each node. (Holds.)
func TestReviewM15FaultsInEveryStep(t *testing.T) {
	for k, stage := range upgradeStages {
		for n := range Nodes {
			s := goodUpgrade()
			s.p.Nodes[n].Samples[k].Converged = false
			reviewM15Is(t, stage.name+": not converged", Failed, s)
			s = goodUpgrade()
			s.p.Nodes[n].Ready[k].Ready = false
			reviewM15Is(t, stage.name+": not READY", Failed, s)
			s = goodUpgrade()
			s.p.Nodes[n].Refused = append(s.p.Nodes[n].Refused, versionRefusal{Time: s.p.Nodes[n].Ready[k].Time, Outcome: "CORRUPT"})
			reviewM15Is(t, stage.name+": a refused session", Failed, s)
		}
	}
	// A refusal of the right name in another step is not the probe's either.
	s := goodUpgrade()
	s.p.Nodes[0].Refused[0].Time = s.p.Nodes[0].Ready[0].Time
	reviewM15Is(t, "refused in all-old", Failed, s)
}

func reviewM15Refuse(t *testing.T, stub string) (Guest, []Refusal) {
	t.Helper()
	g := guests(t)[0]
	if err := g.Prepare("upgrade"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(g.control("upgrade"), "cluster.json"), []byte(`{"format_version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(g.Root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(g.bin("homelabfs"), []byte("#!/bin/sh\nroot=${3%/*}\n"+stub+"\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := g.Refuse(t.Context(), "upgrade")
	if err != nil || len(out) != len(refusals) {
		t.Fatalf("%+v %v", out, err)
	}
	return g, out
}

// What a refused start changes has to be on record, whatever it is: a file made, removed, emptied
// or changed in the control folder (holds), one beside it, a mode, and the same bytes written anew.
func TestReviewM15EveryChangeIsRecorded(t *testing.T) {
	for name, stub := range map[string]string{
		"made":         `: >"$root/control/new"`,
		"made, folder": `mkdir "$root/control/new"`,
		"removed":      `rm "$root/control/node.json"`,
		"emptied":      `: >"$root/control/node.json"`,
		"swapped":      `mv "$root/control/node.json" "$root/n"; ln -s "$root/n" "$root/control/node.json"`,
		"beside it":    `mkdir "$root/volume"; echo x >"$root/authority"`,
		"mode":         `chmod 644 "$root/control/node.json"`,
		"rewritten":    `cp "$root/control/node.json" "$root/n"; rm "$root/control/node.json"; mv "$root/n" "$root/control/node.json"; touch -d @1000000000 "$root/control/node.json"`,
	} {
		t.Run(name, func(t *testing.T) {
			_, out := reviewM15Refuse(t, stub)
			for _, r := range out {
				if len(r.Changed) == 0 {
					t.Errorf("%s: nothing changed, it says", r.Case)
				}
			}
		})
	}
}

// "The state itself is not touched": then the configuration of a spoiled start must not lead to
// anything of it.
func TestReviewM15TheConfigurationLeavesTheStateAlone(t *testing.T) {
	g, _ := reviewM15Refuse(t, "")
	for _, c := range refusals {
		raw, err := os.ReadFile(filepath.Join(g.Root, "state", c.name, "config.json"))
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(raw)) {
			if strings.Contains(line, g.state("upgrade")+"/") {
				t.Errorf("%s: %s", c.name, strings.TrimSpace(line))
			}
		}
	}
}

// The program and its arguments are what they were for the parts without a build. (Holds.)
func TestReviewM15OtherPartsRunAsBefore(t *testing.T) {
	g := guests(t)[1]
	want := []string{g.bin("homelabfs"), "replication-serve", "--config", g.config("delivery")}
	if got, err := g.daemon("delivery", ""); err != nil || !slices.Equal(got, want) {
		t.Errorf("%v %v", got, err)
	}
	if _, err := g.daemon("delivery", "newer"); err == nil {
		t.Error("an unknown build is taken")
	}
	for _, p := range Extra {
		if slices.ContainsFunc(Parts, func(q Part) bool { return q.Name == p.Name }) {
			t.Errorf("%s is twice there", p.Name)
		}
	}
}
