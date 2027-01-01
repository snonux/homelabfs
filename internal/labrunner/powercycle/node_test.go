package powercycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

var nodeOrders = []struct {
	name, gone string
	version    uint64
	down, back string
	roles      map[string]string
}{
	{"partner under the first authority", nodeB, 1, "stop user, stop db, takeover da, start user, verify user", "start gb, join db, start db",
		map[string]string{Sequencer: "da", Partner: "dc", Third: "db"}},
	{"sequencer under the first authority", nodeA, 1, "stop user, stop da, takeover dc, start user, verify user", "start ga, join da, start da",
		map[string]string{Sequencer: "db", Partner: "dc", Third: "da"}},
	{"partner", nodeB, 4, "stop user, stop user2, stop db, takeover da, start user, verify user, start user2", "start gb, join db, start db",
		map[string]string{Sequencer: "da", Partner: "dc", Third: "db"}},
	{"sequencer", nodeA, 4, "stop user, stop user2, stop da, takeover dc, start user, verify user, start user2", "start ga, join da, start da",
		map[string]string{Sequencer: "db", Partner: "dc", Third: "da"}},
	{"third", nodeC, 4, "stop dc, stop gc", "start gc, start dc", map[string]string{Sequencer: "da", Partner: "db", Third: "dc"}},
}

func TestOneNodeGoesAndComesBack(t *testing.T) {
	for _, c := range nodeOrders {
		t.Run(c.name, func(t *testing.T) {
			x := newTrio(t, c.gone, c.version)
			rep := x.down(x.runner())
			if x.order() != c.down || !maps.Equal(rep.Roles[vol], c.roles) {
				t.Fatalf("%v\n%s", rep.Roles, x.order())
			}
			if x.did = nil; len(x.stopped) != map[bool]int{true: 0, false: 1}[c.gone == nodeC] {
				t.Errorf("the broker stopped %v", x.stopped)
			}
			x.down(x.runner())
			if len(x.did) != 0 {
				t.Fatal("once more does something: ", x.order())
			}
			had := map[string]uint64{}
			x.after = func(d Target, op string) error {
				if d.Kind == Daemon && op == Start {
					maps.Copy(had, x.owed)
				}
				return nil
			}
			rep = x.back(x.runner())
			if x.order() != c.back || !maps.Equal(rep.Roles[vol], c.roles) {
				t.Fatalf("%v\n%s", rep.Roles, x.order())
			}
			for _, of := range []string{x.a, x.b} {
				if had[of] == 0 || x.has[of][c.gone] < had[of] {
					t.Errorf("%s has %d of %d frames of %s", c.gone, x.has[of][c.gone], had[of], of)
				}
			}
			x.did = nil
			x.back(x.runner())
			if rep, err := x.runner().Down(t.Context()); err == nil || rep.Complete || len(x.did) != 0 {
				t.Fatalf("a run that ended begins again: %+v, %v, %s", rep, err, x.order())
			}
		})
	}
}

// The harness is ended right before and right behind each effect, with and without its answer, and is started again each time.
func TestOneNodeWithAnInterruptionAnywhere(t *testing.T) {
	for _, c := range nodeOrders {
		want := strings.Split(c.down+", "+c.back, ", ")
		for at := range want {
			for _, happens := range []bool{false, true} {
				x := newTrio(t, c.gone, c.version)
				n, over := 0, false
				var cancel context.CancelFunc
				x.before = func(Target, string) (bool, error) {
					if n++; n-1 != at || over {
						return true, nil
					}
					if over = !happens; over {
						cancel()
						return false, context.Canceled
					}
					return true, nil
				}
				x.after = func(Target, string) error {
					if !over && happens && n-1 == at {
						over = true
						cancel()
						return context.Canceled
					}
					return nil
				}
				calls := 0
				for down := true; ; calls++ {
					ctx, stop := context.WithCancel(t.Context())
					cancel = stop
					r := x.runner()
					do := r.Back
					if down {
						do = r.Down
					}
					rep, err := do(ctx)
					stop()
					if calls > 4 {
						t.Fatalf("%s, effect %d, happened %t: it does not end: %+v, %v", c.name, at, happens, rep, err)
					}
					if err == nil && !down {
						break
					}
					down = down && err != nil
				}
				got := slices.Compact(x.did) // what a client verifies, and the files of a node, can be asked for twice
				if calls != 2 || !slices.Equal(got, want) {
					t.Errorf("%s, effect %d, happened %t: %d calls, %s", c.name, at, happens, calls, x.order())
				}
			}
		}
	}
}

