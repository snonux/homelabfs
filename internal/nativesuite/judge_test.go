package nativesuite

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// story builds the record of a part on a clock of whole seconds.
type story struct {
	p   PartRecord
	now int
}

func at(sec int) time.Time { return time.Unix(1_800_000_000+int64(sec), 0).UTC() }

func newStory(name string) *story {
	s := &story{p: PartRecord{Name: name, Run: true, Outcome: Outcome{Outcome: "complete"}}}
	for n := range s.p.Nodes {
		s.p.Nodes[n].Present = true
	}
	return s
}

func (s *story) event(n int, e Event) {
	e.T, e.Node = at(s.now), n
	s.p.Nodes[n].Events = append(s.p.Nodes[n].Events, e)
}

func (s *story) stage(name string) {
	s.now += 10
	for n := range Nodes {
		s.event(n, Event{What: "stage", Name: name})
	}
	s.now++
}

func (s *story) born(nodes ...int) {
	for _, n := range nodes {
		s.event(n, Event{What: "start", Name: "daemon"})
	}
	s.now++
}

func (s *story) authority(nodes ...int) {
	for _, n := range nodes {
		s.event(n, Event{What: "note", Name: "authority-install"})
	}
}

func (s *story) daemons(nodes ...int) {
	s.born(nodes...)
	s.authority(nodes...)
}

// halt is the clean stop of these daemons, in a stage of its own.
func (s *story) halt(nodes ...int) {
	s.stage("ending")
	s.end("exit", "daemon", "", true, nodes...)
}

func (s *story) ready(ready bool, nodes ...int) {
	for _, n := range nodes {
		s.p.Nodes[n].Ready = append(s.p.Nodes[n].Ready, daemonLine{Time: at(s.now), Ready: ready})
	}
}

func seedOf(n int) Seed {
	return Seed{Node: n, Journal: fmt.Sprintf("journal-%d", n), Frames: 10, SHA256: fmt.Sprintf("hash-%d", n)}
}

func (s *story) seeds() {
	for n := range Nodes {
		s.p.Nodes[n].Seeds = []Seed{seedOf(n)}
	}
}

// lag gives node n a sample in which everybody but the nodes in without has its seed.
func (s *story) lag(n int, without ...int) {
	v := Sample{T: at(s.now), Converged: len(without) == 0, RSS: 30 << 10}
	for r := range Nodes {
		c := Copy{Replica: r, Origin: n, Journal: seedOf(n).Journal, Through: 10, State: "CURRENT"}
		for _, w := range without {
			if w == r {
				c.Through, c.State = 0, "BEHIND"
			}
		}
		if r != n {
			v.Copies = append(v.Copies, c)
		}
	}
	s.p.Nodes[n].Samples = append(s.p.Nodes[n].Samples, v)
}

func (s *story) good() {
	for n := range Nodes {
		s.lag(n)
	}
	s.ready(true, 0, 1, 2)
}

func (s *story) disks() {
	for n := range Nodes {
		for o := range Nodes {
			s.p.Nodes[n].Frames = append(s.p.Nodes[n].Frames, OnDisk{Origin: o, Journal: seedOf(o).Journal, Frames: 10, SHA256: seedOf(o).SHA256})
		}
	}
}

func (s *story) reach(a, b int, ok bool) {
	s.event(a, Event{What: "reach", Name: fmt.Sprint(b), OK: ok})
	s.event(b, Event{What: "reach", Name: fmt.Sprint(a), OK: ok})
}

func (s *story) end(what, name, signal string, asked bool, nodes ...int) {
	for _, n := range nodes {
		s.event(n, Event{What: what, Name: name, Signal: signal, Asked: asked})
	}
}

func goodRoutes() *story {
	s := newStory("routes")
	echoed := func(v uint64) {
		s.p.Nodes[0].Stream = append(s.p.Nodes[0].Stream, StreamLook{T: at(s.now), Echoed: v})
	}
	s.stage("open")
	s.reach(0, 1, true)
	echoed(5)
	s.stage("cut")
	s.reach(0, 1, false)
	echoed(9) // still on its way when the route came
	s.now += 4
	echoed(9)
	s.now += 5
	echoed(9)
	s.stage("healed")
	s.reach(0, 1, true)
	echoed(30)
	return s
}

func goodSessions() *story {
	s := newStory("sessions")
	s.born(0, 1, 2)
	s.stage("no-authority")
	s.stage("ready")
	s.authority(0, 1, 2)
	s.good()
	s.halt(0, 1, 2)
	s.ready(false, 0, 1, 2)
	return s
}

