package nativesuite

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/compat/inventory"
)

func goodUpgrade() *story {
	s := newStory("upgrade")
	all := []int{0, 1, 2}
	for k, stage := range upgradeStages {
		for n := range Nodes {
			seed := seedOf(n)
			seed.Journal += "-" + stage.name
			s.p.Nodes[n].Seeds = append(s.p.Nodes[n].Seeds, seed)
			for o := range Nodes {
				s.p.Nodes[o].Frames = append(s.p.Nodes[o].Frames, OnDisk{Origin: n, Journal: seed.Journal, Frames: seed.Frames, SHA256: seed.SHA256})
			}
		}
		s.stage(stage.name)
		for n := range Nodes {
			build := OldBuild
			if slices.Contains(stage.upgraded, n) {
				build = NewBuild
			}
			args := " replication-serve"
			if build == NewBuild {
				args += " --version-gate"
			}
			s.event(n, Event{What: "build", Name: build, Text: "hash-" + build + args})
		}
		s.daemons(all...)
		for n := range Nodes {
			v := Sample{T: at(s.now), Converged: true}
			for r := range Nodes {
				for _, seed := range s.p.Nodes[n].Seeds[:k+1] {
					if r != n {
						v.Copies = append(v.Copies, Copy{Replica: r, Origin: n, Journal: seed.Journal, Through: 10, State: "CURRENT"})
					}
				}
			}
			s.p.Nodes[n].Samples = append(s.p.Nodes[n].Samples, v)
		}
		s.ready(true, all...)
		if stage.name == "all-new" {
			s.now++
			s.event(2, Event{What: "probe", Name: "0", OK: true})
			s.p.Nodes[0].Refused = []versionRefusal{{Time: at(s.now), Outcome: "UNSUPPORTED_VERSION", Reason: "capability refused: disjoint family (local 3:3.0/3, peer 4:4.0/0)"}}
			s.stage("greeted")
			for n := range Nodes {
				v := s.p.Nodes[n].Samples[k]
				v.T = at(s.now)
				s.p.Nodes[n].Samples = append(s.p.Nodes[n].Samples, v)
			}
		}
		s.halt(all...)
	}
	for n := range Nodes {
		for i, text := range []string{"cluster.json S27 family=0 version=17.0 UNSUPPORTED_VERSION: control binding version 17",
			"normal-journal/origin-v3/x S6 family=3 version=4.0 UNSUPPORTED_VERSION: frame 0", "normal-journal/origin-v3/x S6 family=3 version=3.0 FOREIGN: frame 0"} {
			s.p.Nodes[n].Refusals = append(s.p.Nodes[n].Refusals, Refusal{Case: refusals[i].name, Ended: true, Code: 1, Text: "homelabfs: version inventory: " + text})
		}
	}
	return s
}

func TestJudgeUpgrade(t *testing.T) {
	for _, c := range []struct {
		name  string
		spoil func(*story)
		word  string
		why   string
	}{
		{"good", func(*story) {}, Held, "all it owes is delivered"},
		{"a new journal did not reach the old build", func(s *story) {
			v := &s.p.Nodes[2].Samples[1]
			v.Copies[len(v.Copies)-1].Through = 9
		}, Failed, "node 2, new-C: not seen: all it owes"},
		{"not ready beside the old build", func(s *story) { s.p.Nodes[0].Ready = slices.Delete(s.p.Nodes[0].Ready, 1, 2) }, Failed, "node 0, new-C: not seen: READY true"},
		{"C was not upgraded", func(s *story) {
			for i, e := range s.p.Nodes[2].Events {
				if e.What == "build" {
					s.p.Nodes[2].Events[i].Name = OldBuild
				}
			}
		}, Inconclusive, "the old build was started, not the new one"},
		{"which build is unknown", func(s *story) { drop(s, 1, "build") }, Inconclusive, "which build ran is not on record"},
		{"both builds are one", func(s *story) {
			for n := range Nodes {
				for i, e := range s.p.Nodes[n].Events {
					if e.What == "build" {
						_, args, _ := strings.Cut(e.Text, " ")
						s.p.Nodes[n].Events[i].Text = "same " + args
					}
				}
			}
		}, Inconclusive, "are the same program"},
		{"a step without a new journal", func(s *story) { s.p.Nodes[1].Seeds = s.p.Nodes[1].Seeds[:3] }, Inconclusive, "no journal of this step is known"},
		{"other bytes", func(s *story) { s.p.Nodes[1].Frames[0].SHA256 = "x" }, Failed, "or other bytes"},
		{"nobody probed", func(s *story) { drop(s, 2, "probe"); s.p.Nodes[0].Refused = nil }, Inconclusive, "nobody tried a later wire version"},
		{"the probe got an answer", func(s *story) {
			at := slices.IndexFunc(s.p.Nodes[2].Events, func(e Event) bool { return e.What == "probe" })
			s.p.Nodes[2].Events[at].OK = false
		}, Failed, "did not end a connection of a later wire version"},
		{"refused without a word", func(s *story) { s.p.Nodes[0].Refused = nil }, Failed, "log does not say that it refused"},
		{"old and new refuse each other", func(s *story) {
			s.p.Nodes[2].Refused = []versionRefusal{{Time: s.p.Nodes[0].Refused[0].Time, Outcome: "UNSUPPORTED_VERSION"}}
		}, Failed, "node 2 refused a session"},
		{"a spoiled state is taken", func(s *story) { s.p.Nodes[1].Refusals[0].Ended = false }, Failed, "was not refused"},
		{"refused for another reason", func(s *story) { s.p.Nodes[1].Refusals[1].Text = "version inventory: CORRUPT" }, Failed, "did not refuse what was spoiled"},
		{"the new build without its gate", func(s *story) {
			for i, e := range s.p.Nodes[2].Events {
				s.p.Nodes[2].Events[i].Text = strings.TrimSuffix(e.Text, " --version-gate")
			}
		}, Inconclusive, "the new build was started with"},
		{"not delivered after the greeting", func(s *story) { s.p.Nodes[1].Samples = s.p.Nodes[1].Samples[:4] }, Failed, "node 1, greeted: not seen: all it owes"},
		{"refused with status 0", func(s *story) { s.p.Nodes[1].Refusals[2].Code = 0 }, Failed, "ended with status 0"},
		{"the refusal rewrote a file", func(s *story) { s.p.Nodes[1].Refusals[1].Changed = []string{"/cluster.json"} }, Failed, "the refused start changed"},
		{"a case was not tried", func(s *story) { s.p.Nodes[0].Refusals = s.p.Nodes[0].Refusals[1:] }, Inconclusive, "cluster-format was not tried"},
	} {
		s := goodUpgrade()
		c.spoil(s)
		v := Judge(Extra[0], s.p, goodServices())
		if v.Word != c.word || !strings.Contains(strings.Join(v.Why, "\n"), c.why) {
			t.Errorf("%s: %s %q, want %s with %q", c.name, v.Word, v.Why, c.word, c.why)
		}
	}
}

