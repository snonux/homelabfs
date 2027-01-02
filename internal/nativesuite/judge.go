package nativesuite

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// The words of a part's verdict. None of them is PASS: a part is not its row,
// and nobody may read it as one.
const (
	Held         = "HELD"
	Failed       = "FAILED"
	Inconclusive = "INCONCLUSIVE"
	NotRun       = "NOT RUN"
)

// Part is a named piece of the matrix that can run without client I/O and
// without takeover. Check reads the record of one attempt.
type Part struct {
	Name  string
	Rows  []string
	Check func(*Check)
}

// Need is what a row still waits for.
type Need struct{ Task, What string }

// Row is a row of docs/Integration-tests.md. It is shown only if every part of
// it held, no Need is left, and Client finds no fault in the records of its
// parts. Client is nil for every row today. The task that brings client I/O
// writes the clients' own record beside the others (loadNode), sets Client and
// removes its Need; parts, driver and verdict lines stay as they are.
type Row struct {
	ID     string
	Needs  []Need
	Client func([]PartRecord) []string
}

var (
	clientIO = Need{"9d5", "client I/O through the core"}
	takeover = Need{"ad5", "takeover in the daemon"}
	heal     = Need{"1d5", "origins that go on after a heal"}
	fence    = Need{"7b5", "the fence run on the lab"}
	trim     = Need{"hb5", "the first real trim"}
)

// Rows are the rows of task 205 in the order of the matrix.
var Rows = []Row{
	{ID: "F01", Needs: []Need{clientIO, takeover, fence, heal}},
	{ID: "F02", Needs: []Need{clientIO, takeover, fence, heal}},
	{ID: "F04", Needs: []Need{clientIO, takeover}},
	{ID: "R01", Needs: []Need{clientIO, takeover}},
	{ID: "R02", Needs: []Need{clientIO, takeover}},
	{ID: "R03", Needs: []Need{clientIO, takeover}},
	{ID: "R04", Needs: []Need{clientIO, takeover}},
	{ID: "R05", Needs: []Need{clientIO, takeover}},
	{ID: "R06", Needs: []Need{clientIO, takeover}},
	{ID: "R07", Needs: []Need{clientIO, takeover}},
	{ID: "R08", Needs: []Need{clientIO, takeover}},
	{ID: "R09", Needs: []Need{clientIO, takeover}},
	{ID: "R10", Needs: []Need{takeover}},
	{ID: "D04", Needs: []Need{clientIO, trim}},
	{ID: "D05", Needs: []Need{clientIO, trim}},
}

// Parts are window 1, in its order. The driver has a function for each name.
var Parts = []Part{
	{"routes", nil, checkRoutes},
	{"etcd", []string{"F04"}, checkEtcd},
	{"sessions", nil, checkSessions},
	{"delivery", []string{"R05", "R09"}, checkDelivery},
	{"catch-up", []string{"R05", "D04"}, checkCatchUp},
	{"partition", []string{"F01", "R05", "D04"}, checkPartition},
	{"kill", []string{"R03"}, checkKill},
	{"pause", []string{"F02"}, checkPause},
}

// Check collects what a part's record says. A fail is a fault of the program
// under test. An unknown is only for what nobody can know: the fault was not
// proven, or a guest gave no record.
type Check struct {
	PartRecord
	Services       PartRecord // etcd and echo, which outlive a part
	fails, unknown []string
	missing        []string // guests without a record
	Notes          []string
	claimed        []int // lines of node 0's security log that a knock explains
}

func (c *Check) fail(format string, a ...any) { c.fails = append(c.fails, fmt.Sprintf(format, a...)) }
func (c *Check) unproven(format string, a ...any) {
	c.unknown = append(c.unknown, fmt.Sprintf(format, a...))
}
func (c *Check) note(format string, a ...any) { c.Notes = append(c.Notes, fmt.Sprintf(format, a...)) }

// Verdict is one part's.
type Verdict struct {
	Part   Part
	Word   string
	Why    []string
	Record PartRecord
}

