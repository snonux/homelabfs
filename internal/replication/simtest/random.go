package simtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/sim"
)

// SN07 bounded random-fault runner (Simulation.md "Random fault runner: seed
// record and minimised history"). One master seed derives labelled streams
// for the workload (sim.GenerateConcurrentPlan), the world's bus
// interleaving, the layout (rotation) and the fault schedule. A fault-free
// reference execution enumerates the bus events; the schedule picks faults
// keyed by event identity (label, link and per-link ordinal), never by a
// global step index. Every execution is fresh: the minimiser reruns the
// world rather than editing evidence offline.
//
// A random pass never fills a matrix cell; the deterministic suites stay
// authoritative.

const (
	// RecordFormat is the seed record format.
	RecordFormat = "homelabfs.sim-faults/1"
	// MinimizedFormat is the minimised-history format.
	MinimizedFormat = "homelabfs.sim-faults-min/1"
	// MaxFaults bounds one schedule.
	MaxFaults = 8
	// maxPlanCalls is GenerateConcurrentPlan's own bound.
	maxPlanCalls = 12
	// searchStates bounds the oracle, minimiseAttempts the stage-2 reruns.
	searchStates     = 500000
	minimiseAttempts = 128
	// runSteps is the world's quiescence budget per Run (bus.go).
	runSteps = 20000
)

// Verdicts of one run.
const (
	VerdictPass         = "PASS"
	VerdictFail         = "FAIL"
	VerdictBlocked      = "BLOCKED"
	VerdictInconclusive = "INCONCLUSIVE"
)

// Fault kinds the SN02 world can inject today (decided 2026-12-13, see
// Simulation.md): bus Hold (released at heal), Drop, Duplicate, a lost
// client reply (drop of PUBLISHED or A's REPLY), a crash of an origin
// machine (restarted and learned at heal) and a pause of A's ledger sync
// failpoint (resumed and flushed at heal).
const (
	FaultHold      = "hold"
	FaultDrop      = "drop"
	FaultDuplicate = "duplicate"
	FaultLostReply = "lost_reply"
	FaultCrash     = "crash"
	FaultPause     = "pause"
)

// faultKinds is the drawn alphabet in draw order.
var faultKinds = []string{FaultHold, FaultDrop, FaultDuplicate, FaultLostReply, FaultCrash, FaultPause}

// unrecovered are the kinds whose recovery needs runtimes the world lacks
// (retransmission, same-ID retry after a lost reply, R19 restart
// reconciliation): an unresolved call after one of them fired is BLOCKED.
var unrecovered = map[string]string{
	FaultDrop:      "no retransmission runtime",
	FaultLostReply: "no same-ID retry after a lost reply (R19)",
	FaultCrash:     "no origin restart reconciliation (R19)",
}

// families are the invariants every run checks.
var families = []string{"oracle:concurrent-history", "check:sequencer-errors", "check:harness", "progress:replies-after-heal"}

// FaultOptions selects one bounded run. Layout -1 draws the rotation from
// the layout stream. Dir is the run-owned output directory.
type FaultOptions struct {
	Seed   uint64
	Layout int
	Calls  int
	Faults int
	Dir    string
	Runner string

	plant  func(*sim.ConcurrentTrace) // test hook: a planted bug in the evidence
	only   string                     // test hook: restrict the alphabet to one kind
	noHeal bool                       // test hook: skip the heal phase
}

func (o FaultOptions) validate() error {
	switch {
	case o.Calls < 2 || o.Calls > maxPlanCalls:
		return fmt.Errorf("sim faults: calls %d outside 2..%d", o.Calls, maxPlanCalls)
	case o.Faults < 0 || o.Faults > MaxFaults:
		return fmt.Errorf("sim faults: faults %d outside 0..%d", o.Faults, MaxFaults)
	case o.Layout < -1 || o.Layout >= Rotations:
		return fmt.Errorf("sim faults: layout %d outside -1..%d", o.Layout, Rotations-1)
	case o.Dir == "":
		return errors.New("sim faults: no run-owned output directory")
	case o.only != "" && !slices.Contains(faultKinds, o.only):
		return fmt.Errorf("sim faults: unknown kind %q", o.only)
	}
	return nil
}

// FaultEntry is one scheduled fault: the event it fires on, its kind and
// target role. Fired reports whether the event occurred in this execution.
type FaultEntry struct {
	Event  string `json:"event"`
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Fired  bool   `json:"fired"`
}

