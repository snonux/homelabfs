package powercycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// inPhase does this once the run says that phase.
func inPhase(r *Runner, p Phase, do func()) *Runner {
	r.Say = func(s string) {
		if s == string(p) {
			do()
		}
	}
	return r
}

// The third node would get a role in the takeover. What stands against that shows while all three still run, or when nobody serves any more.
func TestNoNodeGoesIfTheThirdCannotTakeItsPart(t *testing.T) {
	status := func(f func(*admin.ReplicationLag)) func(*trio) {
		return func(x *trio) {
			x.status = func(n string, l *admin.ReplicationLag) {
				if n == nodeC {
					f(l)
				}
			}
		}
	}
	blocked := func(p *admin.TakeoverPlan) error {
		if p.Found.Node != nodeA && p.Found.Node != nodeB { // one that is asked beside the leader, also if B leads nothing
			p.Blocks = append(p.Blocks, admin.PlanLine{Name: "NO_BASE"})
		}
		return nil
	}
	for name, c := range map[string]struct {
		do   func(*trio)
		text string
	}{
		"a mark":             {status(func(l *admin.ReplicationLag) { l.Marked = make([]admin.MarkedJournal, 1) }), "dc: 1 journals"},
		"a mark unread":      {status(func(l *admin.ReplicationLag) { l.MarkedUnread = "io" }), "dc: 0 journals"},
		"a refused copy":     {status(func(l *admin.ReplicationLag) { l.Copies = make([]admin.RefusedCopy, 1) }), "dc: it does not rest"},
		"no earlier journal": {status(func(l *admin.ReplicationLag) { l.EarlierUnknown = "x" }), "dc: it does not know"},
		"its base":           {func(x *trio) { x.plan = blocked }, "NO_BASE"},
	} {
		for _, gone := range []string{nodeA, nodeB} {
			for _, at := range []Phase{Planned, NodeStopping} {
				t.Run(fmt.Sprint(name, " ", daemons[gone], " ", at), func(t *testing.T) {
					x := newTrio(t, gone, 2)
					r := x.runner()
					if at == Planned {
						c.do(x)
					} else {
						inPhase(r, at, func() { c.do(x) })
					}
					rep, err := r.Down(t.Context())
					if fails(t, rep, err, ErrWaiting, c.text); rep.Phase != at || slices.Contains(x.did, "stop "+daemons[gone]) || at == Planned && len(x.did) != 0 {
						t.Fatalf("%+v: %s", rep, x.order())
					}
				})
			}
		}
	}
	// B has a part in the takeover of A too, and is not the one that leads it.
	x := newTrio(t, nodeA, 2)
	x.plan = func(p *admin.TakeoverPlan) error {
		if p.Found.Node == nodeB {
			p.Blocks = []admin.PlanLine{{Name: "ROOM"}}
		}
		return nil
	}
	rep, err := x.runner().Down(t.Context())
	if fails(t, rep, err, ErrWaiting, "db could have no part in a takeover: [{Name:ROOM"); len(x.did) != 0 {
		t.Fatal(x.order())
	}
}

// Another node went away since the daemon of the third one ended, or nobody can say: then the guest of the third one is not stopped.
func TestNoGuestStopsWhileAnotherNodeIsAway(t *testing.T) {
	away := func(x *trio) { x.up["gb"], x.up["db"] = false, false }
	for name, c := range map[string]struct {
		do   func(*trio)
		want error
		text string
	}{
		"away":               {away, ErrOperator, "gb went down"},
		"its daemon":         {func(x *trio) { x.up["da"] = false }, ErrOperator, "da went down"},
		"does not serve":     {func(x *trio) { x.status = func(_ string, l *admin.ReplicationLag) { l.EtcdGate.State = "CLOSED" } }, ErrWaiting, "da does not serve"},
		"coordination":       {func(x *trio) { x.up["e0"] = false }, ErrWaiting, "e0 is down"},
		"unknown":            {func(x *trio) { x.seeing = unknown("gb") }, ErrWaiting, "gb is unknown"},
		"its daemon unknown": {func(x *trio) { x.seeing = unknown("db") }, ErrWaiting, "db is unknown"},
		"another launch":     {func(x *trio) { x.starts["gc"]++ }, ErrOperator, "somebody started it"},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTrio(t, nodeC, 4)
			x.after = func(d Target, op string) error {
				if op+d.Name == Stop+"dc" {
					c.do(x)
				}
				return nil
			}
			for range 2 { // the same call again changes nothing
				rep, err := x.runner().Down(t.Context())
				if fails(t, rep, err, c.want, c.text); x.order() != "stop dc" || rep.Phase != NodeStopping {
					t.Fatalf("%+v: %s", rep, x.order())
				}
			}
		})
	}
	x := newTrio(t, nodeC, 4) // it ended by itself
	rep, err := inPhase(x.runner(), NodeStopping, func() { x.up["dc"] = false; away(x) }).Down(t.Context())
	if fails(t, rep, err, ErrOperator, "gb went down"); len(x.did) != 0 {
		t.Fatal(x.order())
	}
}