// Nothing is touched if the cluster is not as the manifest says, or is not whole.
func TestNoNodeGoesFromAClusterThatIsNotWhole(t *testing.T) {
	lag := func(at string, f func(*admin.ReplicationLag)) func(*trio) {
		return func(x *trio) {
			x.status = func(node string, l *admin.ReplicationLag) {
				if node == at {
					f(l)
				}
			}
		}
	}
	plan := func(f func(*admin.TakeoverPlan)) func(*trio) {
		return func(x *trio) { x.plan = func(p *admin.TakeoverPlan) error { f(p); return nil } }
	}
	for name, c := range map[string]struct {
		do   func(*trio)
		want error
		text string
	}{
		"another node is down":     {func(x *trio) { x.up["gc"] = false }, ErrOperator, "gc is down"},
		"another daemon is down":   {func(x *trio) { x.up["dc"] = false }, ErrOperator, "dc is down"},
		"coordination is down":     {func(x *trio) { x.up["e1"] = false }, ErrOperator, "e1 is down"},
		"other volume":             {lag(nodeC, func(l *admin.ReplicationLag) { l.Takeover.Loaded.Volume = nodeA }), ErrOperator, "dc has volume"},
		"transactions":             {lag(nodeA, func(l *admin.ReplicationLag) { l.Transactions = &admin.Transactions{} }), ErrOperator, "writes_stop"},
		"third without a session":  {lag(nodeC, func(l *admin.ReplicationLag) { l.Disconnected = []string{nodeA} }), ErrWaiting, "dc: it has no session"},
		"third without authority":  {lag(nodeC, func(l *admin.ReplicationLag) { l.NotInstalled = &admin.NotInstalled{Reason: "x"} }), ErrWaiting, "dc: no authority: x"},
		"third delivers nothing":   {lag(nodeC, func(l *admin.ReplicationLag) { l.Stopped = "x" }), ErrWaiting, "dc: it delivers nothing: x"},
		"gate of the third":        {lag(nodeC, func(l *admin.ReplicationLag) { l.EtcdGate.State = "CLOSED" }), ErrWaiting, "dc: its etcd gate"},
		"third is stopped":         {lag(nodeC, func(l *admin.ReplicationLag) { l.Takeover.Stopped = &admin.HeldAlso{} }), ErrWaiting, "dc: a takeover"},
		"a mark at the sequencer":  {lag(nodeA, func(l *admin.ReplicationLag) { l.Marked = make([]admin.MarkedJournal, 1) }), ErrWaiting, "da: 1 journals"},
		"partner without session":  {lag(nodeB, func(l *admin.ReplicationLag) { l.Disconnected = []string{nodeC} }), ErrWaiting, "db: it has no session"},
		"an attempt is at work":    {lag(nodeA, func(l *admin.ReplicationLag) { l.Takeover.Controller = &admin.TakeoverController{Attempt: "x"} }), ErrOperator, "no takeover is at work"},
		"blocked":                  {plan(func(p *admin.TakeoverPlan) { p.Blocks = []admin.PlanLine{{Name: "ROOM"}} }), ErrWaiting, "ROOM"},
		"other roles":              {plan(func(p *admin.TakeoverPlan) { p.Found.A, p.Found.B = p.Found.B, p.Found.A }), ErrOperator, "roles are not those"},
		"partner is the third one": {plan(func(p *admin.TakeoverPlan) { p.Found.B.Node = nodeC }), ErrOperator, "roles are not those"},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTrio(t, nodeB, 2)
			c.do(x)
			rep, err := x.runner().Down(t.Context())
			if fails(t, rep, err, c.want, c.text); len(x.did) != 0 || rep.Phase != Planned {
				t.Fatalf("%s: %s", rep.Phase, x.order())
			}
		})
	}
	t.Run("the third under the first authority", func(t *testing.T) {
		x := newTrio(t, nodeC, 2)
		x.version = 1
		rep, err := x.runner().Down(t.Context())
		if fails(t, rep, err, ErrOperator, "maintain another node first"); len(x.did) != 0 {
			t.Fatal(x.order())
		}
	})
	t.Run("transactions whose users know", func(t *testing.T) {
		x := newTrio(t, nodeB, 2)
		x.m.WritesStop = true
		x.status = func(_ string, l *admin.ReplicationLag) { l.Transactions = &admin.Transactions{} }
		x.down(x.runner())
	})
}

