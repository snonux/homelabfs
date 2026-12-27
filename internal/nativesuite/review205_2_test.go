package nativesuite

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Second look of the independent review of task 205: attacks on the repairs.

// A record of another node, in the parts without a seed. (seen in delivery and catch-up now)
func TestReview205SecondARecordOfAnotherNodeWithoutSeeds(t *testing.T) {
	s := goodSessions()
	s.p.Nodes[1] = s.p.Nodes[0]
	review205Not(t, Held, "sessions", s.p, goodServices())
	services := goodServices()
	services.Nodes[1] = services.Nodes[0] // one killed member counts as two
	review205Not(t, Held, "etcd", goodEtcd().p, services)
}

// Nobody asked the frozen daemon in the time that counts, or HFS_NATIVE_HOLD left none.
func TestReview205SecondNobodyAskedTheFrozenDaemon(t *testing.T) {
	s := goodPause()
	paused, _ := s.p.Nodes[0].stage("paused")
	if _, asked := s.p.Nodes[0].first(paused, func(Sample) bool { return true }); asked {
		t.Fatal("the story changed")
	}
	review205Not(t, Held, "pause", s.p, goodServices())
}

// An answer in the first or the last seconds of the frozen time is left out, any other counts,
// also one that came late. (Holds.)
func TestReview205SecondAnswersWhileFrozen(t *testing.T) {
	for name, c := range map[string]struct {
		from, took time.Duration
		counts     bool
	}{
		"on its way at the stop":   {2 * time.Second, 0, false},
		"after it":                 {4 * time.Second, 0, true},
		"answered late":            {4 * time.Second, 2 * time.Second, true},
		"answered once it goes on": {60*time.Second - 2*time.Second, 3 * time.Second, false},
	} {
		s := goodPause()
		r := &s.p.Nodes[0]
		stop := slices.IndexFunc(r.Events, func(e Event) bool { return e.Signal == "STOP" })
		at := slices.IndexFunc(r.Events, func(e Event) bool { return e.Name == "resumed" })
		move := r.Events[stop].T.Add(time.Minute).Sub(r.Events[at].T)
		for n := range s.p.Nodes {
			v := &s.p.Nodes[n]
			from := v.Events[slices.IndexFunc(v.Events, func(e Event) bool { return e.Name == "resumed" })].T
			for i := range v.Events {
				if !v.Events[i].T.Before(from) {
					v.Events[i].T = v.Events[i].T.Add(move)
				}
			}
			for i := range v.Samples {
				if !v.Samples[i].T.Before(from) {
					v.Samples[i].T = v.Samples[i].T.Add(move)
				}
			}
			for i := range v.Ready {
				if !v.Ready[i].Time.Before(from) {
					v.Ready[i].Time = v.Ready[i].Time.Add(move)
				}
			}
		}
		asked := r.Events[stop].T.Add(c.from)
		r.Samples = append(r.Samples, Sample{T: asked, Done: asked.Add(c.took)})
		v := Judge(partNamed(t, "pause"), s.p, goodServices())
		if want := map[bool]string{true: Inconclusive, false: Held}[c.counts]; v.Word != want {
			t.Errorf("%s: %s, want %s: %q", name, v.Word, want, v.Why)
		}
	}
}

// READY of the lifetime after a kill, before anybody gave that one an authority: the note of the
// lifetime before does not excuse it. (Holds.)
func TestReview205SecondTheAuthorityOfTheLifetimeBefore(t *testing.T) {
	s := goodKill()
	r := &s.p.Nodes[1]
	last := -1
	for i, e := range r.Events {
		if e.Name == "authority-install" {
			last = i
		}
	}
	r.Events = slices.Delete(r.Events, last, last+1)
	if v := Judge(partNamed(t, "kill"), s.p, goodServices()); v.Word != Failed || !strings.Contains(strings.Join(v.Why, "\n"), "READY without an authority") {
		t.Errorf("%s %q", v.Word, v.Why)
	}
}

// Our SIGKILL excuses one end, of that process alone, and no other signal. (Holds.)
func TestReview205SecondOneKillExcusesOneEnd(t *testing.T) {
	spoil := map[string]func(*story){
		"the next lifetime": func(s *story) { e := s.p.Nodes[1].Events; e[len(e)-1].Signal = "killed" },
		"another process":   func(s *story) { s.end("exit", "observe", "killed", true, 1) },
		"another signal": func(s *story) {
			for i, e := range s.p.Nodes[1].Events {
				if e.Signal == "killed" {
					s.p.Nodes[1].Events[i].Signal = "aborted"
				}
			}
		},
	}
	for name, f := range spoil {
		s := goodKill()
		f(s)
		if v := Judge(partNamed(t, "kill"), s.p, goodServices()); v.Word != Failed {
			t.Errorf("%s: %s %q", name, v.Word, v.Why)
		}
	}
}

// orphan: the end of another part's process, of an earlier number and of another name counts for
// what it is, and a torn last line hides no process that a whole line names. (Holds.)
func TestReview205SecondOrphan(t *testing.T) {
	g := Guest{Root: guests(t)[0].Root}
	self := os.Getpid()
	put := func(part string, e Event) {
		t.Helper()
		if err := g.event(part, e); err != nil {
			t.Fatal(err)
		}
	}
	put("a", Event{What: "start", Name: "daemon", PID: self})
	put("b", Event{What: "exit", Name: "daemon", PID: self})
	put("a", Event{What: "exit", Name: "observe", PID: self})
	if err := g.gone("daemon"); err == nil {
		t.Error("another part's or another process's end counts")
	}
	f, err := os.OpenFile(filepath.Join(g.partDir("a"), "events.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("{\"what\":\"ex\n")
	_ = f.Close()
	if err := g.gone("daemon"); err == nil {
		t.Error("a damaged line hides the start")
	}
	put("a", Event{What: "exit", Name: "daemon", PID: self})
	if err := g.gone("daemon"); err != nil {
		t.Error(err)
	}
}