func goodDelivery() *story {
	s := newStory("delivery")
	s.seeds()
	for _, name := range []string{"first", "second"} {
		s.stage(name)
		s.daemons(0, 1, 2)
		s.good()
		s.halt(0, 1, 2)
	}
	s.disks()
	return s
}

func goodCatchUp() *story {
	s := newStory("catch-up")
	s.seeds()
	s.stage("without-C")
	s.daemons(0, 1)
	s.lag(0, 2)
	s.lag(1, 2)
	s.stage("with-C")
	s.daemons(2)
	s.good()
	s.halt(0, 1, 2)
	s.disks()
	return s
}

func goodPartition() *story {
	s := newStory("partition")
	s.seeds()
	s.stage("apart")
	s.reach(0, 2, false)
	s.daemons(0, 1, 2)
	s.lag(0, 2)
	s.lag(1)
	s.lag(2, 0)
	s.stage("joined")
	s.reach(0, 2, true)
	s.good()
	s.stage("cut-again")
	s.reach(0, 2, false)
	s.ready(false, 0, 2)
	s.stage("healed")
	s.reach(0, 2, true)
	s.good()
	s.halt(0, 1, 2)
	s.disks()
	return s
}

func goodKill() *story {
	s := newStory("kill")
	s.seeds()
	s.stage("whole")
	s.daemons(0, 1, 2)
	s.lag(0, 1)
	s.stage("killed")
	s.end("signal", "daemon", "KILL", false, 1)
	s.end("exit", "daemon", "killed", true, 1)
	s.stage("without-B")
	s.lag(0, 1)
	s.lag(2, 1)
	s.halt(0, 2)
	s.stage("again")
	s.daemons(0, 1, 2)
	s.good()
	s.halt(0, 1, 2)
	s.disks()
	return s
}

func goodPause() *story {
	s := newStory("pause")
	s.seeds()
	s.stage("running")
	s.daemons(0, 1, 2)
	s.good()
	s.stage("paused")
	s.end("signal", "daemon", "STOP", false, 0)
	s.ready(false, 1, 2)
	s.now += 5
	s.p.Nodes[0].Samples = append(s.p.Nodes[0].Samples, Sample{T: at(s.now), Done: at(s.now + 3), Err: "timeout"})
	s.stage("resumed")
	s.good()
	s.halt(0, 1, 2)
	s.disks()
	return s
}

func goodEtcd() *story {
	s := newStory("etcd")
	s.stage("etcd")
	s.p.Nodes[0].Etcd = []EtcdLook{{Stage: "three", Leader: 0, OK: true}, {Stage: "leader-killed", Leader: 1, OK: true}, {Stage: "two-killed"}, {Stage: "healed", Leader: 2, OK: true}}
	return s
}

func goodServices() PartRecord {
	s := newStory(Services)
	for n := range Nodes {
		s.event(n, Event{What: "start", Name: "etcd"})
	}
	s.end("signal", "etcd", "KILL", false, 0, 1)
	s.end("exit", "etcd", "killed", true, 0, 1)
	for n := range 2 {
		s.event(n, Event{What: "start", Name: "etcd"})
	}
	return s.p
}

var good = map[string]func() *story{"routes": goodRoutes, "etcd": goodEtcd, "sessions": goodSessions, "delivery": goodDelivery,
	"catch-up": goodCatchUp, "partition": goodPartition, "kill": goodKill, "pause": goodPause}