// What changes between the plan and the stop of the daemon holds the stop.
func TestTheLastLookAtOneNode(t *testing.T) {
	for name, c := range map[string]struct {
		do    func(*trio)
		want  error
		text  string
		phase Phase
	}{
		"third went down":         {func(x *trio) { x.up["dc"] = false }, ErrOperator, "dc went down", NodeStopping},
		"third started again":     {func(x *trio) { x.starts["dc"]++ }, ErrOperator, "dc: not the launch", NodeStopping},
		"coordination went down":  {func(x *trio) { x.up["e0"] = false }, ErrWaiting, "e0 is down", NodeStopping},
		"a client is back":        {func(x *trio) { x.up["user"] = true }, ErrWaiting, "the drain begins again: user", Draining},
		"no takeover can follow":  {func(x *trio) { x.plan = func(*admin.TakeoverPlan) error { return errors.New("no room") } }, ErrWaiting, "no room", NodeStopping},
		"it is in another launch": {func(x *trio) { x.starts["db"]++ }, ErrOperator, "db: not the launch", NodeStopping},
		"the third lost a session": {func(x *trio) {
			x.status = func(n string, l *admin.ReplicationLag) {
				if n == nodeC {
					l.Disconnected = []string{nodeA}
				}
			}
		}, ErrWaiting, "dc: it has no session", NodeStopping},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTrio(t, nodeB, 2)
			r := x.runner()
			r.Say = func(s string) {
				if s == string(NodeStopping) {
					c.do(x)
				}
			}
			rep, err := r.Down(t.Context())
			if fails(t, rep, err, c.want, c.text); slices.Contains(x.did, "stop db") || rep.Phase != c.phase || rep.Drained != (c.phase == NodeStopping) {
				t.Fatalf("%+v: %s", rep, x.order())
			}
		})
	}
}

