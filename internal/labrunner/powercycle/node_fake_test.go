package powercycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// trio is a fake of a cluster of which one node goes away while clients write. It holds the rules of a takeover that the harness depends on: the
// broker proves an end only if it stopped the guest itself or the guard started it later, a guest that it stopped needs a grant, a daemon that was
// replaced keeps no copies without its files, and a client is served by no other node than the partner, or the third one before the first takeover.
type trio struct {
	t       *testing.T
	m       Manifest
	now     time.Time
	up      map[string]bool
	starts  map[string]int
	passes  uint64
	version uint64
	a, b, c string // nodes: sequencer, partner, third
	owed    map[string]uint64
	has     map[string]map[string]uint64 // of whom, at whom
	attempt string
	over    bool
	steps   int
	asked   string // the launch that the broker is to stop
	fenced  map[string]bool
	barred  bool // nobody grants a start
	joined  bool
	old     string // the node that has to have its files first
	did     []string
	stopped []string // by the broker
	before  func(t Target, op string) (bool, error)
	after   func(t Target, op string) error
	status  func(node string, l *admin.ReplicationLag)
	plan    func(p *admin.TakeoverPlan) error
	seeing  func(t Target) (string, error)
}

var daemons, guests = map[string]string{nodeA: "da", nodeB: "db", nodeC: "dc"}, map[string]string{nodeA: "ga", nodeB: "gb", nodeC: "gc"}

// newTrio has A as the sequencer, B as the partner and C as the third one, and one of them goes. A client is mounted at the partner. Before the
// first takeover another one is at C.
func newTrio(t *testing.T, gone string, version uint64) *trio {
	return newTrioOf(t, gone, version, [3]string{nodeA, nodeB, nodeC})
}

// newTrioOf has these nodes as the sequencer, the partner and the third one.
func newTrioOf(t *testing.T, gone string, version uint64, as [3]string) *trio {
	x := &trio{t: t, now: time.Date(2027, 1, 1, 20, 0, 0, 0, time.UTC), up: map[string]bool{}, starts: map[string]int{}, passes: 1, version: version, a: as[0], b: as[1], c: as[2],
		owed: map[string]uint64{nodeA: 90, nodeB: 40, nodeC: 50}, has: map[string]map[string]uint64{}, fenced: map[string]bool{}}
	for _, of := range []string{nodeA, nodeB, nodeC} {
		x.has[of] = map[string]uint64{}
		for _, at := range []string{nodeA, nodeB, nodeC} {
			if at != of {
				x.has[of][at] = x.owed[of] - 9
			}
		}
	}
	x.m = nodeManifestOf(t.TempDir(), gone, version, as)
	for _, d := range x.m.Targets {
		x.up[d.Name], x.starts[d.Name] = true, 1
	}
	return x
}

func nodeManifest(dir, gone string, version uint64) Manifest {
	return nodeManifestOf(dir, gone, version, [3]string{nodeA, nodeB, nodeC})
}

func nodeManifestOf(dir, gone string, version uint64, as [3]string) Manifest {
	m := manifest(dir)
	m.Maintain = gone
	m.Targets[0].Node, m.Targets[1].Node = as[1], as[2]
	if version > 1 {
		m.Targets[1].Node = as[1]
	}
	for i := 7; i < 10; i++ {
		m.Targets[i].Role = []string{Sequencer, Partner, Third}[slices.Index(as[:], m.Targets[i].Node)]
	}
	for i, t := range m.Targets {
		must, may, err := m.views()[0].has(t)
		if err != nil {
			panic(err)
		}
		t.Commands = map[string][]string{}
		for _, op := range append(must, may...) {
			if op != Verify || t.Name == "user" {
				t.Commands[op] = []string{"/bin/echo", op, t.Name}
			}
		}
		m.Targets[i] = t
	}
	return m
}

func (x *trio) runner() *Runner {
	return &Runner{Manifest: x.m, Executor: x, Clock: x, Say: func(s string) { x.t.Log(s) }}
}

func (x *trio) Now() time.Time { return x.now }

func (x *trio) runs(node string) bool { return x.up[daemons[node]] && x.up[guests[node]] }

func (x *trio) serves() bool {
	return x.runs(x.a) && x.runs(x.b) && (x.attempt == "" || x.over) // the third one may be away
}