// A stop that never came to the node says nothing. The same call looks at everything again, however late it is given.
func TestAStopThatNeverCame(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(*trio, *Runner)
		want error
		text string
	}{
		"a mark": {func(x *trio, _ *Runner) {
			x.status = func(n string, l *admin.ReplicationLag) { l.Marked = make([]admin.MarkedJournal, len(n)/36) }
		}, ErrWaiting, "1 journals"},
		"a block": {func(x *trio, _ *Runner) {
			x.plan = func(p *admin.TakeoverPlan) error { p.Blocks = []admin.PlanLine{{Name: "ROOM"}}; return nil }
		}, ErrWaiting, "ROOM"},
		"another launch": {func(x *trio, _ *Runner) { x.starts["dc"]++ }, ErrOperator, "dc: not the launch"},
		"no time":        {func(_ *trio, r *Runner) { r.Remaining = 90 * time.Second }, ErrDeadline, "the stop and what follows it"},
	} {
		for _, gone := range []string{nodeA, nodeB} {
			t.Run(name+" "+daemons[gone], func(t *testing.T) {
				x := newTrio(t, gone, 2)
				x.before = func(d Target, op string) (bool, error) {
					if d.Name == daemons[gone] && op == Stop {
						return false, errors.New("no route to host")
					}
					return true, nil
				}
				rep, err := x.runner().Down(t.Context())
				fails(t, rep, err, ErrWaiting, "no route to host")
				x.before = nil
				r := x.runner()
				c.do(x, r)
				rep, err = r.Down(t.Context())
				if fails(t, rep, err, c.want, c.text); slices.Contains(x.did, "stop "+daemons[gone]) {
					t.Fatal(x.order())
				}
			})
		}
	}
}

// A third node that came back often has more journals than a status shows. What is not CURRENT is shown first.
func TestAThirdNodeWithManyJournals(t *testing.T) {
	for last, want := range map[string]string{"CURRENT": "", "BEHIND": "dc: its status has no room"} {
		x := newTrio(t, nodeC, 4)
		x.status = func(n string, l *admin.ReplicationLag) {
			if n == nodeC {
				for i, o := range []string{nodeA, nodeB} {
					l.Entries = append(l.Entries, admin.LagEntry{ReplicaNode: o, StreamOrigin: nodeC, StreamJournal: "j", OwedTail: 3, Through: 3, State: []string{"CURRENT", last}[i]})
				}
				l.Omitted = 2
			}
		}
		rep, err := x.runner().Down(t.Context())
		if want == "" && err != nil {
			t.Fatal(err)
		} else if want != "" {
			fails(t, rep, err, ErrWaiting, want)
		}
	}
}

// A plan counts only if it is one of the node that was asked, and ended well or says what is in the way.
func TestAPlanThatSaysNothing(t *testing.T) {
	for text, plan := range map[string]func(*admin.TakeoverPlan) error{
		"the plan of dc is one of node": func(p *admin.TakeoverPlan) error {
			if p.Found.Node == nodeC {
				p.Found.Node = nodeA
			}
			return nil
		},
		"exit 2": func(p *admin.TakeoverPlan) error {
			if p.Found.Node == nodeC {
				p.Blocks = nil
				return errors.New("exit 2")
			}
			return nil
		},
	} {
		x := newTrio(t, nodeB, 2)
		x.plan = plan
		if _, err := x.runner().Down(t.Context()); err == nil || !strings.Contains(err.Error(), text) || len(x.did) != 0 {
			t.Errorf("not %q: %v; %s", text, err, x.order())
		}
	}
	x := newTrio(t, nodeC, 4) // without a takeover the command has the names of now
	x.down(x.runner())
	x.plan = func(p *admin.TakeoverPlan) error { p.Blocks = []admin.PlanLine{{Name: "OTHER_AUTHORITY"}}; return nil }
	rep, err := x.runner().Back(t.Context())
	fails(t, rep, err, ErrWaiting, "OTHER_AUTHORITY")
}