// All that was written before the drain has to be at both others, also what a pass read too late.
func TestTheDrainOfOneNode(t *testing.T) {
	t.Run("a node that gets nothing", func(t *testing.T) {
		x := newTrio(t, nodeB, 2)
		x.status = func(n string, l *admin.ReplicationLag) {
			if n == nodeB {
				l.Entries[1].Through = 3
			}
		}
		rep, err := x.runner().Down(t.Context())
		if fails(t, rep, err, ErrWaiting, nodeC+" has 3 of 40"); slices.Contains(x.did, "stop db") || rep.Phase != Draining {
			t.Fatal(x.order())
		}
	})
	t.Run("a tail that is seen late", func(t *testing.T) {
		x := newTrio(t, nodeB, 2)
		var first uint64
		x.status = func(n string, l *admin.ReplicationLag) {
			if x.up["user"] || x.up["user2"] || n != nodeB {
				return
			}
			if first == 0 {
				first = l.Passes
			}
			if l.Passes < first+2 {
				l.Entries[0].OwedTail, l.Entries[1].OwedTail = 10, 10 // the pass began before the last write
			} else if l.Passes < first+9 {
				l.Entries[1].Through = 39
			}
		}
		stop := uint64(0)
		x.after = func(d Target, op string) error {
			if op == Stop && d.Kind == Daemon {
				stop = x.passes
			}
			return nil
		}
		if x.down(x.runner()); stop < first+9 {
			t.Fatalf("stopped in pass %d, and the last frame came in %d", stop, first+9)
		}
	})
	t.Run("a journal that is not named any more", func(t *testing.T) {
		x := newTrio(t, nodeB, 2)
		x.status = func(n string, l *admin.ReplicationLag) {
			if n == nodeB && l.Passes > 3 {
				l.Entries[0].StreamJournal = "other"
			} else if n == nodeB {
				l.Entries[0].Through = 1
			}
		}
		rep, err := x.runner().Down(t.Context())
		fails(t, rep, err, ErrWaiting, "has 0 of")
	})
	t.Run("it names nothing of the third", func(t *testing.T) {
		x := newTrio(t, nodeB, 2)
		x.status = func(n string, l *admin.ReplicationLag) {
			if n == nodeB {
				l.Entries = l.Entries[:1]
			}
		}
		rep, err := x.runner().Down(t.Context())
		fails(t, rep, err, ErrWaiting, "it names nothing that "+nodeC)
	})
}

// The guest of a node with a role ends by itself. That proves nothing to the broker, so the takeover waits, until a person starts the guest again
// and says so.
func TestTheGuestEndsByItself(t *testing.T) {
	x := newTrio(t, nodeA, 2)
	x.after = func(d Target, op string) error {
		if op == Stop && d.Kind == Daemon {
			x.up["ga"] = false
		}
		return nil
	}
	rep, err := x.runner().Down(t.Context())
	if fails(t, rep, err, ErrWaiting, "the takeover goes on by itself"); rep.Phase != Recovering || rep.Roles[vol][Sequencer] != "da" {
		t.Fatalf("%+v", rep)
	}
	x.up["ga"] = true
	x.starts["ga"]++
	rep, err = x.runner().Down(t.Context())
	fails(t, rep, err, ErrOperator, "the only stop here is that of launch "+guestID("ga-1"))
	x = restarted(t, x)
	r := x.runner()
	r.Again = []string{"ga"}
	if x.down(r); !slices.Equal(x.stopped, []string{guestID("ga-2")}) {
		t.Fatal(x.stopped)
	}
	x.back(x.runner())
}

// restarted is x before the broker stopped anything.
func restarted(t *testing.T, x *trio) *trio {
	t.Helper()
	if x.over {
		t.Fatal("the broker stopped a guest that it was not to stop")
	}
	x.steps = 3
	return x
}