// Judge gives the verdict of part from its record.
func Judge(part Part, record, services PartRecord) Verdict {
	v := Verdict{Part: part, Word: NotRun, Record: record}
	if !record.Run {
		return v
	}
	c := &Check{PartRecord: record, Services: services}
	for n, r := range c.Nodes {
		if !r.Present && strings.HasPrefix(part.Name, rowPart) {
			continue // the test judges there, and its log is the record
		}
		if !r.Present {
			c.missing = append(c.missing, fmt.Sprintf("node %d: no record was fetched", n))
			continue
		}
		c.processes(n, r, c.complete())
		if at, ok := r.lawless(); ok {
			c.fail("node %d was READY without an authority at %s", n, at.Format(time.TimeOnly))
		}
	}
	part.Check(c)
	if !c.complete() {
		v.Why = []string{"the part did not end, " + record.Outcome.Outcome + ": " + record.Why}
	}
	switch {
	case len(c.fails) > 0:
		v.Word = Failed
	case record.Outcome.Outcome == "no-answer" || len(c.unknown) > 0:
		v.Word = Inconclusive
	case !c.complete():
		v.Word = Failed // the driver had an answer, and it was not the wanted one
	case len(c.missing) > 0:
		v.Word = Inconclusive
	default:
		v.Word = Held
	}
	v.Why = slices.Concat(v.Why, c.fails, c.unknown, c.missing, c.Notes)
	return v
}

func (c *Check) complete() bool { return c.Outcome.Outcome == "complete" }

// absent reports what did not come about in a stage of node n. In a stage that
// the driver left behind that is a fault. In the last one of a part that did
// not end it is not: nobody waited to the end, and the driver's outcome says
// whether it stopped for a fault, for lack of an answer or for an unproven cut.
func (c *Check) absent(n int, stage, what string) {
	if !c.complete() && c.Nodes[n].last(stage) {
		c.note("node %d, %s: not yet: %s", n, stage, what)
		return
	}
	c.fail("node %d, %s: not seen: %s", n, stage, what)
}

// processes: whatever ends without our order, with an error, by a signal that we
// did not send, or only by force after a clean stop, is a fault, in every part. A
// start without an end tells nothing about how the process ended, or that it did.
// over says that all of them must have ended.
func (c *Check) processes(n int, r NodeRecord, over bool) {
	who := fmt.Sprintf("node %d", n)
	if r.Damaged != "" {
		c.unproven("%s: its record is damaged: %s", who, r.Damaged)
	}
	if slices.ContainsFunc(r.Events, func(e Event) bool { return e.Node != n }) {
		c.unproven("%s: its record is another node's", who)
	}
	var open, killed []string // processes without an end yet, and those that got our SIGKILL
	for _, e := range r.Events {
		if e.Name == Keyless {
			continue
		}
		ours := slices.Contains(killed, e.Name)
		switch e.What {
		case "start":
			if slices.Contains(open, e.Name) {
				c.unproven("%s: %s started again, and its end before is not on record", who, e.Name)
			} else {
				open = append(open, e.Name)
			}
		case "signal":
			if e.Signal == "KILL" {
				killed = append(killed, e.Name)
			}
		case "exit":
			is := func(name string) bool { return name == e.Name }
			open, killed = slices.DeleteFunc(open, is), slices.DeleteFunc(killed, is)
		}
		switch {
		case e.What == "exit" && !e.Asked:
			c.fail("%s: %s died by itself (status %d %s)", who, e.Name, e.Code, e.Signal)
		case e.What == "exit" && e.Signal != "" && (e.Signal != "killed" || !ours):
			c.fail("%s: %s was told to end, and a signal ended it: %s", who, e.Name, e.Signal)
		case e.What == "exit" && e.Signal == "" && e.Code != 0:
			c.fail("%s: %s ended with status %d", who, e.Name, e.Code)
		case e.What == "note" && strings.HasPrefix(e.Text, "does not end"):
			c.fail("%s: %s %s", who, e.Name, e.Text)
		case e.What == "note" && e.Name == "authority-install refused":
			c.fail("%s: %s: %s", who, e.Name, e.Text)
		}
	}
	if over {
		for _, name := range open {
			c.unproven("%s: the end of %s is not on record", who, name)
		}
	}
	for _, s := range r.Samples {
		if s.Stopped != "" {
			c.fail("%s: the delivery stopped: %s", who, s.Stopped)
			break
		}
	}
}

