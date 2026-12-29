package nativesuite

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

// Second look of the independent review of task m15: attacks on the repairs. "(Holds.)" marks
// those that found nothing.

// reviewM15Away takes READY of node n away for that long, from when after its first READY in
// all-new. Everything from the greeting on comes later by the same time, and a minute more.
func reviewM15Away(s *story, when, away time.Duration) {
	from, _ := s.p.Nodes[0].stage("all-new")
	var ready time.Time
	for _, l := range s.p.Nodes[0].Ready {
		if l.Ready && from.holds(l.Time) {
			ready = l.Time
		}
	}
	later := func(t *time.Time) {
		if t.After(ready) {
			*t = t.Add(when + away + time.Minute)
		}
	}
	for n := range s.p.Nodes {
		r := &s.p.Nodes[n]
		for i := range r.Events {
			later(&r.Events[i].T)
		}
		for i := range r.Samples {
			later(&r.Samples[i].T)
		}
		for i := range r.Refused {
			later(&r.Refused[i].Time)
		}
	}
	r := &s.p.Nodes[0]
	r.Ready = append(r.Ready, daemonLine{Time: ready.Add(when)}, daemonLine{Time: ready.Add(when + away), Ready: true})
}

// A slow VM: an idle session of A ends after 30 s, and its first redials fail (the daemon waits
// 1, 2, 4 s after them), so READY is back after 8 s. All that is over a whole minute before the
// greeting, and no other step or part minds it. It is not "around the greeting".
func TestReviewM15SecondReadyLostLongBeforeTheGreeting(t *testing.T) {
	s := goodUpgrade()
	reviewM15Away(s, 30*time.Second, 8*time.Second)
	reviewM15Is(t, "READY was away for 8 s, a minute before the greeting", Held, s)
}

// A blink at any time is none. (Holds.)
func TestReviewM15SecondABlink(t *testing.T) {
	s := goodUpgrade()
	reviewM15Away(s, 30*time.Second, 2*time.Second)
	reviewM15Is(t, "a blink", Held, s)
}

// READY that goes with the greeting and does not come back. (Holds.)
func TestReviewM15SecondReadyGoneForGood(t *testing.T) {
	for n := range Nodes {
		s := goodUpgrade()
		r := &s.p.Nodes[n]
		greeted, _ := r.stage("greeted")
		for i := range r.Events {
			if !r.Events[i].T.Before(greeted.to) {
				r.Events[i].T = r.Events[i].T.Add(time.Minute)
			}
		}
		r.Ready = append(r.Ready, daemonLine{Time: greeted.from})
		reviewM15Is(t, "READY is gone after the greeting", Failed, s)
	}
}

// The daemon has two ways to say that a journal is another volume's. The second one comes when a
// private file is first in the folder, as the anchor of a journal of more than 4096 frames is
// (a….anchor is before s….hfsn; HFS_NATIVE_FRAMES sets the number). Both are right.
func TestReviewM15SecondTheOtherWordsForForeign(t *testing.T) {
	s := goodUpgrade()
	s.p.Nodes[1].Refusals[2].Text = `homelabfs: version inventory: FOREIGN journal path "normal-journal/origin-v3/c/v/g/k/e00000000000000000001/o/j/a00000000000000000001.anchor"`
	reviewM15Is(t, "FOREIGN journal path", Held, s)
}

// Each text belongs to its own case. (Holds.)
func TestReviewM15SecondTextsOfAnotherCase(t *testing.T) {
	for at := range refusals {
		for from := range refusals {
			s := goodUpgrade()
			s.p.Nodes[2].Refusals[at].Text = s.p.Nodes[1].Refusals[from].Text
			want := Failed
			if at == from {
				want = Held
			}
			reviewM15Is(t, refusals[at].name+" with the text of "+refusals[from].name, want, s)
		}
	}
}

// Two records missing, a record missing beside a real fault, and lines of the log that are not
// the greeting's. (Holds.)
func TestReviewM15SecondWire(t *testing.T) {
	s := goodUpgrade()
	s.p.Nodes[0], s.p.Nodes[2] = NodeRecord{}, NodeRecord{}
	reviewM15Is(t, "A and C are missing", Inconclusive, s)

	real := versionRefusal{Outcome: "UNSUPPORTED_VERSION", Reason: "capability refused: feature sets differ (local 3:3.0/3, peer 3:3.0/1)"}
	for n := range Nodes {
		for gone := range Nodes {
			s = goodUpgrade()
			s.p.Nodes[gone] = NodeRecord{}
			want := Inconclusive
			if n != gone {
				real.Time = s.p.Nodes[n].Ready[3].Time
				s.p.Nodes[n].Refused = append(s.p.Nodes[n].Refused, real)
				want = Failed
			}
			reviewM15Is(t, "a real peer was refused, and a record is missing", want, s)
		}
	}

	s = goodUpgrade()
	s.p.Nodes[1].Refused = s.p.Nodes[0].Refused // nobody greeted B
	reviewM15Is(t, "B refused a later version", Failed, s)
	s = goodUpgrade()
	s.p.Nodes[0].Refused = append(s.p.Nodes[0].Refused, s.p.Nodes[0].Refused[0])
	reviewM15Not(t, "two refusals of one greeting", Held, s)
}