// PlanCall is one workload call mapped onto the world: its attempt, origin
// role and intent.
type PlanCall struct {
	Attempt string `json:"attempt"`
	Node    string `json:"node"`
	Intent  Intent `json:"intent"`
}

// Check is one flagged harness or gate check.
type Check struct {
	Machine string `json:"machine"`
	Message string `json:"message"`
}

// FaultResult is the outcome of RunFaults: the verdict, its failure class
// (oracle, stuck or check:<name>; empty unless FAIL) and the record bytes.
type FaultResult struct {
	Verdict, Class, Reason string
	Record                 []byte
	Minimized              bool
}

// streamSeed derives one labelled stream's seed from the master seed.
func streamSeed(seed uint64, label string) uint64 {
	var b [8]byte
	_, _ = sim.NewRandom(seed, "sim-faults/"+label).Read(b[:])
	return binary.BigEndian.Uint64(b[:])
}

// draw returns a value in [0, n) from a labelled stream.
func draw(r *sim.Random, n int) int {
	var b [8]byte
	_, _ = r.Read(b[:])
	return int(binary.BigEndian.Uint64(b[:]) % uint64(n))
}

// RunFaults executes one bounded seeded run, writes seed-<seed>.json and
// trace-<seed>.json (and minimized-<seed>.json for a FAIL) to opt.Dir and
// returns the verdict. Errors are option or output errors, never verdicts.
func RunFaults(tb testing.TB, opt FaultOptions) (FaultResult, error) {
	if err := opt.validate(); err != nil {
		return FaultResult{}, err
	}
	if err := os.MkdirAll(opt.Dir, 0o755); err != nil {
		return FaultResult{}, err
	}
	r := newRun(tb, opt)
	out := r.execute(r.schedule, nil, nil)
	res := r.judge(out)
	rec, err := r.writeRun(out, res)
	if err != nil {
		return res, err
	}
	res.Record = rec
	if res.Verdict == VerdictFail {
		if err := r.minimise(res, rec); err != nil {
			return res, err
		}
		res.Minimized = true
	}
	return res, nil
}

// run is one seeded run's fixed inputs.
type run struct {
	tb       testing.TB
	opt      FaultOptions
	streams  map[string]uint64
	layout   int
	plan     []PlanCall
	schedule []FaultEntry
}

func newRun(tb testing.TB, opt FaultOptions) *run {
	r := &run{tb: tb, opt: opt, streams: map[string]uint64{}}
	for _, l := range []string{"plan", "bus", "faults", "layout"} {
		r.streams[l] = streamSeed(opt.Seed, l)
	}
	r.layout = opt.Layout
	if r.layout < 0 {
		r.layout = draw(sim.NewRandom(r.streams["layout"], "layout"), Rotations)
	}
	r.plan = r.workload()
	ref := r.execute(nil, nil, nil)
	r.schedule = r.drawSchedule(ref.events)
	return r
}

// workload maps a generated concurrent plan onto the world's origins C, D
// and E (index modulo three, the generator's own origin choice) and its
// file "f"; a generated rename becomes a create of its destination.
func (r *run) workload() []PlanCall {
	origins := make([]sim.ConcurrentOrigin, 3)
	for i := range origins {
		origins[i] = sim.ConcurrentOrigin{Node: sim.UUID(r.streams["plan"], fmt.Sprintf("origin/%d", i)), Incarnation: sim.UUID(r.streams["plan"], fmt.Sprintf("incarnation/%d", i))}
	}
	p, err := sim.GenerateConcurrentPlan(r.streams["plan"], r.opt.Calls, sim.UUID(r.streams["plan"], "volume"), origins)
	if err != nil {
		r.tb.Fatalf("sim faults: plan: %v", err)
	}
	nodes := []Node{NodeC, NodeD, NodeE}
	out := make([]PlanCall, len(p.Calls))
	for i, c := range p.Calls {
		in := Intent{Kind: c.Intent.Kind, Name: "f", Data: slices.Clone(c.Intent.Data), Offset: c.Intent.Offset, Size: c.Intent.Size, Mode: c.Intent.Mode}
		if c.Intent.Kind == "rename" {
			// G-09 glue resolves write, truncate and chmod to an object at
			// submit, while the oracle addresses them by path: a concurrent
			// rename of "f" would be unexplainable glue, so it becomes a
			// create of its destination name (Simulation.md, SN07).
			in = Intent{Kind: "create", Name: c.Intent.Destination.Name, Mode: 0o644}
		}
		out[i] = PlanCall{Attempt: c.Attempt, Node: nodes[i%len(nodes)].String(), Intent: in}
	}
	return out
}