func (x *trio) Sleep(ctx context.Context, d time.Duration) error {
	x.now = x.now.Add(d)
	x.passes++
	if x.serves() {
		for _, c := range x.m.of(Client) {
			if at := x.at(c); x.up[c.Name] && x.runs(at) {
				x.owed[at]++
				x.owed[x.a]++
			}
		}
	}
	for of, at := range x.has {
		for node := range at {
			if x.runs(of) && x.runs(node) && node != x.old && of != x.old {
				at[node] = min(x.owed[of], at[node]+5)
			}
		}
	}
	gone := guests[x.m.Maintain]
	if x.attempt != "" && !x.over {
		switch launch := guestID(fmt.Sprint(gone, "-", x.starts[gone])); {
		case x.steps < 3:
			x.steps++
		case x.fenced[gone]:
			x.over = true
			x.version++
			x.a, x.b, x.c = x.next()
			x.old = x.c
		case x.up[gone]:
			x.asked = launch
			if x.steps++; x.steps > 6 { // a person approved it
				x.up[gone], x.up[daemons[x.m.Maintain]], x.fenced[gone] = false, false, true
				x.stopped = append(x.stopped, launch)
			}
		} // a guest that ended by itself is no proof, and the attempt waits
	}
	return ctx.Err()
}

func (x *trio) next() (a, b, c string) {
	if x.m.Maintain == x.b {
		return x.a, x.c, x.b
	}
	return x.b, x.c, x.a
}

// at is where a client is mounted: behind the takeover at the node that the manifest had as the third.
func (x *trio) at(c Target) string {
	if x.over {
		return x.m.daemon(Third).Node
	}
	return c.Node
}