func TestTheNodeComesBack(t *testing.T) {
	gone := func(t *testing.T, node string) *trio {
		x := newTrio(t, node, 2)
		x.down(x.runner())
		x.did = nil
		return x
	}
	t.Run("before it went", func(t *testing.T) {
		x := newTrio(t, nodeB, 2)
		if _, err := x.runner().Back(t.Context()); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		x.up["e0"] = false
		_, _ = x.runner().Down(t.Context())
		rep, err := x.runner().Back(t.Context())
		fails(t, rep, err, errPhase, "end the node-down first")
	})
	t.Run("without a last look", func(t *testing.T) {
		x := newTrio(t, nodeC, 2)
		x.before = func(d Target, op string) (bool, error) {
			if op == Stop && d.Kind == Guest {
				x.up["user"] = false // a client that was to go on
			}
			return true, nil
		}
		rep, err := x.runner().Down(t.Context())
		fails(t, rep, err, ErrOperator, "user is down")
		rep, err = x.runner().Back(t.Context())
		fails(t, rep, err, errPhase, "end the node-down first")
	})
	t.Run("without a grant", func(t *testing.T) {
		x := gone(t, nodeA)
		x.barred = true
		rep, err := x.runner().Back(t.Context())
		if fails(t, rep, err, ErrWaiting, "wants a grant"); rep.Phase != NodeStarting {
			t.Fatal(rep.Phase)
		}
		x.barred = false
		x.back(x.runner())
	})
	t.Run("the maintenance started the guest", func(t *testing.T) {
		x := gone(t, nodeA)
		x.up["ga"] = true
		x.starts["ga"] += 3
		if x.back(x.runner()); x.order() != "join da, start da" {
			t.Fatal(x.order())
		}
	})
	t.Run("the daemon started with its guest", func(t *testing.T) {
		x := gone(t, nodeA)
		x.up["ga"], x.up["da"] = true, true
		x.starts["ga"]++
		rep, err := x.runner().Back(t.Context())
		if fails(t, rep, err, ErrOperator, "da runs, and this run did not start it"); len(x.did) != 0 {
			t.Fatal(x.order())
		}
	})
	t.Run("the old launch again", func(t *testing.T) {
		x := gone(t, nodeC)
		x.starts["gc"]--
		rep, err := x.runner().Back(t.Context())
		fails(t, rep, err, ErrOperator, "which is the one before")
	})
	t.Run("an older disk", func(t *testing.T) {
		x := gone(t, nodeB)
		x.version = 1 // so that it names its journals
		x.status = func(n string, l *admin.ReplicationLag) {
			if n == nodeB {
				l.Entries = []admin.LagEntry{{ReplicaNode: nodeA, StreamOrigin: nodeB, StreamJournal: "j-" + nodeB, OwedTail: 7}}
			}
		}
		rep, err := x.runner().Back(t.Context())
		fails(t, rep, err, ErrOperator, "the disk of db is older")
	})
	t.Run("while another node is down", func(t *testing.T) {
		x := gone(t, nodeB)
		x.up["gc"] = false
		rep, err := x.runner().Back(t.Context())
		if fails(t, rep, err, ErrOperator, "gc went down"); len(x.did) != 0 {
			t.Fatal(x.order())
		}
	})
	t.Run("without all copies", func(t *testing.T) {
		x := gone(t, nodeB)
		x.status = func(n string, l *admin.ReplicationLag) {
			for i := range l.Entries {
				if n == nodeC && l.Entries[i].ReplicaNode == nodeB {
					l.Entries[i].Through = 2
				}
			}
		}
		rep, err := x.runner().Back(t.Context())
		if fails(t, rep, err, ErrWaiting, "not every copy is there yet"); rep.Phase != Returning {
			t.Fatal(rep.Phase)
		}
		x.status = nil
		x.back(x.runner())
	})
}

// The roles at the end are those that the daemons say, and not those that were to be.
func TestTheRolesBehindIt(t *testing.T) {
	x := newTrio(t, nodeA, 2)
	x.plan = func(p *admin.TakeoverPlan) error {
		if x.over {
			p.Found.A, p.Found.B = p.Found.B, p.Found.A
		}
		return nil
	}
	rep, err := x.runner().Down(t.Context())
	fails(t, rep, err, ErrOperator, "roles are not those")
}

