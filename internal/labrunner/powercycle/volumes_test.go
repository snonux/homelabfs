package powercycle

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

const vol2 = "dddddddd-0000-4000-8000-000000000044"

// fake is a cluster or a trio.
type fake interface {
	Executor
	Clock
	rules(t Target, op string)
}

// two are the fakes of two volumes on the same guests. The names of the second one's daemons and clients end with .2.
type two struct {
	t      *testing.T
	m      Manifest
	of     [2]fake
	up     [2]map[string]bool
	starts [2]map[string]int
	did    []string
	before func(t Target, op string) (bool, error)
	after  func(t Target, op string) error
}

// joined makes one manifest of those of two volumes.
func joined(a, b Manifest) Manifest {
	a.Also = []string{vol2}
	a.Targets = slices.Clone(a.Targets)
	for i, t := range a.Targets {
		if t.Kind == Daemon || t.Kind == Client {
			a.Targets[i].Volume = vol
		}
	}
	for _, t := range b.Targets {
		if t.Kind == Daemon || t.Kind == Client {
			t.Name, t.Volume, t.Commands = t.Name+".2", vol2, maps.Clone(t.Commands)
			a.Targets = append(a.Targets, t)
		}
	}
	return a
}

// share makes what the guests and the coordination of one fake are the state of the other's.
func (x *two) share(from, to int) {
	for _, t := range x.m.Targets {
		if t.Kind == Guest || t.Kind == Coordination {
			x.up[to][t.Name], x.starts[to][t.Name] = x.up[from][t.Name], x.starts[from][t.Name]
		}
	}
}

func (x *two) Now() time.Time { return x.of[0].Now() }

func (x *two) Sleep(ctx context.Context, d time.Duration) error {
	err := x.of[0].Sleep(ctx, d)
	x.share(0, 1)
	_ = x.of[1].Sleep(ctx, d)
	x.share(1, 0)
	return err
}

func (x *two) Run(ctx context.Context, t Target, op string) ([]byte, error) {
	effect := op != Observe && op != Status && op != Plan
	if effect && ctx.Err() == nil {
		if x.before != nil {
			if does, err := x.before(t, op); !does {
				return nil, err
			}
		}
		x.did = append(x.did, op+" "+t.Name)
	}
	i := 0
	if t.Volume == vol2 {
		i, t.Name = 1, strings.TrimSuffix(t.Name, ".2")
	} else if effect && t.Volume == "" {
		x.of[1].rules(t, op)
	}
	out, err := x.of[i].Run(ctx, t, op)
	if t.Volume == "" {
		x.share(0, 1)
	}
	if effect && err == nil && x.after != nil {
		err = x.after(t, op)
	}
	return out, err
}

func (x *two) runner() *Runner {
	return &Runner{Manifest: x.m, Executor: x, Clock: x, Say: func(s string) { x.t.Log(s) }}
}

func (x *two) order() string { return strings.Join(x.did, ", ") }

func (x *two) ends(do func(context.Context) (Report, error)) Report {
	x.t.Helper()
	rep, err := do(x.t.Context())
	if err != nil || !rep.Complete || len(rep.Unknown) != 0 || !rep.Drained {
		x.t.Fatalf("%+v, %v", rep, err)
	}
	return rep
}

func twoClusters(t *testing.T) (x *two, a, b *cluster) {
	a, b = newCluster(t), newCluster(t)
	b.status = func(_ string, l *admin.ReplicationLag) { l.Takeover.Loaded.Volume = vol2 }
	return &two{t: t, m: joined(a.m, b.m), of: [2]fake{a, b}, up: [2]map[string]bool{a.up, b.up}, starts: [2]map[string]int{a.starts, b.starts}}, a, b
}

// twoTrios has gone as the partner of the first volume, and in this role of the second one.
func twoTrios(t *testing.T, gone string, second [3]string) (x *two, a, b *trio) {
	a, b = newTrio(t, gone, 2), newTrioOf(t, gone, 2, second)
	b.fenced = a.fenced
	b.status = func(_ string, l *admin.ReplicationLag) { l.Takeover.Loaded.Volume = vol2 }
	m := joined(a.m, b.m)
	for i, g := range m.Targets { // who ends the guest is for all volumes
		if g.Kind == Guest {
			must, _, err := m.views()[0].has(g)
			if err != nil {
				t.Fatal(err)
			}
			m.Targets[i].Commands = map[string][]string{}
			for _, op := range must {
				m.Targets[i].Commands[op] = []string{"/bin/echo", op, g.Name}
			}
		}
	}
	return &two{t: t, m: m, of: [2]fake{a, b}, up: [2]map[string]bool{a.up, b.up}, starts: [2]map[string]int{a.starts, b.starts}}, a, b
}

