package powercycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

const (
	nodeA = "aaaaaaaa-0000-4000-8000-000000000001"
	nodeB = "bbbbbbbb-0000-4000-8000-000000000002"
	nodeC = "cccccccc-0000-4000-8000-000000000003"
	vol   = "dddddddd-0000-4000-8000-000000000004"
)

// cluster is a fake of everything that the harness touches. It holds the rules of the order itself: whoever breaks one fails the test.
type cluster struct {
	t       *testing.T
	m       Manifest
	now     time.Time
	up      map[string]bool
	starts  map[string]int
	passes  uint64
	written map[string]uint64 // frames of each node's own journal
	copied  map[string]uint64 // of those at both other nodes
	attempt string
	over    bool
	steps   int
	joined  bool
	did     []string
	lossy   bool                                    // the power went, so the drain need not be complete
	before  func(t Target, op string) (bool, error) // false: the command has no effect
	after   func(t Target, op string) error
	status  func(node string, l *admin.ReplicationLag)
	plan    func(p *admin.TakeoverPlan) error
	seeing  func(t Target) (string, error) // instead of the state
	mute    string                         // the node whose daemon gives no status
	lag     int                            // frames that a pass copies, 0 for all
}

var _ interface {
	Executor
	Clock
} = (*cluster)(nil)

func manifest(dir string) Manifest {
	ops := func(name string, more ...string) map[string][]string {
		c := map[string][]string{}
		for _, op := range append([]string{Observe, Stop, Start}, more...) {
			c[op] = []string{"/bin/echo", op, name}
		}
		return c
	}
	return Manifest{Version: 1, Disposable: true, Run: "eeeeeeee-0000-4000-8000-000000000005", Volume: vol, StateDir: dir, Seconds: 7200,
		Limits: Limits{Observe: 5, Client: 60, Drain: 120, Daemon: 60, Coordination: 30, Guest: 120, GuestStart: 300, Recover: 1800, Copies: 600},
		Targets: []Target{
			{Name: "user", Kind: Client, Commands: ops("user", Verify)},
			{Name: "user2", Kind: Client, Commands: ops("user2")},
			{Name: "e0", Kind: Coordination, Commands: ops("e0")},
			{Name: "e1", Kind: Coordination, Commands: ops("e1")},
			{Name: "ga", Kind: Guest, Node: nodeA, Commands: ops("ga")},
			{Name: "gb", Kind: Guest, Node: nodeB, Commands: ops("gb")},
			{Name: "gc", Kind: Guest, Node: nodeC, Commands: ops("gc")},
			{Name: "da", Kind: Daemon, Node: nodeA, Role: Sequencer, Commands: ops("da", Status, Join)},
			{Name: "db", Kind: Daemon, Node: nodeB, Role: Partner, Commands: ops("db", Status)},
			{Name: "dc", Kind: Daemon, Node: nodeC, Role: Leader, Commands: ops("dc", Status, Takeover, Plan)},
		}}
}

func newCluster(t *testing.T) *cluster {
	c := &cluster{t: t, m: manifest(t.TempDir()), now: time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC), up: map[string]bool{}, starts: map[string]int{},
		written: map[string]uint64{nodeA: 90, nodeB: 40, nodeC: 50}, copied: map[string]uint64{nodeA: 80, nodeB: 40, nodeC: 41}, lag: 3}
	for _, x := range c.m.Targets {
		c.up[x.Name], c.starts[x.Name] = true, 1
	}
	return c
}

// guestID is the launch of a guest, of "ga-2" for the second one of A.
func guestID(name string) string {
	return fmt.Sprintf("%s0000000-0000-4000-8000-0000000000%s", name[3:], map[byte]string{'a': "aa", 'b': "bb", 'c': "cc"}[name[1]])
}

func (c *cluster) runner() *Runner {
	return &Runner{Manifest: c.m, Executor: c, Clock: c, Say: func(s string) { c.t.Log(s) }}
}

func (c *cluster) Now() time.Time { return c.now }

// Sleep lets the cluster go on: the passes copy frames, and a takeover makes its steps.
func (c *cluster) Sleep(ctx context.Context, d time.Duration) error {
	c.now = c.now.Add(d)
	c.passes++
	for n, w := range c.written {
		if c.runs(n) {
			c.copied[n] = min(w, c.copied[n]+uint64(c.lag)) //nolint:gosec // small
		}
	}
	if c.attempt != "" && !c.over {
		switch {
		case c.steps < 3:
			c.steps++
		case c.starts["ga"] == 1: // nothing proves how the launch before the power-off ended
		case c.up["ga"]:
			c.up["ga"] = false // approved, and the broker stopped it
		default:
			c.over = true
		}
	}
	return ctx.Err()
}

func (c *cluster) runs(node string) bool {
	d := c.m.Targets[7:][map[string]int{nodeA: 0, nodeB: 1, nodeC: 2}[node]]
	return c.up[d.Name] && c.up[c.m.guest(node).Name]
}

func (c *cluster) any(kind Kind) bool {
	for _, t := range c.m.of(kind) {
		if c.up[t.Name] {
			return true
		}
	}
	return false
}