// drawSchedule picks up to opt.Faults distinct reference events and a kind
// each event admits, from the faults stream.
func (r *run) drawSchedule(events []string) []FaultEntry {
	rnd := sim.NewRandom(r.streams["faults"], "schedule")
	var out []FaultEntry
	used := map[string]bool{}
	for tries := 0; len(out) < r.opt.Faults && tries < 8*MaxFaults && len(events) > 0; tries++ {
		ev := events[draw(rnd, len(events))]
		kinds := admits(ev, r.opt.only)
		if used[ev] || len(kinds) == 0 {
			continue
		}
		kind := kinds[draw(rnd, len(kinds))]
		used[ev] = true
		out = append(out, FaultEntry{Event: ev, Kind: kind, Target: faultTarget(ev, kind)})
	}
	return out
}

// busEvent splits "bus:<label>/<from>-><to>#<n>".
func busEvent(ev string) (label, from, to string) {
	rest := strings.TrimPrefix(ev, "bus:")
	label, link, _ := strings.Cut(rest, "/")
	link, _, _ = strings.Cut(link, "#")
	from, to, _ = strings.Cut(link, "->")
	return label, from, to
}

// admits lists the kinds an event admits: a lost reply only on PUBLISHED or
// A's REPLY, a crash only of a receiving origin machine (A and B restarts
// need R19), a pause on any event (A's ledger sync).
func admits(ev, only string) []string {
	label, _, to := busEvent(ev)
	var out []string
	for _, k := range faultKinds {
		ok := true
		switch k {
		case FaultLostReply:
			ok = label == "published" || label == "reply"
		case FaultCrash:
			ok = to == "C" || to == "D" || to == "E"
		}
		if ok && (only == "" || only == k) {
			out = append(out, k)
		}
	}
	return out
}

func faultTarget(ev, kind string) string {
	_, _, to := busEvent(ev)
	if kind == FaultPause {
		return "A/ledger-sync"
	}
	return to
}

// execution state of one fresh world.
type outcome struct {
	trace      sim.ConcurrentTrace
	events     []string
	fired      []bool
	checks     []Check
	abort      string
	unresolved []string
	crashed    bool
	grants     int
	states     uint64
	oracle     sim.ConcurrentReport
}

func roleOf(name string) Node {
	for i, n := range nodeNames {
		if n == name {
			return Node(i)
		}
	}
	return NodeA
}

// keep reports whether a name survives a minimiser's selection (nil keeps
// everything).
func keep(set map[string]bool, name string) bool { return set == nil || set[name] }

// execute runs one fresh world: submit the kept plan calls, run under the
// schedule, read, heal, run, read. A harness abort is captured, never
// propagated.
func (r *run) execute(schedule []FaultEntry, calls, reads map[string]bool) (out outcome) {
	rt := newRunTB(r.tb)
	defer rt.finish()
	inj := &injector{schedule: schedule, fired: make([]bool, len(schedule)), seen: map[*Message]bool{}, counts: map[string]int{}}
	var w *World
	defer func() {
		if p := recover(); p != nil {
			out.abort = fmt.Sprint(p)
		}
		out.events, out.fired, out.crashed = inj.events, inj.fired, len(inj.crashed) > 0
		if w != nil {
			r.collect(w, schedule, &out)
		}
	}()
	w = NewRotated(rt, r.streams["bus"], Rotate(r.layout))
	inj.w, inj.origins = w, initialOrigins(w)
	w.Bus.Fault(inj.apply)
	for _, c := range r.plan {
		if keep(calls, c.Attempt) {
			w.Submit(roleOf(c.Node), c.Attempt, c.Intent)
		}
	}
	w.Run()
	if keep(reads, "read:faulted") {
		w.History.Read("faulted")
	}
	if !r.opt.noHeal {
		inj.heal()
		w.Run()
	}
	if keep(reads, "read:final") {
		w.History.Read("final")
	}
	return out
}

func initialOrigins(w *World) [nodeCount]sim.ConcurrentOrigin {
	var o [nodeCount]sim.ConcurrentOrigin
	for i := range nodeCount {
		l := w.Launch(i)
		o[i] = sim.ConcurrentOrigin{Node: l.Node, Incarnation: l.Incarnation}
	}
	return o
}