const (
	twoOff = "stop user, stop user2, stop user.2, stop user2.2, stop da, stop db, stop dc, stop da.2, stop db.2, stop dc.2, stop e0, stop e1, stop ga, stop gb, stop gc"
	twoOn  = "start e0, start e1, start gb, start gc, start ga, start db, start dc, start db.2, start dc.2, takeover dc, takeover dc.2, start ga, join da, start da, join da.2, start da.2, " +
		"start user, verify user, start user2, start user.2, verify user.2, start user2.2"
)

func TestTwoVolumesOffAndOn(t *testing.T) {
	x, _, _ := twoClusters(t)
	x.ends(x.runner().Off)
	if x.order() != twoOff {
		t.Fatal(x.order())
	}
	x.did = nil
	if x.ends(x.runner().On); x.order() != twoOn {
		t.Fatal(x.order())
	}
}

// As TestAnInterruptionAnywhere, also between the volumes.
func TestTwoVolumesWithAnInterruptionAnywhere(t *testing.T) {
	type calls func(*Runner) []func(context.Context) (Report, error)
	power := func(r *Runner) []func(context.Context) (Report, error) {
		return []func(context.Context) (Report, error){r.Off, r.On}
	}
	node := func(r *Runner) []func(context.Context) (Report, error) {
		return []func(context.Context) (Report, error){r.Down, r.Back}
	}
	for name, c := range map[string]struct {
		make func(*testing.T) *two
		do   calls
		want string
	}{
		"power-off": {func(t *testing.T) *two { x, _, _ := twoClusters(t); return x }, power, twoOff + ", " + twoOn},
		"node with a role in both": {func(t *testing.T) *two { x, _, _ := twoTrios(t, nodeB, [3]string{nodeB, nodeC, nodeA}); return x }, node,
			"stop user, stop user2, stop user.2, stop user2.2, stop db, stop db.2, takeover da, takeover da.2, start user, verify user, start user2, start user.2, verify user.2, start user2.2, " +
				"start gb, join db, start db, join db.2, start db.2"},
		"node with a role in one": {func(t *testing.T) *two { x, _, _ := twoTrios(t, nodeC, [3]string{nodeB, nodeC, nodeA}); return x }, node,
			"stop user.2, stop user2.2, stop dc, stop dc.2, takeover db.2, start user.2, verify user.2, start user2.2, start gc, start dc, join dc.2, start dc.2"},
		"node without a role": {func(t *testing.T) *two { x, _, _ := twoTrios(t, nodeC, [3]string{nodeB, nodeA, nodeC}); return x }, node,
			"stop dc, stop dc.2, stop gc, start gc, start dc, start dc.2"},
	} {
		want := strings.Split(c.want, ", ")
		for at := -1; at < len(want); at++ {
			for _, happens := range []bool{false, true} {
				x := c.make(t)
				n, over := 0, at < 0
				var cancel context.CancelFunc
				x.before = func(Target, string) (bool, error) {
					if n++; over || n-1 != at || happens {
						return true, nil
					}
					over = true
					cancel()
					return false, context.Canceled
				}
				x.after = func(Target, string) error {
					if over || n-1 != at {
						return nil
					}
					over = true
					cancel()
					return context.Canceled
				}
				made := 0
				for i := 0; i < 2; made++ {
					ctx, stop := context.WithCancel(t.Context())
					cancel = stop
					rep, err := c.do(x.runner())[i](ctx)
					stop()
					if made > 4 {
						t.Fatalf("%s, effect %d, happened %t: it does not end: %+v, %v", name, at, happens, rep, err)
					}
					if err == nil {
						i++
						if !rep.Complete || !rep.Drained {
							t.Errorf("%s, effect %d, happened %t: %+v", name, at, happens, rep)
						}
					}
				}
				if got := slices.Compact(slices.Clone(x.did)); made != 2+min(at+1, 1) || !slices.Equal(got, want) {
					t.Errorf("%s, effect %d, happened %t: %d calls, %s", name, at, happens, made, x.order())
				}
			}
		}
	}
}