// span is the stage on node n. A stage that never began is no fault by itself:
// the driver's outcome says why it did not come to it.
func (c *Check) span(n int, stage string) (span, bool) {
	s, ok := c.Nodes[n].stage(stage)
	if !ok && c.Nodes[n].Present && c.complete() {
		c.unproven("node %d has no stage %s", n, stage)
	}
	return s, ok
}

// sees wants a sample of the stage that satisfies ok.
func (c *Check) sees(n int, stage, what string, ok func(Sample) bool) {
	s, begun := c.span(n, stage)
	if !begun {
		return
	}
	if after, seen := c.Nodes[n].first(s, ok); seen {
		c.note("node %d, %s: %s after %.0f s", n, stage, what, after.Seconds())
	} else {
		c.absent(n, stage, what)
	}
}

// blink is how long READY may be away when nothing is wrong: the transport ends a
// connection on which nothing was said for 30 s, and dials again within a second or
// two. So a READY that is lost for good in the last seconds of a stage is a note only.
const blink = 5 * time.Second

// ready: at the end of the stage node n was READY, but for a blink. Not READY has
// no such room: a daemon that a fault cuts off must not be READY at that moment.
func (c *Check) ready(n int, stage string, want bool) {
	s, begun := c.span(n, stage)
	if !begun {
		return
	}
	r := c.Nodes[n]
	is := r.ready(s.to)
	if want && !is && r.readySince(s.to.Add(-blink), s.to) {
		c.note("node %d, %s: READY was away for a moment at its end", n, stage)
		return
	}
	if is != want {
		c.absent(n, stage, fmt.Sprintf("READY %v at its end", want))
	}
}

func (c *Check) seeds() []Seed {
	var out []Seed
	for _, r := range c.Nodes {
		out = append(out, r.Seeds...)
	}
	return out
}

func (c *Check) delivered(n int, stage string) {
	c.sees(n, stage, "all it owes is delivered", func(s Sample) bool { return s.delivered(n, c.Nodes[n].Seeds) })
}

func (c *Check) allGood(stage string) {
	for n := range Nodes {
		c.delivered(n, stage)
		c.ready(n, stage, true)
	}
}

// frames: at the end every seeded journal is on all three disks, byte-equal, and
// no stream of the daemons' own is unreadable. A part that did not end may have
// delivered less, but nothing else.
func (c *Check) frames() {
	seeds := c.seeds()
	if len(seeds) < Nodes && c.complete() {
		c.unproven("fewer than %d seeded journals are known", Nodes)
	}
	for n, r := range c.Nodes {
		if !r.Present {
			continue
		}
		if len(r.Frames) == 0 {
			if !c.complete() {
				continue
			}
			c.unproven("node %d: its disk was not read", n)
			continue
		}
		if slices.ContainsFunc(r.Seeds, func(s Seed) bool { return s.Node != n }) {
			c.unproven("node %d: its record is another node's", n)
		} else if len(r.Seeds) == 0 && c.complete() {
			c.unproven("node %d: no seeded journal of its own is known", n)
		}
		for _, h := range r.Frames {
			if h.Err != "" {
				c.fail("node %d: a journal of node %d (%s): %s", n, h.Origin, h.Journal, h.Err)
			}
		}
		for _, s := range seeds {
			there := false
			for _, h := range r.Frames {
				if h.Origin != s.Node || h.Journal != s.Journal {
					continue
				}
				there = true
				if (c.complete() || h.Frames >= s.Frames) && (h.Frames != s.Frames || h.SHA256 != s.SHA256) {
					c.fail("node %d: journal %s of node %d has %d frames of %d, or other bytes", n, s.Journal, s.Node, h.Frames, s.Frames)
				}
			}
			if !there && c.complete() {
				c.fail("node %d: journal %s of node %d is not there", n, s.Journal, s.Node)
			}
		}
	}
	c.memory()
}