// collect copies the evidence out of a world: the trace with the schedule
// as fault evidence (At is the schedule index plus one, never a time), the
// planted bug if any, flagged checks and unresolved calls.
func (r *run) collect(w *World, schedule []FaultEntry, out *outcome) {
	out.trace = w.History.Trace.Clone()
	origins := initialOrigins(w)
	out.trace.Faults = nil
	for i, f := range schedule {
		t := roleOf(f.Target)
		if f.Kind == FaultPause {
			t = NodeA
		}
		out.trace.Faults = append(out.trace.Faults, sim.ConcurrentFault{At: uint64(i + 1), Kind: f.Kind, Detail: f.Event, Origin: origins[t]})
	}
	if r.opt.plant != nil && len(out.trace.Reads) > 0 {
		r.opt.plant(&out.trace)
	}
	for _, err := range w.A.Errors {
		if out.crashed && strings.Contains(err.Error(), "simtest: no live lifetime") {
			continue // A's send to a crashed origin: the crash's effect, not a check
		}
		out.checks = append(out.checks, Check{Machine: "A/sequencer", Message: err.Error()})
	}
	for _, c := range out.trace.Calls {
		if c.Reply == nil {
			out.unresolved = append(out.unresolved, c.Attempt)
		}
	}
	out.grants = len(w.A.grants)
	out.oracle = sim.CheckConcurrentHistory(r.tb.Context(), out.trace.Clone(), sim.ConcurrentLimits{States: searchStates})
}

// injector applies the schedule to the closure's bus messages.
type injector struct {
	w        *World
	schedule []FaultEntry
	fired    []bool
	seen     map[*Message]bool
	counts   map[string]int
	events   []string
	origins  [nodeCount]sim.ConcurrentOrigin
	crashed  []Node
	paused   bool
}

// apply keys each first delivery attempt of an original message by label,
// link and per-link ordinal; bus copies and released messages pass.
func (inj *injector) apply(m *Message) Action {
	if m.Copy || inj.seen[m] {
		return Deliver
	}
	inj.seen[m] = true
	base := fmt.Sprintf("bus:%s/%s->%s", m.Label, m.From, m.To)
	inj.counts[base]++
	key := fmt.Sprintf("%s#%d", base, inj.counts[base])
	inj.events = append(inj.events, key)
	for i, f := range inj.schedule {
		if f.Event == key && !inj.fired[i] {
			inj.fired[i] = true
			return inj.fire(f, m)
		}
	}
	return Deliver
}

func (inj *injector) fire(f FaultEntry, m *Message) Action {
	switch f.Kind {
	case FaultHold:
		return Hold
	case FaultDrop, FaultLostReply:
		return Drop
	case FaultDuplicate:
		return Duplicate
	case FaultCrash:
		if n := m.To; !inj.w.machines[n].down {
			inj.w.Crash(n)
			inj.crashed = append(inj.crashed, n)
		}
	case FaultPause:
		inj.w.A.Ledger.Blocked, inj.paused = true, true
	}
	return Deliver
}

// heal opens nothing new: it clears faults, releases held messages,
// restarts and announces crashed origins and resumes A's ledger sync.
func (inj *injector) heal() {
	w := inj.w
	w.Bus.ClearFaults()
	w.Bus.Release(func(*Message) bool { return true })
	for _, n := range inj.crashed {
		w.Restart(n)
		w.Learn(n)
	}
	if inj.paused {
		w.A.Ledger.Blocked = false
		if err := w.A.Ledger.Flush(w.Ctx); err != nil {
			w.A.Errors = append(w.A.Errors, fmt.Errorf("ledger flush after pause: %w", err))
		}
	}
}

// judge classifies one outcome (Simulation.md "Verdict").
func (r *run) judge(out outcome) FaultResult {
	switch {
	case strings.Contains(out.abort, "bus did not quiesce"):
		return FaultResult{Verdict: VerdictFail, Class: "stuck", Reason: out.abort}
	case out.abort != "":
		return FaultResult{Verdict: VerdictFail, Class: "check:harness", Reason: out.abort}
	case len(out.checks) > 0:
		return FaultResult{Verdict: VerdictFail, Class: "check:sequencer-errors", Reason: out.checks[0].Message}
	}
	switch out.oracle.Verdict {
	case sim.ConcurrentFail:
		return FaultResult{Verdict: VerdictFail, Class: "oracle", Reason: out.oracle.Reason}
	case sim.ConcurrentInconclusive:
		return FaultResult{Verdict: VerdictInconclusive, Reason: out.oracle.Reason}
	}
	if len(out.unresolved) == 0 {
		return FaultResult{Verdict: VerdictPass}
	}
	if why := r.blockedBy(out); why != "" {
		return FaultResult{Verdict: VerdictBlocked, Reason: fmt.Sprintf("%s unresolved after heal: %s", strings.Join(out.unresolved, ","), why)}
	}
	return FaultResult{Verdict: VerdictFail, Class: "stuck", Reason: fmt.Sprintf("%s unresolved after every fault was healed", strings.Join(out.unresolved, ","))}
}