// The second volume is not ready to stop. What the first one has done already stays done, and the next call goes on behind it.
func TestTheSecondVolumeIsNotReady(t *testing.T) {
	for name, make := range map[string]func(*testing.T) (*two, func(*Runner) (Report, error), map[string]bool){
		"power-off": func(t *testing.T) (*two, func(*Runner) (Report, error), map[string]bool) {
			x, _, b := twoClusters(t)
			return x, func(r *Runner) (Report, error) { return r.Off(t.Context()) }, b.up
		},
		"one node": func(t *testing.T) (*two, func(*Runner) (Report, error), map[string]bool) {
			x, _, b := twoTrios(t, nodeB, [3]string{nodeA, nodeB, nodeC})
			return x, func(r *Runner) (Report, error) { return r.Down(t.Context()) }, b.up
		},
	} {
		t.Run(name, func(t *testing.T) {
			x, do, up := make(t)
			first := true
			x.after = func(d Target, op string) error {
				if first && d.Kind == Daemon && op == Stop && d.Volume == vol { // behind the last look of the first volume a client of the second one is back
					first = false
					up["user"] = true
				}
				return nil
			}
			rep, err := do(x.runner())
			fails(t, rep, err, ErrWaiting, "volume "+vol2)
			if rep.Phase != Draining || rep.Drained {
				t.Fatalf("%+v", rep)
			}
			did := len(x.did)
			if rep, err = do(x.runner()); err != nil || !rep.Drained || len(rep.Unclean) != 0 {
				t.Fatalf("%+v, %v", rep, err)
			}
			if again := x.did[did:]; again[0] != "stop user.2" || slices.ContainsFunc(again, func(s string) bool { return strings.HasPrefix(s, "stop d") && !strings.HasSuffix(s, ".2") }) {
				t.Fatal(again)
			}
		})
	}
}

// One volume that is not as it should be keeps the other one running.
func TestNothingStopsIfOneVolumeIsNotWhole(t *testing.T) {
	x, _, b := twoClusters(t)
	b.status = nil // it has the first volume
	rep, err := x.runner().Off(t.Context())
	if fails(t, rep, err, ErrOperator, "the manifest names "+vol2); len(x.did) != 0 {
		t.Fatal(x.order())
	}
	y, _, d := twoTrios(t, nodeB, [3]string{nodeB, nodeC, nodeA})
	d.plan = func(p *admin.TakeoverPlan) error { p.Blocks = []admin.PlanLine{{Name: "ROOM"}}; return nil }
	rep, err = y.runner().Down(t.Context())
	if fails(t, rep, err, ErrWaiting, "ROOM"); len(y.did) != 0 || !strings.Contains(rep.Why, vol2) {
		t.Fatal(y.order(), rep.Why)
	}
}

func TestRolesOfTwoVolumes(t *testing.T) {
	x, _, _ := twoTrios(t, nodeB, [3]string{nodeB, nodeC, nodeA})
	rep := x.ends(x.runner().Down)
	if !maps.Equal(rep.Roles[vol], map[string]string{Sequencer: "da", Partner: "dc", Third: "db"}) ||
		!maps.Equal(rep.Roles[vol2], map[string]string{Sequencer: "dc.2", Partner: "da.2", Third: "db.2"}) {
		t.Fatal(rep.Roles)
	}
}

func TestManifestsOfTwoVolumes(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(*Manifest)
		text string
	}{
		"twice":                {func(m *Manifest) { m.Also[0] = vol }, "is there twice"},
		"no UUID":              {func(m *Manifest) { m.Also[0] = "x" }, "is no UUID"},
		"a daemon of none":     {func(m *Manifest) { m.Targets[7].Volume = "" }, "is none of this manifest"},
		"a guest of one":       {func(m *Manifest) { m.Targets[4].Volume = vol }, "only a daemon and a client have a volume"},
		"a volume without one": {func(m *Manifest) { m.Targets = m.Targets[:len(m.Targets)-1] }, "the daemons are not one"},
		"a volume of one":      {func(m *Manifest) { m.Also = nil }, "only if the manifest has more than one"},
		"no client":            {func(m *Manifest) { m.Targets = slices.Delete(m.Targets, 10, 12) }, "no client target"},
		"other roles": {func(m *Manifest) {
			m.Targets[12].Node, m.Targets[13].Node = m.Targets[13].Node, m.Targets[12].Node
		}, "are not powered off together"},
	} {
		t.Run(name, func(t *testing.T) {
			x, _, _ := twoClusters(t)
			if err := x.m.Validate(); err != nil {
				t.Fatal(err)
			}
			if c.do(&x.m); x.m.Validate() == nil || !strings.Contains(x.m.Validate().Error(), c.text) {
				t.Fatalf("not %q: %v", c.text, x.m.Validate())
			}
		})
	}
	x, _, _ := twoTrios(t, nodeC, [3]string{nodeB, nodeC, nodeA}) // no role in the first, and one in the second: the broker ends its guest
	x.m.Targets[6].Commands[Stop] = []string{"/bin/echo"}
	if err := x.m.Validate(); err == nil || !strings.Contains(err.Error(), `a guest has no operation "stop" here`) {
		t.Fatal(err)
	}
}