// memory is only noted: nothing says yet how much is too much.
func (c *Check) memory() {
	for n, r := range c.Nodes {
		most := 0
		for _, s := range r.Samples {
			most = max(most, s.RSS)
		}
		if most > 0 {
			c.note("node %d: the daemon held at most %d MiB", n, most>>10)
		}
	}
}

// reach: every echo that node n tried to get from peer in the stage came, or
// none did. Without a try nothing is proven.
func (c *Check) reach(n, peer int, stage string, want bool) {
	s, ok := c.span(n, stage)
	if !ok {
		return
	}
	tried := false
	for _, e := range c.Nodes[n].Events {
		if e.What == "reach" && e.Name == fmt.Sprint(peer) && s.holds(e.T) {
			tried = true
			if e.OK != want {
				c.unproven("node %d, %s: node %d answers: %v, want %v", n, stage, peer, e.OK, want)
			}
		}
	}
	if !tried {
		c.unproven("node %d, %s: nobody tried to reach node %d", n, stage, peer)
	}
}

func (c *Check) cut(a, b int, stage string, isCut bool) {
	c.reach(a, b, stage, !isCut)
	c.reach(b, a, stage, !isCut)
}

// --- the parts --------------------------------------------------------------

// settle is how long after a route change an answer may still be on its way.
const settle = 3 * time.Second

func checkRoutes(c *Check) {
	c.cut(0, 1, "open", false)
	c.cut(0, 1, "cut", true)
	c.cut(0, 1, "healed", false)
	open, ok := c.span(0, "open")
	cut, ok2 := c.span(0, "cut")
	if !ok || !ok2 {
		return
	}
	looks := func(s span) (in []StreamLook) {
		for _, l := range c.Nodes[0].Stream {
			if s.holds(l.T) {
				in = append(in, l)
			}
		}
		return in
	}
	if in := looks(open); len(in) == 0 || in[len(in)-1].Echoed == 0 {
		c.unproven("the open connection carried nothing before the cut")
	}
	// The last look at a connection that broke says so, and none follows.
	broke := slices.ContainsFunc(looks(cut), func(l StreamLook) bool { return l.Err != "" })
	cut.from = cut.from.Add(settle)
	switch in := looks(cut); {
	case len(in) > 0 && in[len(in)-1].Echoed > in[0].Echoed:
		c.fail("an open connection goes on over a blackhole route: %d answers came after the cut", in[len(in)-1].Echoed-in[0].Echoed)
	case len(in) < 2 && !broke:
		c.unproven("nobody looked twice at the open connection while the routes were there")
	default:
		c.note("the open connection carried nothing while the routes were there")
	}
}

func checkEtcd(c *Check) {
	for n, r := range c.Services.Nodes {
		if !r.Present {
			c.missing = append(c.missing, fmt.Sprintf("node %d: no record of its etcd was fetched", n))
			continue
		}
		c.processes(n, r, false) // they outlive the part
	}
	looks := map[string]EtcdLook{}
	for _, l := range c.Nodes[0].Etcd {
		looks[l.Stage] = l
		if len(l.Lost) > 0 {
			c.fail("etcd, %s: keys that it had acknowledged are gone: %v", l.Stage, l.Lost)
		}
	}
	for _, want := range []struct {
		stage string
		ok    bool
	}{{"three", true}, {"leader-killed", true}, {"two-killed", false}, {"healed", true}} {
		l, there := looks[want.stage]
		switch {
		case !there && c.complete():
			c.unproven("etcd was not asked in %s", want.stage)
		case there && l.OK != want.ok:
			c.fail("etcd, %s: write and read succeed: %v, want %v (%s)", want.stage, l.OK, want.ok, l.Err)
		}
	}
	first, second := looks["three"], looks["leader-killed"]
	if first.OK && second.OK && first.Leader == second.Leader {
		c.unproven("the killed member still leads: node %d", first.Leader)
	}
	kills := 0
	for _, r := range c.Services.Nodes {
		for _, e := range r.Events {
			if e.What == "exit" && e.Name == "etcd" && e.Asked && e.Signal == "killed" {
				kills++
			}
		}
	}
	if second.OK && kills < 2 {
		c.unproven("%d killed members are on record, want 2", kills)
	}
}