func partNamed(t *testing.T, name string) Part {
	t.Helper()
	for _, p := range Parts {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("no part %s", name)
	return Part{}
}

func TestJudgeHoldsWhatIsGood(t *testing.T) {
	for _, p := range Parts {
		if v := Judge(p, good[p.Name]().p, goodServices()); v.Word != Held {
			t.Errorf("%s: %s %q", p.Name, v.Word, v.Why)
		}
	}
}

func TestJudgeFaults(t *testing.T) {
	last := func(n int) func(*story) *Sample {
		return func(s *story) *Sample { r := &s.p.Nodes[n]; return &r.Samples[len(r.Samples)-1] }
	}
	for _, c := range []struct {
		name, part string
		spoil      func(*story)
		word, why  string
	}{
		{"open connection goes on", "routes", func(s *story) { s.p.Nodes[0].Stream[3].Echoed = 12 }, Failed, "goes on over a blackhole route"},
		{"cut is not proven", "routes", func(s *story) { s.p.Nodes[1].Events[3].OK = true }, Inconclusive, "node 0 answers: true, want false"},
		{"nobody tried", "partition", func(s *story) { drop(s, 2, "reach") }, Inconclusive, "nobody tried to reach node 0"},
		{"key lost", "etcd", func(s *story) { s.p.Nodes[0].Etcd[3].Lost = []string{"k"} }, Failed, "keys that it had acknowledged are gone"},
		{"writes without a quorum", "etcd", func(s *story) { s.p.Nodes[0].Etcd[2].OK = true }, Failed, "two-killed: write and read succeed: true"},
		{"same leader", "etcd", func(s *story) { s.p.Nodes[0].Etcd[1].Leader = 0 }, Inconclusive, "still leads"},
		{"ready without authority", "sessions", func(s *story) { s.now = 12; s.ready(true, 1) }, Failed, "READY without an authority"},
		{"daemon dies", "sessions", func(s *story) { s.end("exit", "daemon", "", false, 2) }, Failed, "daemon died by itself"},
		{"clean stop fails", "sessions", func(s *story) { s.event(1, Event{What: "exit", Name: "daemon", Code: 1, Asked: true}) }, Failed, "ended with status 1"},
		{"stop only by force", "delivery", func(s *story) {
			s.event(1, Event{What: "note", Name: "daemon", Text: "does not end 45s after SIGTERM"})
		}, Failed, "does not end"},
		{"not ready", "delivery", func(s *story) { s.p.Nodes[1].Ready = nil }, Failed, "node 1, first: not seen: READY true"},
		{"ready of the lifetime before", "delivery", func(s *story) { s.p.Nodes[1].Ready = s.p.Nodes[1].Ready[:1] }, Failed, "node 1, second: not seen: READY true"},
		{"ready went away before the end", "delivery", func(s *story) {
			s.p.Nodes[1].Ready = append(s.p.Nodes[1].Ready, daemonLine{Time: s.p.Nodes[1].Events[len(s.p.Nodes[1].Events)-2].T.Add(-blink - time.Second)})
		}, Failed, "node 1, second: not seen: READY true"},
		{"not delivered", "delivery", func(s *story) { last(0)(s).Copies[0].Through = 9 }, Failed, "node 0, second: not seen: all it owes"},
		{"delivery stopped", "delivery", func(s *story) { last(0)(s).Stopped = "sync failed" }, Failed, "the delivery stopped: sync failed"},
		{"frames missing", "catch-up", func(s *story) { s.p.Nodes[2].Frames[0].Frames = 9 }, Failed, "has 9 frames of 10"},
		{"other bytes", "catch-up", func(s *story) { s.p.Nodes[2].Frames[0].SHA256 = "x" }, Failed, "or other bytes"},
		{"journal missing", "catch-up", func(s *story) { s.p.Nodes[2].Frames = s.p.Nodes[2].Frames[1:] }, Failed, "is not there"},
		{"journal unreadable", "kill", func(s *story) { s.p.Nodes[1].Frames[1].Err = "torn" }, Failed, "(journal-1): torn"},
		{"C had it all along", "catch-up", func(s *story) { s.p.Nodes[0].Samples = s.p.Nodes[0].Samples[1:] }, Failed, "only node 2 misses"},
		{"ready through a cut", "partition", func(s *story) { s.p.Nodes[2].Ready = s.p.Nodes[2].Ready[:1] }, Failed, "cut-again: not seen: READY false"},
		{"no kill", "kill", func(s *story) { drop(s, 1, "exit") }, Inconclusive, "no SIGKILL"},
		{"A falls with B", "kill", func(s *story) { s.p.Nodes[0].Samples[1].Err = "refused" }, Failed, "without-B: not seen: the admin socket"},
		{"not frozen", "pause", func(s *story) { drop(s, 0, "signal") }, Inconclusive, "was not frozen"},
		{"a guest without a record", "delivery", func(s *story) { s.p.Nodes[2] = NodeRecord{} }, Inconclusive, "node 2: no record was fetched"},
		{"end not on record, then a start", "delivery", func(s *story) {
			r := &s.p.Nodes[1]
			at := slices.IndexFunc(r.Events, func(e Event) bool { return e.What == "exit" })
			r.Events = slices.Delete(r.Events, at, at+1)
		}, Inconclusive, "its end before is not on record"},
		{"ready before the authority", "delivery", func(s *story) {
			r := &s.p.Nodes[1]
			at := slices.IndexFunc(r.Events, func(e Event) bool { return e.Name == "authority-install" })
			r.Events[at].T = r.Events[at].T.Add(time.Second)
		}, Failed, "READY without an authority"},
		{"damaged record", "delivery", func(s *story) { s.p.Nodes[2].Damaged = "line 4" }, Inconclusive, "its record is damaged"},
		{"connection broke in the cut", "routes", func(s *story) {
			s.p.Nodes[0].Stream[1].Err = "reset"
			s.p.Nodes[0].Stream = slices.Delete(s.p.Nodes[0].Stream, 2, 4)
		}, Held, "carried nothing while"},
		{"answers while frozen", "pause", func(s *story) {
			paused, _ := s.p.Nodes[0].stage("paused")
			s.p.Nodes[0].Samples = append(s.p.Nodes[0].Samples, Sample{T: paused.from.Add(4 * time.Second)})
		}, Inconclusive, "its daemon still answered"},
		{"disk not read", "delivery", func(s *story) { s.p.Nodes[2].Frames = nil }, Inconclusive, "its disk was not read"},
	} {
		s := good[c.part]()
		c.spoil(s)
		v := Judge(partNamed(t, c.part), s.p, goodServices())
		if v.Word != c.word || !strings.Contains(strings.Join(v.Why, "\n"), c.why) {
			t.Errorf("%s: %s %q, want %s with %q", c.name, v.Word, v.Why, c.word, c.why)
		}
	}
}

// The transport drops a silent connection every 30 s and dials again, so READY blinks. That
// is no fault where READY is wanted, and it does not excuse a READY that has to be away.
func TestJudgeReadyMayBlink(t *testing.T) {
	s := goodDelivery()
	r := &s.p.Nodes[1]
	end := r.Events[len(r.Events)-2] // the stage "ending" of the second lifetime
	if end.Name != "ending" {
		t.Fatalf("the story changed: %+v", end)
	}
	r.Ready = append(r.Ready, daemonLine{Time: end.T.Add(-time.Second)})
	if v := Judge(partNamed(t, "delivery"), s.p, goodServices()); v.Word != Held || !strings.Contains(strings.Join(v.Why, "\n"), "READY was away for a moment") {
		t.Errorf("%s %q", v.Word, v.Why)
	}
	s = goodPause()
	r = &s.p.Nodes[1]
	resumed, _ := r.stage("resumed")
	r.Ready = append(r.Ready[:2:2], daemonLine{Time: resumed.from.Add(-time.Second), Ready: true}, r.Ready[2])
	if v := Judge(partNamed(t, "pause"), s.p, goodServices()); v.Word != Failed {
		t.Errorf("READY beside a frozen A: %s %q", v.Word, v.Why)
	}
}

func drop(s *story, n int, what string) {
	var kept []Event
	for _, e := range s.p.Nodes[n].Events {
		if e.What != what {
			kept = append(kept, e)
		}
	}
	s.p.Nodes[n].Events = kept
}

// A part that did not end: the driver's outcome decides, unless the record itself
// shows a fault or an unproven cut. What the last stage lacks is no fault.
func TestJudgeUnfinishedPart(t *testing.T) {
	half := func(outcome string) *story {
		s := newStory("partition")
		s.seeds()
		s.stage("apart")
		s.reach(0, 2, false)
		s.daemons(0, 1, 2)
		s.p.Outcome = Outcome{outcome, "a step"}
		return s
	}
	part := partNamed(t, "partition")
	judge := func(s *story) Verdict { return Judge(part, s.p, goodServices()) }
	if v := judge(half("no-answer")); v.Word != Inconclusive {
		t.Errorf("no answer: %s %q", v.Word, v.Why)
	}
	if v := judge(half("failed")); v.Word != Failed {
		t.Errorf("failed: %s %q", v.Word, v.Why)
	}
	s := half("no-answer")
	s.end("exit", "daemon", "", false, 0)
	if v := judge(s); v.Word != Failed {
		t.Errorf("a daemon died and then nobody answered: %s %q", v.Word, v.Why)
	}
	s = half("failed")
	s.p.Nodes[0].Events[1].OK = true
	if v := judge(s); v.Word != Inconclusive {
		t.Errorf("the cut was not there: %s %q", v.Word, v.Why)
	}
	s = half("failed")
	s.p.Nodes[1], s.p.Nodes[2] = NodeRecord{}, NodeRecord{}
	if v := judge(s); v.Word != Failed {
		t.Errorf("a refusal before the other guests did anything: %s %q", v.Word, v.Why)
	}
}

func write(t *testing.T, dir string, p PartRecord) {
	t.Helper()
	root := filepath.Join(dir, "parts", p.Name)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(root, "part.json"), p.Outcome); err != nil {
		t.Fatal(err)
	}
	for n, r := range p.Nodes {
		d := filepath.Join(root, fmt.Sprintf("node%d", n))
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, v := range r.Events {
			lineTo(t, filepath.Join(d, "events.jsonl"), v)
		}
		for _, v := range r.Samples {
			lineTo(t, filepath.Join(d, "observe.jsonl"), v)
		}
		for _, v := range r.Seeds {
			lineTo(t, filepath.Join(d, "seeds.jsonl"), v)
		}
		for _, v := range r.Etcd {
			lineTo(t, filepath.Join(d, "etcd.jsonl"), v)
		}
		for _, v := range r.Stream {
			lineTo(t, filepath.Join(d, "stream.jsonl"), v)
		}
		for _, v := range r.Ready {
			lineTo(t, filepath.Join(d, "daemon.log"), map[string]any{"time": v.Time, "msg": "replication READY changed", "ready": v.Ready})
		}
		if err := writeJSON(filepath.Join(d, "frames.json"), r.Frames); err != nil {
			t.Fatal(err)
		}
	}
}