func unknown(name string) func(Target) (string, error) {
	return func(d Target) (string, error) {
		if d.Name == name {
			return "?", nil
		}
		return "", nil
	}
}

// The broker stops the guest for the attempt of an earlier call. Until it is down, it answers nothing about its daemon, and the next call waits for that.
func TestTheGuestIsOnItsWayDown(t *testing.T) {
	for _, gone := range []string{nodeA, nodeB} {
		for _, late := range []time.Duration{20 * time.Second, time.Hour} {
			t.Run(fmt.Sprint(daemons[gone], " ", late), func(t *testing.T) {
				x := newTrio(t, gone, 2)
				ctx, cancel := context.WithCancel(t.Context())
				x.after = func(_ Target, op string) error {
					if op == Takeover {
						cancel()
					}
					return nil
				}
				if rep, err := x.runner().Down(ctx); err == nil || rep.Phase != Recovering || x.attempt == "" {
					t.Fatal(rep, err)
				}
				began := x.now
				x.after, x.seeing = nil, func(d Target) (string, error) {
					switch {
					case x.now.Sub(began) >= late:
						return "", nil
					case d.Name == daemons[gone]:
						return "", errors.New("connection reset by peer")
					case d.Name == guests[gone]:
						return "up " + guestID(fmt.Sprint(d.Name, "-", 1)), nil
					}
					return "", nil
				}
				if late == time.Hour {
					rep, err := x.runner().Down(t.Context())
					fails(t, rep, err, ErrWaiting, "it has to be down until the pair has taken over")
					if took := x.now.Sub(began); took < seconds(x.m.Limits.Guest) || took > seconds(x.m.Limits.Guest)+time.Minute {
						t.Errorf("it gave up after %s", took)
					}
					return
				}
				x.down(x.runner())
				if n := strings.Count(x.order(), Takeover); n != 1 {
					t.Errorf("%d takeovers: %s", n, x.order())
				}
			})
		}
	}
}

// A stop shows no effect in time, a client comes back, and then the daemon ends all the same. It gets no role again, so the run goes on.
func TestAStopThatComesLate(t *testing.T) {
	for _, gone := range []string{nodeA, nodeB} {
		t.Run(daemons[gone], func(t *testing.T) {
			x := newTrio(t, gone, 2)
			x.before = func(d Target, op string) (bool, error) { return d.Name != daemons[gone] || op != Stop, nil } // the signal is taken, and no more
			rep, err := x.runner().Down(t.Context())
			if fails(t, rep, err, ErrWaiting, "had no effect"); rep.Phase != NodeStopping {
				t.Fatal(rep.Phase)
			}
			x.up["user"] = true
			if rep, err = x.runner().Down(t.Context()); rep.Phase != Draining {
				t.Fatalf("%+v, %v", rep, err)
			}
			x.up[daemons[gone]], x.before = false, nil
			rep, err = x.runner().Down(t.Context())
			if fails(t, rep, err, ErrOperator, "user is up user-1, and this run did not open it"); rep.Phase != Opening {
				t.Fatal(rep.Phase)
			}
			x.up["user"] = false // a person did it: there was no server to end with
			rep, err = x.runner().Down(t.Context())
			if err != nil || !rep.Complete || rep.Drained || len(rep.Unclean) != 1 || !strings.Contains(rep.Unclean[0], "ended late") {
				t.Fatalf("%+v, %v", rep, err)
			}
		})
	}
	x := newTrio(t, nodeB, 2) // but not with a partner missing
	x.before = func(d Target, op string) (bool, error) { return op != Stop || d.Name != "db", nil }
	_, _ = x.runner().Down(t.Context())
	x.up["user"] = true
	_, _ = x.runner().Down(t.Context())
	x.up["db"], x.up["dc"] = false, false
	rep, err := x.runner().Down(t.Context())
	if fails(t, rep, err, ErrOperator, "db, dc went down before the first stop"); rep.Phase != Draining {
		t.Fatal(rep.Phase)
	}
	x = newTrio(t, nodeB, 2) // and not if nobody asked it to end
	rep, err = inPhase(x.runner(), Draining, func() { x.up["db"] = false }).Down(t.Context())
	if fails(t, rep, err, ErrOperator, "db went down before the first stop"); rep.Phase != Draining {
		t.Fatal(rep.Phase)
	}
}