func TestManifestsOfOneNode(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(*Manifest)
		text string
	}{
		"unknown node":              {func(m *Manifest) { m.Maintain = vol }, "is not the node of a daemon"},
		"a leader":                  {func(m *Manifest) { m.Targets[9].Role = Leader }, "one third on three nodes"},
		"a stop of another daemon":  {func(m *Manifest) { m.Targets[9].Commands[Stop] = []string{"/bin/echo"} }, `a daemon has no operation "stop" here`},
		"a stop of another guest":   {func(m *Manifest) { m.Targets[6].Commands[Stop] = []string{"/bin/echo"} }, `a guest has no operation "stop" here`},
		"a stop of its own guest":   {func(m *Manifest) { m.Targets[5].Commands[Stop] = []string{"/bin/echo"} }, `a guest has no operation "stop" here`},
		"a stop of etcd":            {func(m *Manifest) { m.Targets[2].Commands[Stop] = []string{"/bin/echo"} }, `a coordination has no operation "stop" here`},
		"a takeover elsewhere":      {func(m *Manifest) { m.Targets[9].Commands[Takeover] = []string{"/bin/echo"} }, `a daemon has no operation "takeover" here`},
		"no takeover":               {func(m *Manifest) { delete(m.Targets[7].Commands, Takeover) }, "no command for takeover"},
		"no join":                   {func(m *Manifest) { delete(m.Targets[8].Commands, Join) }, "no command for join"},
		"client at another node":    {func(m *Manifest) { m.Targets[0].Node = vol }, "is not the node of a daemon"},
		"no plan of the third one":  {func(m *Manifest) { delete(m.Targets[9].Commands, Plan) }, "no command for plan"},
		"a guest with a role":       {func(m *Manifest) { m.Targets[6].Role = Third }, `role "third"`},
		"a daemon with no role":     {func(m *Manifest) { m.Targets[9].Role = "x" }, `role "x"`},
		"client nowhere":            {func(m *Manifest) { m.Targets[0].Node = "" }, "node:"},
		"a client that stays stops": {func(m *Manifest) { m.Targets[0].Node = nodeC }, `a client has no operation "stop" here`},
	} {
		t.Run(name, func(t *testing.T) {
			m := nodeManifest(t.TempDir(), nodeB, 2)
			if err := m.Validate(); err != nil {
				t.Fatal(err)
			}
			if c.do(&m); m.Validate() == nil || !strings.Contains(m.Validate().Error(), c.text) {
				t.Fatalf("not %q: %v", c.text, m.Validate())
			}
		})
	}
	m := nodeManifest(t.TempDir(), nodeC, 2)
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	if m.Targets[0].Node = nodeC; m.Validate() == nil || !strings.Contains(m.Validate().Error(), "serves no client") {
		t.Fatal(m.Validate())
	}
}

// Each command takes only the manifest that is for it, and the hash of a manifest for a power-off is what it was before there was a maintenance.
func TestTheCommandsOfOneNode(t *testing.T) {
	write := func(m Manifest) (path, hash string) {
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		path = filepath.Join(t.TempDir(), "m.json")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if hash, err = m.Hash(); err != nil {
			t.Fatal(err)
		}
		return path, hash
	}
	one, oneHash := write(nodeManifest(t.TempDir(), nodeB, 2))
	all, allHash := write(manifest(t.TempDir()))
	for _, c := range []struct {
		op, path, hash string
		want           error
	}{
		{"power-off", one, oneHash, errOne}, {"power-on", one, oneHash, errOne}, {"node-down", all, allHash, errAll}, {"node-up", all, allHash, errAll},
		{"node-up", one, oneHash, os.ErrNotExist}, {"node-down", one, oneHash, ErrOperator}, // what echo says is no word
	} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		var out, said bytes.Buffer
		if err := CLI(ctx, []string{c.op, "-manifest", c.path, "-sha256", c.hash}, &out, &said); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", c.op, err)
		}
		if err := CLI(ctx, []string{c.op, "-manifest", c.path, "-sha256", "x"}, &out, &said); err == nil || !strings.Contains(err.Error(), "not the one that was reviewed") {
			t.Errorf("%s with another hash: %v", c.op, err)
		}
		cancel()
	}
	raw, _ := json.Marshal(manifest("/x"))
	if bytes.Contains(raw, []byte("maintain")) || bytes.Contains(raw, []byte("writes_stop")) {
		t.Errorf("a manifest for a power-off has got another hash: %s", raw)
	}
}