// blockedBy names the fired faults whose recovery the world cannot model.
func (r *run) blockedBy(out outcome) string {
	var why []string
	for i, f := range r.schedule {
		if i < len(out.fired) && out.fired[i] && unrecovered[f.Kind] != "" {
			why = append(why, f.Kind+" "+f.Event+": "+unrecovered[f.Kind])
		}
	}
	return strings.Join(why, "; ")
}

// runTB is one execution's testing.TB: a fatal aborts only the execution
// (the runner recovers it), and cleanups run when the execution ends.
type runTB struct {
	testing.TB
	ctx      context.Context
	cancel   context.CancelFunc
	cleanups []func()
}

type runAbort struct{ msg string }

func (a runAbort) String() string { return a.msg }

func newRunTB(tb testing.TB) *runTB {
	ctx, cancel := context.WithCancel(tb.Context())
	return &runTB{TB: tb, ctx: ctx, cancel: cancel}
}

func (r *runTB) Helper()                        {}
func (r *runTB) Context() context.Context       { return r.ctx }
func (r *runTB) Cleanup(f func())               { r.cleanups = append(r.cleanups, f) }
func (r *runTB) Fatalf(format string, a ...any) { panic(runAbort{fmt.Sprintf(format, a...)}) }
func (r *runTB) Fatal(a ...any)                 { panic(runAbort{fmt.Sprint(a...)}) }
func (r *runTB) FailNow()                       { panic(runAbort{"FailNow"}) }
func (r *runTB) Errorf(format string, a ...any) { panic(runAbort{fmt.Sprintf(format, a...)}) }
func (r *runTB) Error(a ...any)                 { panic(runAbort{fmt.Sprint(a...)}) }
func (r *runTB) Fail()                          { panic(runAbort{"Fail"}) }

func (r *runTB) finish() {
	for i := len(r.cleanups) - 1; i >= 0; i-- {
		r.cleanups[i]()
	}
	r.cancel()
}

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func (r *run) path(prefix string) string {
	return filepath.Join(r.opt.Dir, fmt.Sprintf("%s-%d.json", prefix, r.opt.Seed))
}

// seedRecord is the canonical seed record (homelabfs.sim-faults/1).
type seedRecord struct {
	Format    string            `json:"format"`
	Runner    string            `json:"runner"`
	Seed      uint64            `json:"seed"`
	Streams   map[string]uint64 `json:"streams"`
	Layout    int               `json:"layout"`
	Bounds    map[string]int    `json:"bounds"`
	Families  []string          `json:"families"`
	Plan      []PlanCall        `json:"plan"`
	Faults    []FaultEntry      `json:"faults"`
	Verdict   string            `json:"verdict"`
	Class     string            `json:"class"`
	Reason    string            `json:"reason"`
	Checks    []Check           `json:"checks"`
	Oracle    oracleRecord      `json:"oracle"`
	Overlap   bool              `json:"overlap"`
	Trace     fileRecord        `json:"trace"`
	Epochs    []epochRecord     `json:"epochs"`
	Decisions []any             `json:"decisions"`
}

type oracleRecord struct {
	Verdict string `json:"verdict"`
	States  uint64 `json:"states"`
}

type fileRecord struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

// epochRecord is one closure's counters at the end of the run. The SN02
// world has one authority epoch and no promise or recovery transitions.
type epochRecord struct {
	Closure  int `json:"closure"`
	Epoch    int `json:"epoch"`
	Promises int `json:"promises"`
	Grants   int `json:"grants"`
}

// minimizedRecord is minimized-<seed>.json (homelabfs.sim-faults-min/1).
type minimizedRecord struct {
	Format   string              `json:"format"`
	Original string              `json:"original_sha256"`
	Faults   []FaultEntry        `json:"faults"`
	Trace    sim.ConcurrentTrace `json:"trace"`
	Attempts int                 `json:"attempts"`
	Class    string              `json:"class"`
}