func checkSessions(c *Check) {
	for n, r := range c.Nodes {
		if s, ok := c.span(n, "no-authority"); ok && r.readySince(s.from, s.to) {
			c.fail("node %d was READY without an authority", n)
		}
		c.ready(n, "ready", true)
		c.sees(n, "ready", "the admin socket answers", func(s Sample) bool { return s.Err == "" })
	}
	c.memory()
}

func checkDelivery(c *Check) {
	c.allGood("first")
	c.allGood("second")
	c.frames()
}

func checkCatchUp(c *Check) {
	for _, n := range []int{0, 1} {
		c.sees(n, "without-C", "only node 2 misses its frames", func(s Sample) bool { return s.owes(n, 2, c.Nodes[n].Seeds) })
	}
	c.allGood("with-C")
	c.frames()
}

// checkPartition: A and C are cut from each other twice, before their first
// session and during an established one. B reaches both.
func checkPartition(c *Check) {
	c.cut(0, 2, "apart", true)
	c.sees(0, "apart", "only node 2 misses its frames", func(s Sample) bool { return s.owes(0, 2, c.Nodes[0].Seeds) })
	c.sees(2, "apart", "only node 0 misses its frames", func(s Sample) bool { return s.owes(2, 0, c.Nodes[2].Seeds) })
	c.delivered(1, "apart")
	c.cut(0, 2, "joined", false)
	c.allGood("joined")
	c.cut(0, 2, "cut-again", true)
	c.ready(2, "cut-again", false)
	c.cut(0, 2, "healed", false)
	c.allGood("healed")
	c.frames()
}

// killed: the daemon of node n was ended by our SIGKILL in the stage.
func (c *Check) killed(n int, stage string) {
	s, ok := c.span(n, stage)
	if ok && !slices.ContainsFunc(c.Nodes[n].Events, func(e Event) bool {
		return e.What == "exit" && e.Name == "daemon" && e.Asked && e.Signal == "killed" && s.holds(e.T)
	}) {
		c.unproven("node %d, %s: no SIGKILL of its daemon is on record", n, stage)
	}
}

func checkKill(c *Check) {
	c.killed(1, "killed")
	if s, ok := c.span(0, "killed"); ok {
		far := uint64(0)
		for _, v := range c.Nodes[0].Samples {
			for _, p := range v.Copies {
				if v.T.Before(s.to) && p.Replica == 1 && p.Origin == 0 {
					far = max(far, p.Through)
				}
			}
		}
		c.note("node 1 was known to hold %d frames of node 0's journal when it was gone", far)
	}
	for _, n := range []int{0, 2} {
		c.sees(n, "without-B", "the admin socket still answers", func(s Sample) bool { return s.Err == "" })
	}
	c.allGood("again")
	c.frames()
}

// frozen: the daemon of node n got our SIGSTOP in the stage, was asked while it stood,
// and gave no answer. The socket of a frozen daemon takes a question, and the answer
// comes once the daemon goes on: that is none of the frozen time.
func (c *Check) frozen(n int, stage string) {
	s, ok := c.span(n, stage)
	if !ok {
		return
	}
	r := c.Nodes[n]
	stop := slices.IndexFunc(r.Events, func(e Event) bool {
		return e.What == "signal" && e.Name == "daemon" && e.Signal == "STOP" && s.holds(e.T)
	})
	if stop < 0 {
		c.unproven("node %d was not frozen: no SIGSTOP of its daemon is on record", n)
		return
	}
	stood := span{r.Events[stop].T.Add(settle), s.to.Add(-adminWait)}
	if _, asked := r.first(stood, func(Sample) bool { return true }); !asked {
		c.unproven("nobody asked node %d's daemon while it was frozen", n)
	}
	if _, answered := r.first(stood, func(v Sample) bool { return v.Err == "" && v.Done.Before(s.to) }); answered {
		c.unproven("node %d was not frozen: its daemon still answered", n)
	}
}