// The new partner has a role now, and is no longer judged as a node that only keeps copies. The one that is back has to be fit for the next takeover.
func TestTheClusterIsNotWholeWithAnIllNode(t *testing.T) {
	status := func(at string, f func(*admin.ReplicationLag)) func(*trio) {
		return func(x *trio) {
			x.status = func(n string, l *admin.ReplicationLag) {
				if n == at {
					f(l)
				}
			}
		}
	}
	of := func(state string) func(*admin.ReplicationLag) {
		return func(l *admin.ReplicationLag) { l.Entries[0].State = state }
	}
	for name, c := range map[string]struct {
		do   func(*trio)
		text string
	}{
		"earlier":            {status(nodeC, func(l *admin.ReplicationLag) { l.EarlierUnknown = "x" }), "dc: it does not know"},
		"copies":             {status(nodeC, func(l *admin.ReplicationLag) { l.Copies = make([]admin.RefusedCopy, 1) }), "dc: it does not rest"},
		"omitted":            {status(nodeC, func(l *admin.ReplicationLag) { l.Omitted = 7 }), "dc: its status has no room"},
		"nothing":            {status(nodeC, func(l *admin.ReplicationLag) { l.Entries = nil }), "dc: it names nothing"},
		"never leads":        {status(nodeC, func(l *admin.ReplicationLag) { l.Takeover.Restart = "x" }), "dc: this launch can never lead"},
		"conflict":           {status(nodeC, of("CONFLICT")), "is CONFLICT"},
		"lost":               {status(nodeA, of("LOST")), "is LOST"},
		"the node: a mark":   {status(nodeB, func(l *admin.ReplicationLag) { l.Marked = make([]admin.MarkedJournal, 1) }), "db: [1 journals"},
		"the node: its base": {func(x *trio) { x.plan = base }, "db could have no part in a takeover: [{Name:NO_BASE"},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTrio(t, nodeB, 2)
			x.down(x.runner())
			c.do(x)
			rep, err := x.runner().Back(t.Context())
			fails(t, rep, err, ErrWaiting, c.text)
			x.status, x.plan = nil, nil
			x.back(x.runner())
		})
	}
}

func base(p *admin.TakeoverPlan) error {
	if p.Found.Node == nodeB {
		p.Blocks = append(p.Blocks, admin.PlanLine{Name: "NO_BASE"})
	}
	return nil
}

// No daemon is stopped without the time to give its role to another one.
func TestNoStopWithoutTheTimeForTheTakeover(t *testing.T) {
	x := newTrio(t, nodeA, 2)
	r := x.runner()
	r.Remaining = 90 * time.Second
	rep, err := r.Down(t.Context())
	if fails(t, rep, err, ErrDeadline, "from the first client to the takeover"); len(x.did) != 0 {
		t.Fatal(x.order())
	}
	r = x.runner()
	inPhase(r, NodeStopping, func() { x.now = r.end.Add(-seconds(x.m.stopping() - 1)) })
	rep, err = r.Down(t.Context())
	if fails(t, rep, err, ErrDeadline, "the stop and what follows it"); slices.Contains(x.did, "stop da") {
		t.Fatal(x.order())
	}
	x.down(x.runner())

	m := nodeManifest(t.TempDir(), nodeA, 2)
	l := m.Limits
	if m.Seconds = 2*l.Client + l.Drain + 2*l.Daemon + l.Recover; m.Validate() != nil {
		t.Fatal(m.Validate())
	}
	if m.Seconds--; m.Validate() == nil || !strings.Contains(m.Validate().Error(), "is less than the") {
		t.Fatal(m.Validate())
	}
	m = nodeManifest(t.TempDir(), nodeC, 2)
	if m.Seconds = l.Drain + l.Daemon + l.Guest; m.Validate() != nil {
		t.Fatal(m.Validate())
	}
	if m.Seconds--; m.Validate() == nil {
		t.Fatal("no time for the guest")
	}

	y, _, _ := twoTrios(t, nodeB, [3]string{nodeB, nodeC, nodeA})
	l = y.m.Limits
	if y.m.Seconds = 4*l.Client + 2*l.Drain + 4*l.Daemon + l.Recover; y.m.Validate() != nil {
		t.Fatal(y.m.Validate())
	}
	if y.m.Seconds--; y.m.Validate() == nil {
		t.Fatal("no time for the second volume")
	}
	y.m.Seconds += 1000
	r = y.runner()
	a := y.of[0].(*trio)
	inPhase(r, NodeStopping, func() { a.now = r.end.Add(-seconds(y.m.stopping() - 1)) })
	rep, err = r.Down(t.Context())
	if fails(t, rep, err, ErrDeadline, "the stop and what follows it"); strings.Contains(y.order(), "stop db") {
		t.Fatal(y.order())
	}
}