// The extra part is judged when it is asked for, and is in no window's report.
func TestTheExtraPartIsNotInTheWindow(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, goodServices())
	var out strings.Builder
	if status, err := Report(&out, dir, []string{"upgrade"}); err != nil || status != 4 || !strings.HasPrefix(out.String(), "PART upgrade NOT RUN") {
		t.Errorf("%d %v %s", status, err, &out)
	}
	out.Reset()
	if _, err := Report(&out, dir, nil); err != nil || strings.Contains(out.String(), "upgrade") {
		t.Errorf("%v %s", err, &out)
	}
}

// What is spoiled is what the case says: a whole frame in a later version, not a torn one.
func TestTheSpoiledStatesAreOfALaterFormat(t *testing.T) {
	g := guests(t)[0]
	control := t.TempDir()
	if err := spoilJournalFormat(g, "upgrade", control); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(control, "normal-journal/origin-v3/*/*/*/*/*/*/*/*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("%v %v", files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	r := inventory.ClassifyFrame(inventory.V1|inventory.Normal3, raw)
	if r.Outcome != compat.OutcomeUnsupportedVersion || r.Major != 4 || int(binary.BigEndian.Uint32(raw[16:])) != len(raw) {
		t.Errorf("%+v", r)
	}
	name := filepath.Join(control, "cluster.json")
	if err := os.WriteFile(name, []byte(`{"format_version":1,"cluster_id":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := spoilClusterFormat(g, "", control); err != nil {
		t.Fatal(err)
	}
	if raw, err = os.ReadFile(name); err != nil || !strings.Contains(string(raw), `"format_version": 17`) || !strings.Contains(string(raw), `"cluster_id": "x"`) {
		t.Errorf("%s %v", raw, err)
	}
}

// Refuse sees a start that goes on, one that changes a file and one that is right.
func TestRefuseRecordsWhatHappened(t *testing.T) {
	g := guests(t)[0]
	if err := g.Prepare("upgrade"); err != nil {
		t.Fatal(err)
	}
	control := g.control("upgrade")
	if err := os.WriteFile(filepath.Join(control, "cluster.json"), []byte(`{"format_version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(g.Root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	stub := "#!/bin/sh\necho \"version inventory: $*\"\ncase $3 in *cluster-format*) echo x >>\"${3%/*}/control/node.json\" ;; esac\nexit 3\n"
	if err := os.WriteFile(g.bin("homelabfs"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	before, err := treeHashes(control)
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.Refuse(t.Context(), "upgrade")
	if err != nil || len(out) != len(refusals) {
		t.Fatalf("%+v %v", out, err)
	}
	for i, r := range out {
		if r.Case != refusals[i].name || !r.Ended || r.Code != 3 || !strings.Contains(r.Text, "--version-gate") {
			t.Errorf("%+v", r)
		}
		if changed := slices.Equal(r.Changed, []string{"./control/node.json"}); changed != (r.Case == "cluster-format") {
			t.Errorf("%s changed %v", r.Case, r.Changed)
		}
	}
	after, err := treeHashes(control)
	if err != nil || len(before) != len(after) || before["./node.json"] != after["./node.json"] {
		t.Errorf("the state itself changed: %v", err)
	}
	if kept, err := readLines[Refusal](filepath.Join(g.partDir("upgrade"), "refusals.jsonl")); err != nil || len(kept) != len(out) || time.Since(kept[0].T) > time.Minute {
		t.Errorf("%v %v", kept, err)
	}
}
