package nativesuite

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The independent review of task 205. Each test says what the judge or the tool ought to do;
// a red one is a finding.

func review205Not(t *testing.T, word, part string, p, services PartRecord) {
	t.Helper()
	if v := Judge(partNamed(t, part), p, services); v.Word == word {
		t.Errorf("%s is %s: %q", part, v.Word, v.Why)
	}
}

// A daemon has a start and no end, although the part is complete: its supervisor was gone, or
// the exit could not be written (the dataset has a quota, and a full one kills the daemon too).
func TestReview205AStartWithoutAnEnd(t *testing.T) {
	s := goodDelivery()
	r := &s.p.Nodes[1]
	last := len(r.Events) - 1
	if e := r.Events[last]; e.What != "exit" || e.Name != "daemon" {
		t.Fatalf("the story changed: %+v", e)
	}
	r.Events = r.Events[:last]
	review205Not(t, Held, "delivery", s.p, goodServices())
}

// The same end to end: `end` says that all is well, and `inspect` reads the journals of a daemon
// that runs.
func TestReview205NoSupervisorIsNoEnd(t *testing.T) {
	g := guests(t)[0]
	if err := g.Prepare("delivery"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Seed(t.Context(), "delivery", 1, 3); err != nil {
		t.Fatal(err)
	}
	if err := g.Start("delivery", "daemon", []string{"/bin/sleep", "60"}); err != nil {
		t.Fatal(err)
	}
	r, err := g.ask("daemon", "status")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(r.PID, syscall.SIGKILL) })
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(r.PID), "stat"))
	if err != nil {
		t.Skip(err)
	}
	parent, err := strconv.Atoi(strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))[1])
	if err != nil || parent <= 1 {
		t.Fatalf("parent %d %v", parent, err)
	}
	if err := syscall.Kill(parent, syscall.SIGKILL); err != nil { // the supervisor that this test started
		t.Fatal(err)
	}
	for range 100 {
		if _, err := g.ask("daemon", "status"); err != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(r.PID, 0); err != nil {
		t.Fatalf("the daemon does not run: %v", err)
	}
	if err := g.End("daemon"); err == nil {
		t.Error("end: no error, and the daemon runs")
	}
	if _, err := g.Inspect(t.Context(), "delivery"); err == nil {
		t.Error("inspect: no error, and the daemon runs")
	}
}

// A daemon that crashes, or that the kernel kills for memory, while it stops cleanly.
func TestReview205ACrashInACleanStop(t *testing.T) {
	for _, signal := range []string{"segmentation fault", "aborted", "bus error", "killed"} {
		s := goodDelivery()
		r := &s.p.Nodes[2]
		r.Events[len(r.Events)-1].Signal = signal
		r.Events[len(r.Events)-1].Code = -1
		review205Not(t, Held, "delivery", s.p, goodServices())
	}
}

// READY without an authority must not occur, at no moment of the stage.
func TestReview205ReadyWithoutAnAuthorityForAMoment(t *testing.T) {
	s := goodSessions()
	stage, _ := s.p.Nodes[1].stage("no-authority")
	s.p.Nodes[1].Ready = append([]daemonLine{{Time: stage.from.Add(2 * time.Second), Ready: true}, {Time: stage.from.Add(4 * time.Second)}}, s.p.Nodes[1].Ready...)
	review205Not(t, Held, "sessions", s.p, goodServices())
}

// The daemon before was killed while READY. The new one is two seconds old and was never READY.
func TestReview205READYOfTheLifetimeBeforeIsNoBlink(t *testing.T) {
	r := NodeRecord{Events: []Event{{T: at(0), What: "start", Name: "daemon"}, {T: at(98), What: "start", Name: "daemon"}},
		Ready: []daemonLine{{Time: at(5), Ready: true}}}
	if r.ready(at(100)) {
		t.Fatal("the plain look is wrong too")
	}
	if r.readySince(at(95), at(100)) {
		t.Error("readySince takes the READY of the killed daemon for the new one's")
	}
	s := goodKill()
	n := &s.p.Nodes[1]
	again, _ := n.stage("again")
	for i, e := range n.Events {
		if e.What == "start" && !e.T.Before(again.from) {
			n.Events[i].T = again.to.Add(-2 * time.Second)
		}
	}
	n.Ready = []daemonLine{{Time: at(12), Ready: true}} // of the lifetime that SIGKILL ended
	review205Not(t, Held, "kill", s.p, goodServices())
}

// Nobody looked at the open connection while the routes were there: nothing is shown.
func TestReview205RoutesWithoutALookDuringTheCut(t *testing.T) {
	s := goodRoutes()
	cut, _ := s.p.Nodes[0].stage("cut")
	s.p.Nodes[0].Stream = slices.DeleteFunc(s.p.Nodes[0].Stream, func(l StreamLook) bool { return cut.holds(l.T) })
	review205Not(t, Held, "routes", s.p, goodServices())
}

// The third member's record was not fetched: whether it died is unknown.
func TestReview205EtcdWithoutTheThirdMembersRecord(t *testing.T) {
	services := goodServices()
	services.Nodes[2] = NodeRecord{}
	review205Not(t, Held, "etcd", goodEtcd().p, services)
}