// The part ended, by a fault or without an answer, in the stage greeted: on A it has begun, on the
// others not. (Holds.)
func TestReviewM15SecondEndedWhileGreeted(t *testing.T) {
	for outcome, want := range map[string]string{"no-answer": Inconclusive, "failed": Failed} {
		s := goodUpgrade()
		s.p.Outcome = Outcome{outcome, "guest 1"}
		for n := range s.p.Nodes {
			r := &s.p.Nodes[n]
			greeted, _ := r.stage("greeted")
			r.Events = slices.DeleteFunc(r.Events, func(e Event) bool { return e.T.After(greeted.from) || n > 0 && e.Name == "greeted" })
			r.Samples, r.Refusals, r.Frames = r.Samples[:4], nil, nil
		}
		reviewM15Is(t, outcome, want, s)
	}
}

// The gate in the wrong place, and a build event of an older form. (Holds.)
func TestReviewM15SecondTheGate(t *testing.T) {
	for name, text := range map[string]string{"no arguments": "hash-old", "the gate": "hash-old replication-serve --version-gate"} {
		s := goodUpgrade()
		at := slices.IndexFunc(s.p.Nodes[0].Events, func(e Event) bool { return e.What == "build" })
		s.p.Nodes[0].Events[at].Text = text
		word := Held // the old build has nothing to say beside its hash
		if name == "the gate" {
			word = Inconclusive
		}
		reviewM15Is(t, "the old build, "+name, word, s)
	}
	s := goodUpgrade()
	at := slices.IndexFunc(s.p.Nodes[2].Events, func(e Event) bool { return e.What == "build" && e.Name == NewBuild })
	s.p.Nodes[2].Events[at].Text = "hash-new"
	reviewM15Not(t, "the new build without arguments", Held, s)
}

// A copy has the modes of the state under any umask, and is no change of the state. (Holds.)
func TestReviewM15SecondCopyTree(t *testing.T) {
	from := t.TempDir()
	if err := os.MkdirAll(filepath.Join(from, "a/b"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"a/r": 0o400, "a/b/w": 0o600, "x": 0o700, "g": 0o664} {
		if err := os.WriteFile(filepath.Join(from, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(from, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(from, 0o700); err != nil {
		t.Fatal(err)
	}
	before, err := treeHashes(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, mask := range []int{0, 0o22, 0o77} {
		to := filepath.Join(t.TempDir(), "control")
		old := syscall.Umask(mask)
		err := copyTree(to, from)
		syscall.Umask(old)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"", "a", "a/b", "a/r", "a/b/w", "x", "g"} {
			was, err := os.Stat(filepath.Join(from, name))
			is, err2 := os.Stat(filepath.Join(to, name))
			if err != nil || err2 != nil || was.Mode() != is.Mode() || !was.IsDir() && was.Size() != is.Size() {
				t.Errorf("umask %o, %q: %v %v %v %v", mask, name, was, is, err, err2)
			}
		}
	}
	after, err := treeHashes(from)
	if err != nil || len(before) != len(after) {
		t.Fatal(len(after), err)
	}
	for name := range before {
		if before[name] != after[name] {
			t.Errorf("%s: %s, then %s", name, before[name], after[name])
		}
	}
}

// What was made in the copy's own folder and taken away again changes only that folder's time, and
// its mode is its own as well. In every folder below it that is seen.
func TestReviewM15SecondTheTopFolder(t *testing.T) {
	for name, stub := range map[string]string{
		"control": `: >"$root/control/x"; rm "$root/control/x"`,
		"the top": `: >"$root/x"; rm "$root/x"`,
		"mode":    `chmod 755 "$root"`,
	} {
		t.Run(name, func(t *testing.T) {
			_, out := reviewM15Refuse(t, "sleep 0.02\n"+stub)
			for _, r := range out {
				if len(r.Changed) == 0 {
					t.Errorf("%s: nothing changed, it says", r.Case)
				}
			}
		})
	}
}