// What is wrong ends the call in the phase where it is, and not one later.
func TestWhereItEnds(t *testing.T) {
	for name, c := range map[string]struct {
		gone string
		at   Phase
		do   func(*trio)
		want error
		text string
		not  string
	}{
		"a daemon began again before the clients close": {nodeB, Quiescing, func(x *trio) { x.starts["da"]++ }, ErrOperator, "da: not the launch", "stop user"},
		"a daemon began again before the drain":         {nodeC, Draining, func(x *trio) { x.starts["da"]++ }, ErrOperator, "da: not the launch", "stop dc"},
		"the leader's guest in another launch":          {nodeB, Recovering, func(x *trio) { x.starts["ga"]++ }, ErrOperator, "ga runs in launch", "takeover da"},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTrio(t, c.gone, 2)
			rep, err := inPhase(x.runner(), c.at, func() { c.do(x) }).Down(t.Context())
			if fails(t, rep, err, c.want, c.text); rep.Phase != c.at || slices.Contains(x.did, c.not) {
				t.Fatalf("%+v: %s", rep, x.order())
			}
		})
	}
	for _, f := range []func(*admin.ReplicationLag){
		func(l *admin.ReplicationLag) { l.EtcdGate.State = "CLOSED" },
		func(l *admin.ReplicationLag) { l.Enabled = false },
		func(l *admin.ReplicationLag) { l.Stopped = "x" },
		func(l *admin.ReplicationLag) { l.Takeover.Stopped = &admin.HeldAlso{} },
	} {
		x := newTrio(t, nodeB, 2)
		x.status = func(_ string, l *admin.ReplicationLag) {
			if x.over {
				f(l)
			}
		}
		rep, err := x.runner().Down(t.Context())
		if fails(t, rep, err, ErrWaiting, "does not serve"); rep.Phase != Opening || slices.Contains(x.did, "start user") {
			t.Fatalf("%+v: %s", rep, x.order())
		}
	}
	for at, not := range map[Phase]string{NodeStarting: "start gb", Returning: "start db"} {
		x := newTrio(t, nodeB, 2)
		x.down(x.runner())
		rep, err := inPhase(x.runner(), at, func() { x.up["e0"] = false }).Back(t.Context())
		if fails(t, rep, err, ErrWaiting, "e0 is down"); rep.Phase != at || slices.Contains(x.did, not) {
			t.Fatalf("%+v: %s", rep, x.order())
		}
	}
}

// Two volumes: one that cannot follow keeps the other one running, also right before the first stop.
func TestNoVolumeStopsIfAnotherCannotFollow(t *testing.T) {
	x, _, b := twoTrios(t, nodeB, [3]string{nodeA, nodeB, nodeC})
	r := inPhase(x.runner(), NodeStopping, func() {
		b.plan = func(p *admin.TakeoverPlan) error { p.Blocks = []admin.PlanLine{{Name: "ROOM"}}; return nil }
	})
	rep, err := r.Down(t.Context())
	if fails(t, rep, err, ErrWaiting, "volume "+vol2); strings.Contains(x.order(), "stop db") {
		t.Fatal(x.order())
	}
	b.plan = nil
	b.up["user"] = true // a client of the second one is back
	rep, err = x.runner().Down(t.Context())
	if fails(t, rep, err, ErrWaiting, "the drain begins again: user.2"); strings.Contains(x.order(), "stop db") {
		t.Fatal(x.order())
	}
	x.ends(x.runner().Down)
}