// canonicalJSON re-encodes v with sorted object keys, exact numbers and no
// HTML escaping, indented, with a final newline.
func canonicalJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// overlaps reports two calls whose [invoked, returned] intervals overlap
// (an unreturned call stays open).
func overlaps(tr sim.ConcurrentTrace) bool {
	for i, a := range tr.Calls {
		for _, b := range tr.Calls[i+1:] {
			aEnd, bEnd := a.Returned, b.Returned
			if (aEnd == 0 || b.Invoked < aEnd) && (bEnd == 0 || a.Invoked < bEnd) {
				return true
			}
		}
	}
	return false
}

// writeRun writes trace-<seed>.json and the canonical seed record.
func (r *run) writeRun(out outcome, res FaultResult) ([]byte, error) {
	trace, err := json.Marshal(out.trace)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(r.path("trace"), trace, 0o644); err != nil {
		return nil, err
	}
	faults := slices.Clone(r.schedule)
	for i := range faults {
		faults[i].Fired = i < len(out.fired) && out.fired[i]
	}
	rec := seedRecord{Format: RecordFormat, Runner: cmpOr(r.opt.Runner, "unknown"), Seed: r.opt.Seed, Streams: r.streams, Layout: r.layout,
		Bounds:   map[string]int{"calls": r.opt.Calls, "faults": r.opt.Faults, "reads": 2, "steps": runSteps, "states": searchStates, "minimise_attempts": minimiseAttempts},
		Families: families, Plan: r.plan, Faults: faults, Verdict: res.Verdict, Class: res.Class, Reason: res.Reason, Checks: append([]Check{}, out.checks...),
		Oracle: oracleRecord{Verdict: string(out.oracle.Verdict), States: out.oracle.States}, Overlap: overlaps(out.trace),
		Trace: fileRecord{File: filepath.Base(r.path("trace")), SHA256: sha(trace)}, Epochs: []epochRecord{{Closure: 0, Epoch: 1, Grants: out.grants}}, Decisions: []any{}}
	raw, err := canonicalJSON(rec)
	if err != nil {
		return nil, err
	}
	return raw, os.WriteFile(r.path("seed"), raw, 0o644)
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// minimise runs stage 1 (drop faults one at a time while the same failure
// class reproduces) and, for an oracle FAIL, stage 2
// (sim.MinimizeConcurrentTrace with fresh executions under the stage-1
// schedule), then writes minimized-<seed>.json.
func (r *run) minimise(res FaultResult, original []byte) error {
	schedule, attempts := r.reduceSchedule(res.Class)
	r.schedule = schedule
	out := r.execute(schedule, nil, nil)
	reduced := out.trace
	if res.Class == "oracle" {
		var used int
		var err error
		reduced, used, err = sim.MinimizeConcurrentTrace(r.tb.Context(), out.trace, sim.ConcurrentLimits{States: searchStates}, minimiseAttempts, r.reproduce)
		if err != nil {
			return fmt.Errorf("sim faults: minimise: %w", err)
		}
		attempts += used
	}
	raw, err := canonicalJSON(minimizedRecord{Format: MinimizedFormat, Original: sha(original), Faults: schedule, Trace: reduced, Attempts: attempts, Class: res.Class})
	if err != nil {
		return err
	}
	return os.WriteFile(r.path("minimized"), raw, 0o644)
}

// reduceSchedule is stage 1: a removal stays only when a fresh execution
// still fails with the same class.
func (r *run) reduceSchedule(class string) ([]FaultEntry, int) {
	schedule := slices.Clone(r.schedule)
	saved := r.schedule
	defer func() { r.schedule = saved }()
	attempts := 0
	for i := 0; i < len(schedule); {
		candidate := slices.Delete(slices.Clone(schedule), i, i+1)
		r.schedule = candidate
		attempts++
		if got := r.judge(r.execute(candidate, nil, nil)); got.Verdict == VerdictFail && got.Class == class {
			schedule = candidate
			continue
		}
		i++
	}
	return schedule, attempts
}

// reproduce is stage 2's fresh-execution callback: rerun the world with the
// candidate's calls and reads under the fixed schedule.
func (r *run) reproduce(_ context.Context, candidate sim.ConcurrentTrace) (sim.ConcurrentTrace, error) {
	calls, reads := map[string]bool{}, map[string]bool{}
	for _, c := range candidate.Calls {
		calls[c.Attempt] = true
	}
	for _, rd := range candidate.Reads {
		reads[rd.ID] = true
	}
	out := r.execute(r.schedule, calls, reads)
	if out.abort != "" {
		return out.trace, errors.New(out.abort)
	}
	return out.trace, nil
}