func (x *trio) Run(ctx context.Context, t Target, op string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(t.Commands[op]) == 0 {
		x.t.Errorf("%s has no command for %s", t.Name, op)
	}
	switch op {
	case Observe:
		if x.seeing != nil {
			if s, err := x.seeing(t); s != "" || err != nil {
				return []byte(s), err
			}
		}
		if t.Kind == Daemon && !x.up[guests[t.Node]] {
			return nil, errors.New("no route to host")
		}
		if !x.up[t.Name] {
			return []byte("down"), nil
		}
		id := fmt.Sprint(t.Name, "-", x.starts[t.Name])
		if t.Kind == Guest {
			id = guestID(id)
		}
		return []byte("up " + id), nil
	case Status:
		return x.says(t)
	case Plan:
		if !x.runs(t.Node) {
			return nil, errors.New("connection refused")
		}
		p := admin.TakeoverPlan{Found: admin.TakeoverFound{Node: t.Node, Installed: true, ManifestVersion: 1, TakenOver: x.version > 1, A: &admin.PlanLaunch{Node: x.a}, B: &admin.PlanLaunch{Node: x.b}}}
		err := error(nil)
		if x.over { // the command has the names of the old authority
			p.Blocks = []admin.PlanLine{{Name: "OTHER_AUTHORITY"}}
		}
		if lost := x.m.Maintain; x.over || lost == nodeOf(x.m, Partner) && t.Role == Third { // a plan that is not made at A is about A
			p.Blocks = append(p.Blocks, admin.PlanLine{Name: "LOST_NODE_NOT_A"})
		}
		if len(p.Blocks) != 0 {
			err = errors.New("exit 1")
		}
		if x.plan != nil {
			err = x.plan(&p)
		}
		if p.Verdict = admin.PlanNoBlock; len(p.Blocks) != 0 {
			p.Verdict = admin.PlanBlocked
		}
		raw, _ := json.Marshal(p)
		return raw, err
	}
	if x.before != nil {
		if does, err := x.before(t, op); !does {
			return nil, err
		}
	}
	x.did = append(x.did, op+" "+t.Name)
	x.rules(t, op)
	var out []byte
	switch op {
	case Stop:
		x.up[t.Name] = false
	case Start:
		if t.Kind == Guest && x.fenced[t.Name] && x.barred {
			return nil, errors.New("the launch guard wants a grant")
		}
		if !x.up[t.Name] {
			x.up[t.Name] = true
			x.starts[t.Name]++
		}
		if t.Kind == Daemon && (x.joined || t.Role == Third) {
			x.old = ""
		}
	case Takeover:
		if !x.serves() && x.runs(x.m.leadsFrom()) && x.attempt == "" {
			x.attempt = "ffffffff-0000-4000-8000-000000000006"
		}
		out, _ = json.Marshal(admin.TakeoverReply{Attempt: x.attempt})
	case Join:
		x.joined = true
	}
	if x.after != nil {
		if err := x.after(t, op); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func nodeOf(m Manifest, role string) string { return m.daemon(role).Node }

func (x *trio) rules(t Target, op string) {
	bad := func(what string) { x.t.Errorf("%s of %s %s", op, t.Name, what) }
	if t.Kind != Client && t.Node != x.m.Maintain && op != Takeover {
		bad("touches a node that stays")
	}
	switch string(t.Kind) + " " + op {
	case "client stop":
		if x.attempt != "" || !x.serves() {
			bad("without a server to end with")
		}
	case "client start":
		if !x.over {
			bad("before the third node serves")
		}
	case "daemon stop":
		for _, c := range x.m.of(Client) {
			if x.m.moves(c) && x.up[c.Name] {
				bad("with a client that has to move")
			}
		}
		for _, node := range []string{nodeA, nodeB, nodeC} {
			if !x.runs(node) {
				bad("while " + node + " is away too")
			}
		}
	case "guest stop":
		if x.up[daemons[t.Node]] {
			bad("under its daemon")
		}
		if t.Node != x.c {
			bad("proves nothing to the broker")
		}
		for _, node := range []string{x.a, x.b} {
			if !x.runs(node) {
				bad("while " + node + " is away too")
			}
		}
	case "daemon takeover":
		if x.up[daemons[x.m.Maintain]] {
			bad("beside the daemon that goes")
		}
	case "daemon start":
		if t.Role != Third && !x.joined {
			bad("without the files of the new authority")
		}
	}
}

func (x *trio) says(t Target) ([]byte, error) {
	if !x.runs(t.Node) {
		return nil, errors.New("connection refused")
	}
	l := admin.ReplicationLag{Enabled: true, Passes: x.passes, EtcdGate: &admin.EtcdGate{State: "OPEN"},
		Takeover: &admin.Takeover{Loaded: &admin.TakeoverLoaded{Volume: vol}, Controller: &admin.TakeoverController{State: "NO_ATTEMPT"}}}
	if x.attempt != "" && !x.over {
		l.EtcdGate.State = "SUPERSEDED"
	}
	if x.attempt != "" && t.Node == x.m.leadsFrom() {
		l.Takeover.Controller = &admin.TakeoverController{Attempt: x.attempt, State: "RUNNING", Step: fmt.Sprint("S", x.steps), Over: x.over}
		if x.over {
			l.Takeover.Controller.State = "FINISHED"
		} else if x.asked != "" && !x.fenced[guests[x.m.Maintain]] {
			l.Takeover.Controller.State = "WAITING(approval)"
			l.Takeover.Controller.Approval = &admin.TakeoverApproval{File: "approval/x-2", Stop: true, Node: x.m.Maintain, Launch: x.asked}
		}
	}
	if t.Node == x.c && x.version > 1 {
		l.Takeover.Restart = "this launch only keeps copies" // says nothing against it here
	}
	for _, o := range []string{nodeA, nodeB, nodeC} {
		if o == t.Node {
			continue
		}
		if !x.runs(o) || o == x.old || t.Node == x.old {
			l.Disconnected = append(l.Disconnected, o)
		}
		if t.Node == x.c && x.version > 1 {
			continue // it has no journal of its own
		}
		e := admin.LagEntry{ReplicaNode: o, StreamOrigin: t.Node, StreamJournal: "j-" + t.Node, OwedTail: x.owed[t.Node], Through: x.has[t.Node][o], State: "CURRENT"}
		if e.FramesBehind = e.OwedTail - e.Through; e.FramesBehind != 0 {
			e.State = "BEHIND"
		}
		l.Entries = append(l.Entries, e)
	}
	if x.status != nil {
		x.status(t.Node, &l)
	}
	return json.Marshal(admin.Response{Version: 1, ReplicationLag: &l})
}

func (x *trio) order() string { return strings.Join(x.did, ", ") }

func (x *trio) down(r *Runner) Report {
	x.t.Helper()
	rep, err := r.Down(x.t.Context())
	gone := x.m.gone()
	if err != nil || !rep.Complete || rep.Phase != NodeDown || !slices.Equal(rep.Down, []string{x.m.guest(gone.Node).Name, gone.Name}) || len(rep.Unknown) != 0 || !rep.Drained {
		x.t.Fatalf("%+v, %v", rep, err)
	}
	return rep
}

func (x *trio) back(r *Runner) Report {
	x.t.Helper()
	rep, err := r.Back(x.t.Context())
	if err != nil || !rep.Complete || rep.Phase != NodeWhole || len(rep.Down)+len(rep.Unknown) != 0 {
		x.t.Fatalf("%+v, %v", rep, err)
	}
	return rep
}