func (c *cluster) Run(ctx context.Context, t Target, op string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch op {
	case Observe:
		if c.seeing != nil {
			if s, err := c.seeing(t); s != "" || err != nil {
				return []byte(s), err
			}
		}
		if t.Kind == Daemon && !c.up[c.m.guest(t.Node).Name] {
			return nil, errors.New("no route to host")
		}
		if !c.up[t.Name] {
			return []byte("down\n"), nil
		}
		id := fmt.Sprint(t.Name, "-", c.starts[t.Name])
		if t.Kind == Guest {
			id = guestID(id)
		}
		return fmt.Appendf(nil, "up %s\n", id), nil
	case Status:
		return c.says(t)
	case Plan:
		p := admin.TakeoverPlan{Found: admin.TakeoverFound{Node: t.Node, Installed: true, A: &admin.PlanLaunch{Node: nodeA}, B: &admin.PlanLaunch{Node: nodeB}}}
		err := error(nil)
		if c.plan != nil {
			err = c.plan(&p)
		}
		raw, _ := json.Marshal(p)
		return raw, err
	}
	if c.before != nil {
		if does, err := c.before(t, op); !does {
			return nil, err
		}
	}
	c.did = append(c.did, op+" "+t.Name)
	c.rules(t, op)
	var out []byte
	switch op {
	case Stop:
		c.up[t.Name] = false
		if t.Kind == Guest {
			for _, d := range c.m.of(Daemon) {
				if d.Node == t.Node {
					c.up[d.Name] = false
				}
			}
		}
	case Start:
		if !c.up[t.Name] {
			c.up[t.Name] = true
			c.starts[t.Name]++
		}
	case Takeover:
		c.attempt = "ffffffff-0000-4000-8000-000000000006"
		out, _ = json.Marshal(admin.TakeoverReply{Attempt: c.attempt})
	case Join:
		c.joined = true
	}
	if c.after != nil {
		if err := c.after(t, op); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// rules are what must be so at each effect, whatever failed before it.
func (c *cluster) rules(t Target, op string) {
	bad := func(what string) { c.t.Errorf("%s of %s %s", op, t.Name, what) }
	switch string(t.Kind) + " " + op {
	case "daemon stop":
		if c.any(Client) {
			bad("with an open client")
		}
		for n, w := range c.written {
			if c.copied[n] != w && !c.lossy {
				bad("while frames of " + n + " are at one node only")
			}
		}
	case "coordination stop", "guest stop":
		if c.any(Daemon) || c.any(Client) {
			bad("while a daemon or a client runs")
		}
		if t.Kind == Guest && c.any(Coordination) {
			bad("before the coordination has ended")
		}
	case "guest start", "daemon start":
		if !c.any(Coordination) {
			bad("without coordination")
		}
		if t.Name == "da" && !c.over {
			bad("before the pair has taken over")
		}
		if t.Name == "da" && !c.joined {
			bad("without the files of the new authority")
		}
	case "daemon takeover":
		if c.up["da"] || !c.up["db"] || !c.up["dc"] {
			bad("without the pair, or beside the former sequencer")
		}
	case "client start":
		if !c.over || !c.up["da"] {
			bad("before the volume serves")
		}
	}
}

func (c *cluster) says(t Target) ([]byte, error) {
	if !c.runs(t.Node) || t.Node == c.mute {
		return nil, errors.New("connection refused")
	}
	l := admin.ReplicationLag{Enabled: true, Passes: c.passes, Converged: true, Takeover: &admin.Takeover{Loaded: &admin.TakeoverLoaded{Volume: vol}},
		EtcdGate: &admin.EtcdGate{State: "OPEN"}}
	if t.Role == Leader {
		l.Takeover.Controller = &admin.TakeoverController{State: "NO_ATTEMPT"}
		if c.attempt != "" {
			l.Takeover.Controller = &admin.TakeoverController{Attempt: c.attempt, State: "RUNNING", Step: fmt.Sprint("S", c.steps), Over: c.over}
			if c.over {
				l.Takeover.Controller.State = "FINISHED"
			} else if c.steps == 3 && (c.up["ga"] || c.starts["ga"] == 1) {
				l.Takeover.Controller.State = "WAITING(approval)"
				l.Takeover.Controller.Approval = &admin.TakeoverApproval{File: "approval/x-2", Stop: true, Node: nodeA, Launch: guestID(fmt.Sprint("ga-", c.starts["ga"]))}
			}
		}
	}
	if c.starts[t.Name] > 1 && !c.over {
		l.EtcdGate.State, l.Converged = "UNCONFIRMED", false
	}
	for _, o := range []string{nodeA, nodeB, nodeC} {
		if o == t.Node {
			continue
		}
		e := admin.LagEntry{ReplicaNode: o, StreamOrigin: t.Node, StreamJournal: "j-" + t.Node, OwedTail: c.written[t.Node], Through: c.copied[t.Node], State: "CURRENT"}
		if e.FramesBehind = e.OwedTail - e.Through; e.FramesBehind != 0 {
			e.State, l.Converged = "BEHIND", false
		}
		l.Entries = append(l.Entries, e)
	}
	if c.status != nil {
		c.status(t.Node, &l)
	}
	return json.Marshal(admin.Response{Version: 1, ReplicationLag: &l})
}

func (c *cluster) order() string { return strings.Join(c.did, ", ") }

const (
	offOrder = "stop user, stop user2, stop da, stop db, stop dc, stop e0, stop e1, stop ga, stop gb, stop gc"
	onOrder  = "start e0, start e1, start gb, start gc, start ga, start db, start dc, takeover dc, start ga, join da, start da, start user, verify user, start user2"
)

func (c *cluster) off(r *Runner) Report {
	c.t.Helper()
	rep, err := r.Off(c.t.Context())
	if err != nil || !rep.Complete || rep.Phase != Stopped || len(rep.Up)+len(rep.Unknown) != 0 {
		c.t.Fatalf("%+v, %v", rep, err)
	}
	return rep
}

func (c *cluster) on(r *Runner) Report {
	c.t.Helper()
	rep, err := r.On(c.t.Context())
	if err != nil || !rep.Complete || rep.Phase != Serving || len(rep.Down)+len(rep.Unknown) != 0 {
		c.t.Fatalf("%+v, %v", rep, err)
	}
	return rep
}