func lineTo(t *testing.T, name string, v any) {
	t.Helper()
	if err := appendLine(name, v); err != nil {
		t.Fatal(err)
	}
}

// Every part holds, and still nothing in the report reads as a pass of a row.
func TestReportNeverPassesARow(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, goodServices())
	for _, p := range Parts {
		write(t, dir, good[p.Name]().p)
	}
	var out bytes.Buffer
	status, err := Report(&out, dir, nil)
	if err != nil || status != 0 {
		t.Fatalf("status %d, %v\n%s", status, err, &out)
	}
	text := out.String()
	if strings.Contains(text, "PASS") || !strings.HasSuffix(text, "SUITE 8 of 8 parts held, 0 of 15 rows shown\n") {
		t.Errorf("report:\n%s", text)
	}
	if n := strings.Count(text, " NOT SHOWN: "); n != len(Rows) {
		t.Errorf("%d rows are not shown, want %d", n, len(Rows))
	}
	if !strings.Contains(text, "PART partition HELD (a part of F01, R05, D04, not the row)\n") {
		t.Errorf("a part's line does not say that it is not the row:\n%s", text)
	}
}

func TestReportStatus(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, goodServices())
	var out bytes.Buffer
	if status, err := Report(&out, dir, []string{"pause"}); err != nil || status != 4 || !strings.HasPrefix(out.String(), "PART pause NOT RUN") {
		t.Errorf("nothing ran: %d %v %s", status, err, &out)
	}
	bad := goodPause()
	bad.end("exit", "daemon", "", false, 2)
	write(t, dir, bad.p)
	if status, err := Report(&out, dir, []string{"pause"}); err != nil || status != 1 {
		t.Errorf("a failed part: %d %v", status, err)
	}
	if _, err := Report(&out, dir, []string{"F01"}); err == nil {
		t.Error("a row is judged as a part")
	}
}

// What task 9d5 will do: a row with no Need left and a judge for the clients'
// record is shown by the same report, and only when its parts held.
func TestARowCanBeShownLater(t *testing.T) {
	var faults []string
	row := Row{ID: "R05", Client: func(r []PartRecord) []string {
		if len(r) != 1 || r[0].Name != "delivery" {
			t.Errorf("the clients' judge got %v", r)
		}
		return faults
	}}
	held := []Verdict{{Part: Part{Name: "delivery", Rows: []string{"R05"}}, Word: Held, Record: PartRecord{Name: "delivery"}}}
	if line, ok := rowLine(row, held); !ok || line != "ROW R05 SHOWN" {
		t.Errorf("%v %s", ok, line)
	}
	faults = []string{"an acknowledged write is gone"}
	if line, ok := rowLine(row, held); ok || !strings.Contains(line, faults[0]) {
		t.Errorf("%v %s", ok, line)
	}
	faults, held[0].Word = nil, Inconclusive
	if line, ok := rowLine(row, held); ok || !strings.Contains(line, "part delivery inconclusive") {
		t.Errorf("%v %s", ok, line)
	}
}