// The folder of node 1 has the record of node 0.
func TestReview205ARecordOfAnotherNode(t *testing.T) {
	for _, part := range []string{"delivery", "catch-up"} {
		s := good[part]()
		s.p.Nodes[1] = s.p.Nodes[0]
		review205Not(t, Held, part, s.p, goodServices())
	}
}

// The same journal twice on one disk, the second time with other bytes.
func TestReview205ASecondCopyWithOtherBytes(t *testing.T) {
	s := goodDelivery()
	other := s.p.Nodes[2].Frames[0]
	other.Frames, other.SHA256 = 4, "x"
	s.p.Nodes[2].Frames = append(s.p.Nodes[2].Frames, other)
	review205Not(t, Held, "delivery", s.p, goodServices())
}

// A look that began just before the stage ended waits for up to three seconds. The daemon goes on
// meanwhile, and its answer is noted at the time of the question. This is a good run.
func TestReview205ALookThatTheResumedDaemonAnswers(t *testing.T) {
	s := goodPause()
	r := &s.p.Nodes[0]
	resumed, _ := r.stage("resumed")
	r.Samples = append(r.Samples, Sample{T: resumed.from.Add(-time.Second), Converged: true})
	if v := Judge(partNamed(t, "pause"), s.p, goodServices()); v.Word != Held {
		t.Errorf("a good run is %s: %q", v.Word, v.Why)
	}
}

// That such a look exists: the socket of a stopped daemon takes the question, and the answer comes
// once it goes on, here after a second. The sample has the time of the question. (Holds.)
func TestReview205ALookIsNotedAtItsQuestion(t *testing.T) {
	g := guests(t)[0]
	t.Cleanup(func() { _ = g.EndAll() })
	if err := g.Prepare("pause"); err != nil {
		t.Fatal(err)
	}
	if err := g.Start("pause", "daemon", []string{"/bin/sleep", "60"}); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", g.admin("pause"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if err := os.Chmod(g.admin("pause"), 0o600); err != nil {
		t.Fatal(err)
	}
	resumed := time.Now().Add(time.Second)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		time.Sleep(time.Until(resumed))
		_, _ = c.Write([]byte(`{"version":1,"replication_lag":{"enabled":true,"converged":true,"disconnected":[],"entries":[]}}` + "\n"))
		_ = c.Close()
	}()
	if s := g.look(t.Context(), "pause"); s.Err != "" || !s.T.Before(resumed) {
		t.Errorf("the look: %+v, the daemon went on at %v", s, resumed)
	}
}

// A copy of the node's own stream, and a stream of another node in the own tree: both are faults
// of a receiver, and Inspect ought to name them.
func TestReview205StreamsInTheWrongTree(t *testing.T) {
	g := guests(t)
	for n := range 2 {
		if err := g[n].Prepare("delivery"); err != nil {
			t.Fatal(err)
		}
		if _, err := g[n].Seed(t.Context(), "delivery", 1, 3); err != nil {
			t.Fatal(err)
		}
	}
	base := g[0].journals("delivery")
	if err := os.CopyFS(filepath.Join(base, "replica-v3"), os.DirFS(filepath.Join(base, "origin-v3"))); err != nil {
		t.Fatal(err)
	}
	own, err := g[0].Inspect(t.Context(), "delivery")
	if err == nil && len(own) == 1 && own[0].Err == "" {
		t.Errorf("a copy of the node's own stream is not named: %+v", own)
	}
	if err := os.RemoveAll(filepath.Join(base, "replica-v3")); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(base, "origin-v3"), os.DirFS(filepath.Join(g[1].journals("delivery"), "origin-v3"))); err != nil {
		t.Fatal(err)
	}
	foreign, err := g[0].Inspect(t.Context(), "delivery")
	if err == nil && len(foreign) == 1 && foreign[0].Err == "" {
		t.Errorf("a stream of node 1 in node 0's own tree is not named: %+v", foreign)
	}
}

// Only the wrong tree has the copy: that must not count as a copy. (Holds.)
func TestReview205ACopyOnlyInTheWrongTreeIsMissing(t *testing.T) {
	g := guests(t)
	for n := range 2 {
		if err := g[n].Prepare("delivery"); err != nil {
			t.Fatal(err)
		}
	}
	seed, err := g[1].Seed(t.Context(), "delivery", 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(g[0].journals("delivery"), "origin-v3"), os.DirFS(filepath.Join(g[1].journals("delivery"), "origin-v3"))); err != nil {
		t.Fatal(err)
	}
	held, err := g[0].Inspect(t.Context(), "delivery")
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(held, func(h OnDisk) bool { return h.Journal == seed.Journal }) {
		t.Errorf("the wrong tree counts: %+v", held)
	}
}

// A part whose driver died, was cut off or gives a word that nobody knows is never held. (Holds.)
func TestReview205OnlyACompletePartIsHeld(t *testing.T) {
	for _, p := range Parts {
		for _, word := range []string{"", "no-answer", "failed", "COMPLETE", "passed"} {
			s := good[p.Name]()
			s.p.Outcome.Outcome = word
			review205Not(t, Held, p.Name, s.p, goodServices())
		}
		for n := range Nodes {
			s := good[p.Name]()
			s.p.Nodes[n] = NodeRecord{}
			review205Not(t, Held, p.Name, s.p, goodServices())
		}
	}
}