// checkPause: A's daemon is frozen for longer than two timeouts of the
// transport, then goes on.
func checkPause(c *Check) {
	c.allGood("running")
	c.frozen(0, "paused")
	for _, n := range []int{1, 2} {
		c.ready(n, "paused", false)
	}
	c.allGood("resumed")
	c.frames()
}

// --- the report --------------------------------------------------------------

// Report judges the parts named in only, or all, and prints the lines. The
// status is 0 if every judged part held, 1 if one failed, else 4.
func Report(w io.Writer, dir string, only []string) (int, error) {
	parts := Parts
	if len(only) > 0 {
		parts = slices.Concat(Parts, Extra, Tests)
	}
	return reportOf(w, dir, only, parts, Rows)
}

func reportOf(w io.Writer, dir string, only []string, parts []Part, rows []Row) (int, error) {
	services, err := LoadPart(dir, Services)
	if err != nil {
		return 2, err
	}
	var verdicts []Verdict
	for _, p := range parts {
		if len(only) > 0 && !slices.Contains(only, p.Name) {
			continue
		}
		record, err := LoadPart(dir, p.Name)
		if err != nil {
			return 2, err
		}
		verdicts = append(verdicts, Judge(p, record, services))
	}
	if len(verdicts) == 0 {
		return 2, fmt.Errorf("no such part: %v", only)
	}
	return report(w, verdicts, rows, len(only) == 0), nil
}

func report(w io.Writer, verdicts []Verdict, rows []Row, whole bool) int {
	held, status := 0, 0
	for _, v := range verdicts {
		of := "a check of the method, part of no row"
		if len(v.Part.Rows) > 0 {
			of = "a part of " + strings.Join(v.Part.Rows, ", ") + ", not the row"
		}
		_, _ = fmt.Fprintf(w, "PART %s %s (%s)\n", v.Part.Name, v.Word, of)
		for _, why := range v.Why {
			_, _ = fmt.Fprintf(w, "  %s\n", why)
		}
		switch v.Word {
		case Held:
			held++
		case Failed:
			status = 1
		default:
			if status == 0 {
				status = 4
			}
		}
	}
	if !whole {
		return status
	}
	shown := 0
	for _, r := range rows {
		line, ok := rowLine(r, verdicts)
		if ok {
			shown++
		}
		_, _ = fmt.Fprintln(w, line)
	}
	_, _ = fmt.Fprintf(w, "SUITE %d of %d parts held, %d of %d rows shown\n", held, len(verdicts), shown, len(rows))
	return status
}

func rowLine(r Row, verdicts []Verdict) (string, bool) {
	var waits []string
	var records []PartRecord
	for _, v := range verdicts {
		if slices.Contains(v.Part.Rows, r.ID) {
			records = append(records, v.Record)
			if v.Word != Held {
				waits = append(waits, "part "+v.Part.Name+" "+strings.ToLower(v.Word))
			}
		}
	}
	if len(records) == 0 {
		waits = append(waits, "no part of it runs")
	}
	for _, n := range r.Needs {
		waits = append(waits, fmt.Sprintf("waits for %s (%s)", n.What, n.Task))
	}
	if r.Client == nil {
		waits = append(waits, "no client record is judged")
	} else {
		waits = append(waits, r.Client(records)...)
	}
	if len(waits) > 0 {
		return "ROW " + r.ID + " NOT SHOWN: " + strings.Join(waits, "; "), false
	}
	return "ROW " + r.ID + " SHOWN", true
}