// A client that had to move is mounted again at its old node while the pair takes over.
func TestAClientAtTheOldNode(t *testing.T) {
	x := newTrio(t, nodeB, 2)
	x.after = func(_ Target, op string) error {
		x.up["user"] = x.up["user"] || op == Takeover
		return nil
	}
	rep, err := x.runner().Down(t.Context())
	if fails(t, rep, err, ErrOperator, "user is up user-1, and this run did not open it"); rep.Phase != Opening {
		t.Fatal(rep.Phase)
	}
	x.up["user"] = false
	x.down(x.runner())
}

// The daemon ends by itself between the drain and its stop: that is what was to come, and is only noted.
func TestTheDaemonEndsBehindTheDrain(t *testing.T) {
	x := newTrio(t, nodeA, 2)
	r := x.runner()
	r.Say = func(s string) {
		if s == string(NodeStopping) {
			x.up["da"] = false
		}
	}
	if rep := x.down(r); !slices.Contains(rep.Notes, "da ended by itself behind the drain") || slices.Contains(x.did, "stop da") {
		t.Fatalf("%+v: %s", rep, x.order())
	}
}

// What was to go on and did not ends the call, behind the takeover and at the end.
func TestTheOthersGoDownMeanwhile(t *testing.T) {
	for name, c := range map[string]struct {
		at   string // the effect behind which it happens
		do   func(*trio)
		want error
		text string
	}{
		"the partner in the takeover":     {"takeover da", func(x *trio) { x.up["dc"] = false }, ErrOperator, "dc went down"},
		"the guest in another launch":     {"takeover da", func(x *trio) { x.starts["gc"]++ }, ErrOperator, "gc runs in launch"},
		"a client behind it":              {"start user2", func(x *trio) { x.up["user"] = false }, ErrOperator, "user is down"},
		"etcd behind it":                  {"start user2", func(x *trio) { x.up["e1"] = false }, ErrWaiting, "e1 is down"},
		"the gate of the new pair":        {"start user2", gateOf(nodeC), ErrWaiting, "dc does not serve"},
		"the gate before the clients":     {"takeover da", gateOf(nodeA), ErrWaiting, "da does not serve"},
		"the guest starts again at once":  {"start user2", func(x *trio) { x.up["gb"] = true; x.starts["gb"]++ }, ErrOperator, "gb is up"},
		"back: the partner":               {"start db", func(x *trio) { x.up["da"] = false }, ErrOperator, "da went down"},
		"back: the node itself":           {string(NodeWhole), func(x *trio) { x.up["db"] = false }, ErrOperator, "db is down"},
		"back: a client":                  {"start db", func(x *trio) { x.up["user"] = false }, ErrOperator, "user is down"},
		"back: the node has no session":   {"start db", func(x *trio) { x.status = alone(nodeB) }, ErrWaiting, "db: [it has no session"},
		"back: the node has other volume": {"start db", func(x *trio) { x.status = other(nodeB) }, ErrOperator, "db has volume"},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTrio(t, nodeB, 2)
			done := false
			x.after = func(d Target, op string) error {
				if op+" "+d.Name == c.at && !done {
					done = true
					c.do(x)
				}
				return nil
			}
			rep, err := x.runner().Down(t.Context())
			if strings.HasPrefix(name, "back") {
				if err != nil {
					t.Fatal(err)
				}
				r := x.runner()
				r.Say = func(s string) {
					if s == c.at {
						c.do(x)
					}
				}
				rep, err = r.Back(t.Context())
			}
			fails(t, rep, err, c.want, c.text)
		})
	}
}

func gateOf(at string) func(*trio) {
	return func(x *trio) {
		x.status = func(n string, l *admin.ReplicationLag) {
			if n == at && x.over {
				l.EtcdGate.State = "CLOSED"
			}
		}
	}
}

func alone(at string) func(string, *admin.ReplicationLag) {
	return func(n string, l *admin.ReplicationLag) {
		if n == at {
			l.Disconnected = []string{nodeC}
		}
	}
}

func other(at string) func(string, *admin.ReplicationLag) {
	return func(n string, l *admin.ReplicationLag) {
		if n == at {
			l.Takeover.Loaded.Volume = nodeA
		}
	}
}