// What was found for one volume alone is in the report of all.
func TestTheReportIsOfAllVolumes(t *testing.T) {
	x, _, _ := twoClusters(t)
	x.ends(x.runner().Off)
	path := filepath.Join(x.m.StateDir, "power.json")
	raw, err := os.ReadFile(path) //nolint:gosec // of this test
	if err != nil {
		t.Fatal(err)
	}
	var s State
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	s.Parts[vol2].Unclean = []string{"x"}
	writes := func() {
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writes()
	if rep, err := x.runner().Look(t.Context()); err != nil || rep.Drained || !slices.Equal(rep.Unclean, []string{"x"}) {
		t.Fatalf("%+v, %v", rep, err)
	}
	s.Version = 1 // it knew one volume
	writes()
	if _, err := x.runner().On(t.Context()); err == nil || !strings.Contains(err.Error(), "the build that began the run") {
		t.Fatal(err)
	}

	z := newTrio(t, nodeB, 2)
	r := inPhase(z.runner(), Quiescing, func() {
		z.seeing = func(d Target) (string, error) {
			if d.Name == "db" {
				z.seeing = nil // and the report finds all as it should be
				return "", fmt.Errorf("%w: /x/observe-db", ErrChanged)
			}
			return "", nil
		}
	})
	rep, err := r.Down(context.Background())
	if fails(t, rep, err, ErrOperator, "/x/observe-db"); len(z.did) != 0 {
		t.Fatal(z.order())
	}
}

// No approval is for the launch of a guest that has to run on, also if it is only for a question: the same file then serves for the stop.
func TestNoApprovalForAGuestThatStays(t *testing.T) {
	for name, c := range map[string]struct {
		launch string
		want   string
	}{
		"of the new partner": {guestID("gc-1"), "gc has to run on"},
		"of the leader":      {guestID("ga-1"), "ga has to run on"},
		"of one before":      {guestID("gc-0"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTrio(t, nodeB, 2)
			x.status = func(_ string, l *admin.ReplicationLag) {
				if at := l.Takeover.Controller; at.Attempt != "" && !at.Over && at.Approval == nil {
					at.Approval = &admin.TakeoverApproval{File: "approval/x-1", Node: nodeC, Launch: c.launch}
				}
			}
			rep, err := x.runner().Down(t.Context())
			if c.want == "" && err != nil {
				t.Fatal(err)
			} else if c.want != "" {
				fails(t, rep, err, ErrOperator, c.want)
			}
		})
	}
}

// One look at a disk can be too short for its journals, and the next one goes on. So such a block is asked about again, and any other one at once holds.
func TestAPlanThatNeedsASecondLook(t *testing.T) {
	for block, c := range map[string]struct{ bad, asks int }{"WAITING(discovery)": {2, 3}, "DISK_HANGS": {1, 2}, "ROOM": {1, 1}, "WAITING(partner-unavailable)": {1000, 0}} {
		for _, at := range []string{nodeA, nodeC} {
			t.Run(block+" "+daemons[at], func(t *testing.T) {
				x := newTrio(t, nodeB, 2)
				asks, first := 0, true
				x.plan = func(p *admin.TakeoverPlan) error {
					if p.Found.Node == at && first {
						if asks++; asks <= c.bad {
							p.Blocks = append(p.Blocks, admin.PlanLine{Name: block})
							return errors.New("exit 1")
						}
					}
					return nil
				}
				r := inPhase(x.runner(), Quiescing, func() { first = false })
				rep, err := r.Down(t.Context())
				if c.asks != 0 && asks != c.asks {
					t.Fatalf("%d plans: %v", asks, err)
				}
				if c.asks > 1 {
					if err != nil {
						t.Fatal(err)
					}
				} else if fails(t, rep, err, ErrWaiting, block); len(x.did) != 0 {
					t.Fatal(x.order())
				}
			})
		}
	}
}
