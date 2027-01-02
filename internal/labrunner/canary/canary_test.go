package canary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/labrunner"
	"git.buetow.org/homelabfs/internal/labrunner/powercycle"
)

var all = []Exercise{Deploy, Restore, Load, Fence, Join, Remove}

func planOf(t *testing.T, s Site, e Exercise) Plan {
	t.Helper()
	p, err := PlanOf(s, e, 1)
	if err != nil {
		t.Fatalf("%s: %v", e, err)
	}
	return p
}

// The same site gives the same plan, each script is whole for a shell, and every value that a script has comes from an earlier step.
func TestPlans(t *testing.T) {
	s := testSite(t)
	known := map[string]bool{"plan": true}
	gives := map[string][]string{"authority": {"authority", "closure"}, "attempt-before": {"attempt_before", "incarnation_a"}, "launch": {"launch_a"}, "begun": {"attempt"}, "count": {"rounds"}, "base": {"base1", "base2"}, "signer": {"signer"}, "sums": {"sums"}}
	for _, n := range []string{"a", "b", "c"} {
		for _, role := range roles {
			gives["guids-"+n] = append(gives["guids-"+n], "guid_"+n+"_"+role)
		}
	}
	for _, e := range all {
		p, again := planOf(t, s, e), planOf(t, s, e)
		h1, err1 := p.Hash()
		h2, err2 := again.Hash()
		if h1 != h2 || err1 != nil || err2 != nil || p.Shows == "" || len(p.NotShown) == 0 {
			t.Errorf("%s: %s and %s, %q", e, h1, h2, p.Shows)
		}
		var read Plan
		if err := json.Unmarshal([]byte(p.String()), &read); err != nil || !reflect.DeepEqual(read, p) {
			t.Errorf("%s: what a person reads is not the plan: %v", e, err)
		}
		for _, x := range p.Steps {
			for _, script := range []string{x.Script, x.Seen} {
				if script == "" {
					continue
				}
				for _, v := range variable.FindAllStringSubmatch(script, -1) {
					if !known[v[1]] && (v[1] != "input" || script == x.Seen || x.Text == "" && x.File == nil && x.From == "") {
						t.Errorf("%s %s: nobody has found %s", e, x.Name, v[1])
					}
				}
				if raw, err := exec.Command("/bin/sh", "-n", "-c", variable.ReplaceAllString(script, "value")).CombinedOutput(); err != nil { //nolint:gosec // it reads only
					t.Errorf("%s %s: %v %s", e, x.Name, err, raw)
				}
				// "! a; b" goes on if a holds, as set -e does not see it.
				for _, part := range strings.Split(script, "; ") {
					if strings.HasPrefix(part, "! ") && !strings.Contains(part, "||") && !strings.Contains(part, "&&") && !strings.HasSuffix(script, part) {
						t.Errorf("%s %s: nothing ends at %q", e, x.Name, part)
					}
				}
			}
			for _, v := range gives[x.Check] {
				known[v] = true
			}
		}
	}
	other := s
	other.Limits.Command++
	a, _ := planOf(t, s, Remove).Hash()
	b, _ := planOf(t, other, Remove).Hash()
	if a == b {
		t.Error("another site has the same plan")
	}
	for _, e := range []Exercise{Restore, Load, Fence} {
		one := planOf(t, s, e)
		two, err := PlanOf(s, e, 2)
		if err != nil || reflect.DeepEqual(one.Steps, two.Steps) {
			t.Errorf("%s: a second attempt has the files of the first one: %v", e, err)
		}
	}
	for _, x := range []struct {
		e Exercise
		n int
	}{{Deploy, 2}, {Fence, 0}, {Fence, maxAttempt + 1}, {"other", 1}} {
		if _, err := PlanOf(s, x.e, x.n); err == nil {
			t.Errorf("there is a plan of %v", x)
		}
	}
}

// Each of these is one slip in a site that else passes.
func TestSitesThatAreRefused(t *testing.T) {
	for what, slip := range map[string]func(*Site){
		"not disposable":            func(s *Site) { s.Disposable = false },
		"another version":           func(s *Site) { s.Version = 2 },
		"two nodes":                 func(s *Site) { s.Nodes = s.Nodes[:2] },
		"the same node twice":       func(s *Site) { s.Nodes[1].ID = s.Nodes[0].ID },
		"the same address":          func(s *Site) { s.Nodes[1].Address = s.Nodes[0].Address },
		"the client is a node":      func(s *Site) { s.Client.Address = s.Nodes[2].Address },
		"the same name":             func(s *Site) { s.Client.Name = s.Nodes[2].Name },
		"no UUID":                   func(s *Site) { s.Volume = "volume" },
		"the volume is the cluster": func(s *Site) { s.Volume = s.Cluster },
		"a shell in a path":         func(s *Site) { s.Nodes[0].Dir = "/hfsdata0/$(reboot)" },
		"a space in a path":         func(s *Site) { s.Program = "/opt/a b" },
		"a path with ..":            func(s *Site) { s.Nodes[0].Dir = "/hfsdata0/../etc" },
		"a top directory":           func(s *Site) { s.Nodes[0].Dir = "/etc" },
		"no room for a socket":      func(s *Site) { s.Nodes[1].Dir = "/hfsdata0/" + strings.Repeat("a", 80) },
		"a relative path":           func(s *Site) { s.Client.Dir = "run/here" },
		"fences in control":         func(s *Site) { s.Nodes[1].FenceDir = s.Nodes[1].Dir + "/control/fence" },
		"a pool with an @":          func(s *Site) { s.Nodes[1].Pool = "a@b" },
		"no launch":                 func(s *Site) { s.Nodes[1].Launch = "" },
		"a login by a shell":        func(s *Site) { s.Nodes[0].Login = []string{"/bin/sh", "-c"} },
		"a login nobody compares":   func(s *Site) { s.Nodes[0].Login = []string{"/home/x/login"} },
		"no login":                  func(s *Site) { s.Nodes[0].Login = nil },
		"a machine of production":   func(s *Site) { s.Nodes[0].Login = []string{"/usr/bin/ssh", "-F", s.Files[1].Path, "r2"} },
		"no hash of the program":    func(s *Site) { s.SHA256 = "" },
		"a small port":              func(s *Site) { s.Port = 80 },
		"one port for both":         func(s *Site) { s.Port = s.NFSPort },
		"no run_k":                  func(s *Site) { s.RunK = 0 },
		"guests that were fenced":   func(s *Site) { s.NewGuests = false },
		"no etcd":                   func(s *Site) { s.Etcd.Endpoints = nil },
		"etcd in the clear":         func(s *Site) { s.Etcd.Endpoints[0] = "http://192.0.2.30:2379" },
		"etcd by a name":            func(s *Site) { s.Etcd.Endpoints[0] = "https://etcd:2379" },
		"etcd on a node":            func(s *Site) { s.Etcd.Endpoints[0] = "https://192.0.2.10:2379" },
		"one key for two":           func(s *Site) { s.Etcd.OperatorKey = s.Etcd.DaemonKey },
		"no limit":                  func(s *Site) { s.Limits.Recover = 0 },
		"the sealer is a node":      func(s *Site) { s.Keep.Sealer.Name = s.Nodes[0].Name },
		"the store is the client":   func(s *Site) { s.Keep.Store.Name = s.Client.Name },
		"the store has a program":   func(s *Site) { s.Keep.Store.Program = "/opt/hfs/homelabfs" },
		"the sealer has none":       func(s *Site) { s.Keep.Sealer.Program = "" },
		"recovery is root":          func(s *Site) { s.Keep.Recovery.UID = 0 },
		"a program of another name": func(s *Site) { s.Program = "/opt/hfs/hfs-1.2" },
		"a file of a login":         func(s *Site) { s.Nodes[0].Login = []string{"/usr/bin/ssh", "-F", "/opt/ssh.conf", "n-a"} },
		"an option with a file": func(s *Site) {
			s.Nodes[0].Login = []string{"/usr/bin/ssh", "-F", s.Files[1].Path, "-oUserKnownHostsFile=/opt/known", "n-a"}
		},
		"ssh as it is set up":       func(s *Site) { s.Nodes[0].Login = []string{"/usr/bin/ssh", "n-a"} },
		"ssh by a file of anywhere": func(s *Site) { s.Nodes[0].Login = []string{"/usr/bin/ssh", "-F", "conf", "n-a"} },
		"a private key": func(s *Site) {
			s.Files = append(s.Files, powercycle.File{Path: "/opt/key", SHA256: s.SHA256})
			s.Nodes[0].Login = append(s.Nodes[0].Login[:3:3], "-i", "/opt/key", "n-a")
		},
		"a role without a word":      func(s *Site) { s.Keep.Without = s.Keep.Without[1:] },
		"no oracle":                  func(s *Site) { s.Keep.Without[0].Role = "oracle" },
		"a bundle without keys":      func(s *Site) { s.Keep.Files = s.Keep.Files[:1] },
		"a config of a person":       func(s *Site) { s.Keep.Files[0].Role = "config" },
		"a reason with a space":      func(s *Site) { s.Keep.Without[0].Reason = "no reason" },
		"a guest without a start":    func(s *Site) { delete(s.Power.Guests[s.Nodes[1].Name], "start") },
		"two guests":                 func(s *Site) { delete(s.Power.Guests, s.Nodes[1].Name) },
		"power in the same state":    func(s *Site) { s.Power.StateDir = s.StateDir },
		"no etcd to power off":       func(s *Site) { s.Power.Coordination = nil },
		"a power-off by force":       func(s *Site) { s.Power.Coordination[0].Commands["stop"] = []string{"/bin/kill", "-9", "1"} },
		"a harness nobody compares":  func(s *Site) { s.Files = nil },
		"a harness that is no file":  func(s *Site) { s.Power.Harness = "hfs-lab" },
		"the same dir for two files": func(s *Site) { s.Etcd.ControllerCert = s.Etcd.DaemonCert },
	} {
		s := testSite(t)
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
		slip(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: it passes", what)
		}
	}
}

// done are the steps in the order of their effects, each once.
func (w *world) done(from int, p Plan) {
	w.t.Helper()
	var want []string
	for _, x := range p.Steps {
		if x.At != here && x.Group == "" {
			want = append(want, x.Name)
		}
	}
	got := slices.DeleteFunc(slices.Clone(w.did[from:]), func(name string) bool { return p.Steps[p.index(name)].Group != "" })
	if !slices.Equal(slices.Compact(got), want) {
		w.t.Errorf("the order was %v, and not %v", got, want)
	}
}

// A call may end before or behind each step, with the machine gone or the person gone. The next one goes on, and no effect is had twice.
func TestAnInterruptionAnywhere(t *testing.T) {
	for _, e := range []Exercise{Deploy, Restore, Fence, Remove} {
		for _, behind := range []bool{false, true} {
			t.Run(fmt.Sprint(e, behind), func(t *testing.T) {
				w := newWorld(t)
				if e != Deploy {
					w.passes(Deploy, 1)
				}
				from, hit, calls := len(w.did), map[string]bool{}, 0
				fault := func(s Step) error {
					if hit[s.Name] {
						return nil
					}
					hit[s.Name] = true
					return errNoAnswer
				}
				if behind {
					w.after = fault
				} else {
					w.before = fault
				}
				for {
					x, err := w.run(e, 1)
					if err == nil {
						if x.Result != Pass || x.Why != "" {
							t.Fatalf("%+v", x)
						}
						break
					}
					if calls++; calls > 200 || x.Result != Incomplete || errors.Is(err, ErrFail) {
						t.Fatalf("after %d calls: %v %+v", calls, err, x.Result)
					}
					// Another exercise does not begin meanwhile.
					if _, err := w.run(Remove, 1); e != Remove && !errors.Is(err, errOrder) {
						t.Fatalf("remove: %v", err)
					}
				}
				p := planOf(t, w.s, e)
				w.done(from, p)
				if calls < 2 {
					t.Errorf("only %d interruptions", calls)
				}
				if behind && e != Remove && w.seen == 0 {
					t.Error("nobody looked for an effect")
				}
				if _, err := w.run(e, 1); err == nil {
					t.Error("it ends twice")
				}
			})
		}
	}
}

func TestTheOrderOfExercises(t *testing.T) {
	w := newWorld(t)
	refuses := func(e Exercise, n int) {
		t.Helper()
		before := len(w.did)
		if _, err := w.run(e, n); !errors.Is(err, errOrder) || len(w.did) != before {
			t.Errorf("%s %d: %v", e, n, err)
		}
	}
	for _, e := range []Exercise{Restore, Load, Fence, Join, Remove} {
		refuses(e, 1)
	}
	w.passes(Deploy, 1)
	refuses(Restore, 2)
	w.passes(Restore, 1)
	w.passes(Restore, 2)
	w.passes(Fence, 1)
	for _, e := range []Exercise{Restore, Load} {
		refuses(e, map[Exercise]int{Restore: 3, Load: 1}[e])
	}
	refuses(Fence, 2)
	w.passes(Remove, 1)
	refuses(Restore, 3)
	refuses(Fence, 1)

	w = newWorld(t)
	w.passes(Deploy, 1)
	w.passes(Load, 1)
	for _, e := range []Exercise{Restore, Fence} {
		refuses(e, 1)
	}
	refuses(Load, 2)
	w.passes(Join, 1)
	refuses(Fence, 1)
	w.passes(Remove, 1)
}

// What failed stays: nothing is removed, and the attempt has no second result.
func TestAFailureIsAResult(t *testing.T) {
	for _, name := range []string{"quiet", "writer-whole", "holder-whole", "holder-whole-still"} {
		w := newWorld(t)
		w.passes(Deploy, 1)
		w.before = func(s Step) error {
			if s.Name == name {
				return errors.New("exit status 1")
			}
			return nil
		}
		x, err := w.run(Fence, 1)
		if !errors.Is(err, ErrFail) || x.Result != Fail || !strings.Contains(x.Why, name) || w.did[len(w.did)-1] == name {
			t.Errorf("%s: %v %+v", name, err, x.Result)
		}
		w.before = nil
		if _, err := w.run(Fence, 1); err == nil {
			t.Error(name + ": it goes on")
		}
		if _, err := w.run(Remove, 1); !errors.Is(err, errOrder) {
			t.Errorf("%s: remove: %v", name, err)
		}
		rep, err := w.again().Report()
		if i := slices.IndexFunc(rep.Cases, func(c Case) bool { return c.ID == "fence" }); err != nil || rep.Cases[i].Result != Fail || rep.Cases[i].Shows != "" {
			t.Errorf("%s: %v %+v", name, err, rep)
		}
	}
}

// Each answer is one that must not pass. want is a judgement, or else nil: then it is asked again or tried again, and never passes either.
func TestAnswersThatDoNotPass(t *testing.T) {
	type slip struct {
		e    Exercise
		step string
		says func(w *world, old string) string
		want error
	}
	status := func(edit func(w *world, c *admin.TakeoverController)) func(*world, string) string {
		return func(w *world, old string) string {
			var a admin.Response
			if err := json.Unmarshal([]byte(old), &a); err != nil {
				w.t.Error(err)
			}
			edit(w, a.ReplicationLag.Takeover.Controller)
			return w.text(a)
		}
	}
	text := func(is string) func(*world, string) string { return func(*world, string) string { return is } }
	for what, x := range map[string]slip{
		"a clock that is off":      {Deploy, "look-b", text(fmt.Sprintln(time.Now().Unix() - 300)), nil},
		"a dataset without a GUID": {Deploy, "datasets-c", text("control 1 -\njournal 2 -\n"), nil},
		"another authority in etcd": {Deploy, "register", func(w *world, old string) string {
			return strings.Replace(old, w.hash, strings.Repeat("00", 32), 1)
		}, ErrFail},
		"the key of the operator stays": {Deploy, "operator-gone", text(""), ErrWaiting},
		"half a record":                 {Deploy, "receipt-b", text(`{"a":1}`), nil},
		"a closed gate":                 {Deploy, "gate-b", func(_ *world, old string) string { return strings.Replace(old, "OPEN", "CLOSED", 1) }, nil},
		"a block": {Deploy, "plan", func(_ *world, old string) string {
			return strings.Replace(old, `"blocks":null`, `"blocks":[{"name":"x"}]`, 1)
		}, nil},
		"other roles": {Deploy, "plan", func(w *world, old string) string {
			a, b := w.s.Nodes[0].ID, w.s.Nodes[1].ID
			return strings.NewReplacer(a, b, b, a).Replace(old)
		}, ErrFail},
		"a takeover before":           {Fence, "attempt-before", status(func(_ *world, c *admin.TakeoverController) { c.Attempt, c.Runs = attemptID, true }), ErrFail},
		"a refusal":                   {Fence, "takeover", text(`{"refused":[{"name":"x"}]}`), nil},
		"the guest of B":              {Fence, "pair-stopped", status(func(w *world, c *admin.TakeoverController) { c.Approval.Node = w.s.Nodes[1].ID }), ErrFail},
		"over too early":              {Fence, "pair-stopped", status(func(_ *world, c *admin.TakeoverController) { c.Over, c.State = true, "FINISHED" }), ErrFail},
		"nobody approves":             {Fence, "approved", status(func(_ *world, c *admin.TakeoverController) { c.Over, c.State = false, "WAITING" }), ErrWaiting},
		"it ended otherwise":          {Fence, "approved", status(func(_ *world, c *admin.TakeoverController) { c.State = "ABORTED" }), ErrFail},
		"another attempt":             {Fence, "approved", status(func(_ *world, c *admin.TakeoverController) { c.Attempt = "other" }), ErrWaiting},
		"A is behind":                 {Fence, "copies-of-b", func(_ *world, old string) string { return strings.Replace(old, "CURRENT", "HOLE", 1) }, nil},
		"nothing about A":             {Fence, "copies-of-c", func(w *world, old string) string { return strings.Replace(old, w.s.Nodes[0].ID, w.s.Nodes[2].ID, 1) }, nil},
		"a file of somewhere else":    {Fence, "base", func(_ *world, old string) string { return strings.ReplaceAll(old, "/control/", "/control/../") }, ErrFail},
		"a set that is lost":          {Restore, "held", text(`{"phase":"ABORTED","abort_reason":"time"}`), ErrFail},
		"a set that was given up":     {Restore, "captured", text(`{"phase":"RELEASED","outcome":"ABORTED"}`), ErrFail},
		"a set that nobody let go of": {Restore, "forgotten", text(`{"phase":"RELEASED","pinned":true}`), nil},
		"a file more": {Restore, "oracle", func(_ *world, old string) string {
			return strings.Replace(old, `{"."`, `{"y":{"kind":"file"},"."`, 1)
		}, ErrFail},
		"a tree without a hard link": {Restore, "oracle", func(_ *world, old string) string { return strings.Replace(old, `tree-1/again":`, `tree-1/other":`, 1) }, nil},
		"a tree that is half made":   {Restore, "oracle", func(_ *world, old string) string { return strings.Replace(old, `"mode":2541`, `"mode":420`, 1) }, nil},
		"another launch of A":        {Fence, "pair-stopped", func(w *world, old string) string { return strings.Replace(old, w.launch(), uuid(w.t, 77), 1) }, ErrFail},
		"A as it was before the cut": {Fence, "copies-of-b", func(_ *world, old string) string { return strings.ReplaceAll(old, "n-atrue", "n-afalse") }, nil},
		"a partner that is gone": {Fence, "copies-of-c", func(_ *world, old string) string {
			return strings.Replace(old, `"disconnected":null`, `"disconnected":["x"]`, 1)
		}, nil},
		"A went down again":      {Fence, "a-serves", text(""), nil},
		"a writer with an error": {Fence, "writer-goes-on", text("Traceback\ndied\n"), ErrFail},
		"B has a block": {Deploy, "plan-b", func(_ *world, old string) string {
			return strings.Replace(old, `"blocks":null`, `"blocks":[{"name":"x"}]`, 1)
		}, nil},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.s.Limits = Limits{Command: 10, Settle: 10, Recover: 10, Return: 10}
			if x.e != Deploy {
				w.passes(Deploy, 1)
			}
			w.says = func(s Step, old string) string {
				if s.Name != x.step {
					return old
				}
				is := x.says(w, old)
				if is == old {
					t.Error("the slip changes nothing")
				}
				return is
			}
			p := planOf(t, w.s, x.e)
			h, _ := p.Hash()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			r := w.again()
			if x.want == ErrWaiting {
				ctx = t.Context()
				r.Pause = time.Second
			}
			rec, err := r.Run(ctx, x.e, 1, h)
			if err == nil || rec.Result == Pass || x.want != nil && !errors.Is(err, x.want) || errors.Is(err, ErrFail) != (x.want == ErrFail) {
				t.Fatalf("%v, %s", err, rec.Result)
			}
			if last := rec.Steps[len(rec.Steps)-1].Name; last != x.step && last != "compare" {
				t.Errorf("it went on to %s", last)
			}
		})
	}
}

// A step that fails three times waits for a person, who names it.
func TestThreeTriesAndAPerson(t *testing.T) {
	w := newWorld(t)
	w.before = func(s Step) error {
		if s.Name == "register" {
			return errors.New("no")
		}
		return nil
	}
	for range maxTries {
		if _, err := w.run(Deploy, 1); err == nil || strings.Contains(err.Error(), "-again") {
			t.Fatal(err)
		}
	}
	w.before = nil
	if _, err := w.run(Deploy, 1); err == nil || !strings.Contains(err.Error(), "-again register") {
		t.Fatal(err)
	}
	h, _ := planOf(t, w.s, Deploy).Hash()
	for name, want := range map[string]bool{"socket-a": false, "other": false, "register": true} {
		r := w.again()
		r.Again = name
		if want {
			continue
		}
		if _, err := r.Run(t.Context(), Deploy, 1, h); err == nil {
			t.Errorf("-again %s", name)
		}
	}
	r := w.again()
	r.Again = "register"
	if x, err := r.Run(t.Context(), Deploy, 1, h); err != nil || x.Result != Pass {
		t.Fatal(err)
	}
}

func TestOneCallOnePlanOneSite(t *testing.T) {
	w := newWorld(t)
	if _, err := w.again().Run(t.Context(), Deploy, 1, strings.Repeat("0", 64)); err == nil || len(w.did) != 0 {
		t.Error("it runs with the hash of another plan")
	}
	if _, err := os.Stat(w.s.StateDir); err == nil {
		t.Error("that made a state")
	}
	w.after = func(Step) error {
		if _, err := (&Runner{Site: w.s, Executor: w, Now: time.Now}).GiveUp(Deploy, 1); err == nil || !strings.Contains(err.Error(), "another call") {
			t.Errorf("two calls: %v", err)
		}
		return errNoAnswer
	}
	if _, err := w.run(Deploy, 1); err == nil {
		t.Fatal("no error")
	}
	w.after = nil
	mine := w.s
	w.s.Limits.Settle++
	if _, err := w.run(Deploy, 1); !errors.Is(err, ErrOther) {
		t.Errorf("another site goes on: %v", err)
	}
	w.s = mine
	x, err := w.again().GiveUp(Deploy, 1)
	if err != nil || x.Result != Fail {
		t.Fatal(err)
	}
	if _, err := w.run(Remove, 1); !errors.Is(err, errOrder) {
		t.Errorf("it removes what somebody gave up: %v", err)
	}
}

func TestReport(t *testing.T) {
	w := newWorld(t)
	is := func(want ...Result) {
		t.Helper()
		rep, err := w.again().Report()
		if err != nil {
			t.Fatal(err)
		}
		var got []Result
		for _, c := range rep.Cases {
			got = append(got, c.Result)
			if (c.Shows != "") != (c.Result == Pass) || c.Result == NotRun && strings.Contains("K01-K05 host-loss", c.ID) && c.Why == "" {
				t.Errorf("%+v", c)
			}
		}
		if !slices.Equal(got, append(want, NotRun, NotRun)) { // K01 to K05 and a physical host are never more than that
			t.Errorf("%v, and not %v", got, want)
		}
	}
	w.passes(Deploy, 1)
	is(Pass, NotRun, NotRun, NotRun, NotRun)
	w.passes(Load, 1)
	m, err := w.again().Manifest()
	if err != nil {
		t.Fatal(err)
	}
	h, _ := m.Hash()
	power := powercycle.State{Version: 2, Parts: map[string]*powercycle.Part{w.s.Volume: {Cut: &powercycle.Cut{}}}, Manifest: h, Run: w.s.derived("power"), Phase: powercycle.Serving, Done: true, Verified: []string{"client"}}
	write := func(edit func(*powercycle.State)) {
		t.Helper()
		s := power
		edit(&s)
		if err := errors.Join(os.MkdirAll(w.s.Power.StateDir, 0o700), labrunner.ReplaceJSON(w.s.Power.StateDir+"/power.json", s)); err != nil {
			t.Fatal(err)
		}
	}
	for _, x := range []struct {
		edit func(*powercycle.State)
		want Result
	}{
		{func(s *powercycle.State) { s.Done = false }, Incomplete},
		{func(s *powercycle.State) { s.Phase = powercycle.Stopped }, Incomplete},
		{func(s *powercycle.State) { s.Verified = nil }, Incomplete},
		{func(s *powercycle.State) { s.Manifest = strings.Repeat("0", 64) }, Incomplete},
		{func(s *powercycle.State) { s.Version = 1 }, Incomplete}, // that one said elsewhere what was unclean
		{func(s *powercycle.State) { s.Parts = nil }, Incomplete},
		{func(s *powercycle.State) { s.Parts = map[string]*powercycle.Part{uuid(t, 98): s.Parts[w.s.Volume]} }, Incomplete},
		{func(s *powercycle.State) { s.Parts = map[string]*powercycle.Part{w.s.Volume: {}} }, Incomplete},
		{func(s *powercycle.State) {
			s.Parts = map[string]*powercycle.Part{w.s.Volume: {Cut: &powercycle.Cut{}, Unclean: []string{"a guest"}}}
		}, Fail},
	} {
		write(x.edit)
		is(Pass, NotRun, Pass, NotRun, x.want)
		if _, err := w.run(Remove, 1); !errors.Is(err, errOrder) {
			t.Errorf("it removes: %v", err)
		}
	}
	write(func(s *powercycle.State) { s.Run = uuid(t, 99) })
	is(Pass, NotRun, Pass, NotRun, NotRun)
	write(func(*powercycle.State) {})
	is(Pass, NotRun, Pass, NotRun, Pass)
	w.passes(Remove, 1)
}

func TestTheManifestOfAPowerOff(t *testing.T) {
	w := newWorld(t)
	if _, err := w.again().Manifest(); err == nil {
		t.Error("there is no volume yet")
	}
	w.passes(Deploy, 1)
	if _, err := w.again().Manifest(); !errors.Is(err, errOrder) {
		t.Errorf("no client is at work: %v", err)
	}
	w.passes(Load, 1)
	m, err := w.again().Manifest()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	if !strings.Contains(string(raw), w.hash) || strings.Contains(string(raw), "${authority") || len(m.Targets) != 8 {
		t.Errorf("%s", raw)
	}
	for _, x := range m.Targets {
		for op, argv := range x.Commands {
			if out, err := exec.Command("/bin/sh", "-n", "-c", argv[len(argv)-1]).CombinedOutput(); err != nil { //nolint:gosec // it reads only
				t.Errorf("%s %s: %s", x.Name, op, out)
			}
		}
	}
	// The command of the power-on for A may be given again, before and behind its end.
	w.before = func(s Step) error {
		if s.Name == "base-2-to-a" && !w.has["base-1-to-a again"] {
			w.has["base-1-to-a again"] = true
			return errNoAnswer
		}
		return nil
	}
	if x, err := w.again().joinsAgain(t.Context()); err == nil || x.Attempt != 1 {
		t.Errorf("%v %+v", err, x)
	}
	for n, want := range []int{1, 2, 3} {
		if x, err := w.again().joinsAgain(t.Context()); err != nil || x.Attempt != want {
			t.Errorf("%d: %v %+v", n, err, x)
		}
	}
	if _, err := w.again().Manifest(); !errors.Is(err, errOrder) {
		t.Errorf("the owner has moved: %v", err)
	}
}

// The client is real here, and only the nodes are not: a holder that gets no answer is a stopped one.
func TestTheClientOfATakeover(t *testing.T) {
	for what, x := range map[string]struct {
		holds, kills bool // the holder gets no answer behind the cut; one of its processes ends
		want         string
	}{"as it should": {true, false, ""}, "A confirms behind the stop": {false, false, "quiet"}, "the client of A ended": {true, true, "holder-whole"}} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.realClient()
			w.passes(Deploy, 1)
			signal := func(what, program string) {
				raw, err := os.ReadFile(filepath.Join(w.s.Client.Dir, program+"-1.said.pid"))
				if err != nil {
					t.Error(err)
					return
				}
				if out, err := exec.Command("/bin/kill", what, "--", "-"+strings.TrimSpace(string(raw))).CombinedOutput(); err != nil { //nolint:gosec // the group that the test started
					t.Errorf("%s: %s", program, out)
				}
			}
			w.before = func(s Step) error {
				switch s.Name {
				case "pair-stopped":
					signal("-STOP", "writer")
					if x.holds {
						signal("-STOP", "holder")
						name := filepath.Join(w.s.Client.Dir, "holder-1.said")
						raw, err := os.ReadFile(name)
						for _, what := range []string{"WRITE", "STORE", "READ"} { // the next call of each, which gets no answer
							raw = fmt.Appendf(raw, "SENT%s 9999 %.3f\n", what, float64(time.Now().UnixMilli())/1000)
						}
						if err := errors.Join(err, os.WriteFile(name, raw, 0o600)); err != nil {
							t.Error(err)
						}
					}
				case "approved":
					signal("-CONT", "writer")
				case "holder-whole":
					if x.kills {
						if out, err := exec.Command("/bin/sh", "-ec", "p=$(cat "+w.s.Client.Dir+"/holder-1.said.pid); k=$(pgrep -g $p | tail -n 1); kill -KILL $k; kill -CONT $p; while [ -e /proc/$k ]; do sleep 0.1; done").CombinedOutput(); err != nil { //nolint:gosec // as above
							t.Errorf("%v %s", err, out)
						}
					}
				}
				return nil
			}
			rec, err := w.run(Fence, 1)
			if x.want == "" && (err != nil || rec.Result != Pass) || x.want != "" && (rec.Result != Fail || !strings.Contains(rec.Why, x.want)) {
				t.Fatalf("%v %+v", err, rec)
			}
			if x.want == "" {
				w.before = nil
				w.passes(Remove, 1)
			}
		})
	}
}

// What the client of a restore makes and sees comes back, and a changed copy does not pass.
func TestTheClientOfARestore(t *testing.T) {
	for what, slip := range map[string]string{"as it was": ":", "a byte": "printf x >>tree-1/empty", "an owner": "chown 7 tree-1/tool", "a mode": "chmod 700 tree-1/tool", "a time": "touch -d @5 tree-1/deep/random",
		"a link that is a copy": "cp -p tree-1/again x; mv x tree-1/again", "another target": "ln -sfn /etc tree-1/away", "a name less": "rm tree-1/deep/er/holes", "a name more": "touch tree-1/more", "a directory": "chmod 700 tree-1/deep/er"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			volume := w.realClient()
			w.passes(Deploy, 1)
			back := filepath.Dir(volume) + "/back"
			sh := func(script string) []byte {
				out, err := exec.Command("/bin/sh", "-ec", script).Output() //nolint:gosec // of this test
				if err != nil {
					t.Error(err)
				}
				return out
			}
			w.before = func(s Step) error {
				if s.Name == "barrier" {
					sh("cp -a " + volume + " " + back + "; cd " + back + "; " + slip + "; chmod 700 .; touch -r " + volume + " .; if [ -e tree-1/more ] || [ ! -e tree-1/deep/er/holes ]; then touch -r " + volume + "/tree-1 tree-1; touch -r " + volume + "/tree-1/deep/er tree-1/deep/er; fi")
				}
				return nil
			}
			w.says = func(s Step, old string) string {
				if s.Name == "fetch-files" {
					return string(sh("tar -C " + back + " --format pax -cf - ."))
				}
				return old
			}
			rec, err := w.run(Restore, 1)
			if slip == ":" && (err != nil || rec.Result != Pass) || slip != ":" && (!errors.Is(err, ErrFail) || !strings.Contains(rec.Why, "compare")) {
				t.Fatalf("%v", err)
			}
			if slip != ":" {
				return
			}
			for _, name := range []string{"files", "shelf", "packs-a"} {
				if _, err := os.Stat(w.s.StateDir + "/kept/" + name); err == nil {
					t.Errorf("%s has files of the volume, and is still there", name)
				}
			}
			if _, err := os.Stat(w.s.StateDir + "/kept/oracle"); err != nil {
				t.Error(err)
			}
		})
	}
}

// holder-check and writer-check say no to each loss, each doubled change and each late word.
func TestTheProgramsSeeIt(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(dir+"/"+name), 0o700), os.WriteFile(dir+"/"+name, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	passes := func(program string, args ...string) bool {
		for i := range args {
			args[i] = dir + "/" + args[i]
		}
		return exec.Command("python3", append([]string{"-c", program}, args...)...).Run() == nil //nolint:gosec // programs of this package
	}
	number := func(n int) string { return fmt.Sprintf("%015d\n", n) + strings.Repeat(".", 4080) }
	said := "HOLDS 0 1.0\nSENTWRITE 1 2.0\nWRITE 1 6.1\nSENTWRITE 2 9.0\nSENTSTORE 1 2.0\nSTORE 1 6.1\nSENTSTORE 2 7.0\nFAILSTORE 2 EIO 7.5\nSENTREAD 1 2.0\nREAD 1 1 12.0\nSENTREAD 2 13\n"
	write("cut", "5.0\n")
	write("stopped", "10.0\n")
	write("over", "20.0\n")
	for what, x := range map[string]struct {
		said, open, mapped string
		ok                 bool
	}{
		"as it should":          {said, number(1), number(1), true},
		"a sent one came":       {said, number(2), number(1), true},
		"a write is lost":       {said, number(0), number(1), false},
		"a store is lost":       {said, number(1), number(0), false},
		"one that nobody sent":  {said, number(1), number(3), false},
		"a torn file":           {said, number(1)[:4000], number(1), false},
		"a late write":          {said + "WRITE 2 10.5\n", number(2), number(1), false},
		"a late store":          {said + "STORE 1 10.5\n", number(1), number(1), false},
		"a late read":           {said + "READ 2 1 20.5\n", number(1), number(1), false},
		"a stale read":          {strings.Replace(said, "READ 1 1 12.0", "READ 1 0 12.0", 1), number(1), number(1), false},
		"a mapped page is gone": {strings.Replace(said, "FAILSTORE 2 EIO 7.5", "FAILSTORE 0 SIGBUS 7.5", 1), number(1), number(1), true},
		"nothing was written":   {"HOLDS 0 1.0\n", number(0), number(0), false},
		"dead before the cut":   {strings.Replace(said, "WRITE 1 6.1", "WRITE 1 4.1", 1), number(1), number(1), false},
		"no write at the cut":   {strings.Replace(said, "SENTWRITE 2 9.0\n", "", 1), number(1), number(1), false},
		"no read at the cut":    {strings.Replace(said, "SENTREAD 2 13\n", "", 1), number(1), number(1), false},
		"it ended by an error":  {said + "AssertionError\n", number(1), number(1), false},
		"an empty line":         {said + "\n", number(1), number(1), false},
	} {
		write("held/open", x.open)
		write("held/mapped", x.mapped)
		write("said", x.said)
		if passes(holderCheck, "held", "said", "cut", "stopped", "over") != x.ok {
			t.Errorf("%s: it should be %v", what, x.ok)
		}
	}
	for what, x := range map[string]struct {
		said, log, saved string
		ok               bool
	}{
		"as it should":      {"ROUND 0 1\nROUND 1 2\nALL 2\n", "0\n1\n", "round 1 ", true},
		"not over":          {"ROUND 0 1\nROUND 1 2\n", "0\n1\n", "round 1 ", false},
		"a line is lost":    {"ROUND 0 1\nROUND 1 2\nALL 2\n", "1\n", "round 1 ", false},
		"a line is doubled": {"ROUND 0 1\nROUND 1 2\nALL 2\n", "0\n1\n1\n", "round 1 ", false},
		"an old file":       {"ROUND 0 1\nROUND 1 2\nALL 2\n", "0\n1\n", "round 0 ", false},
		"an error between":  {"ROUND 0 1\nTraceback\nALL 2\n", "0\n1\n", "round 1 ", false},
		"no round":          {"ALL 0\n", "", "", false},
	} {
		write("written/log", x.log)
		write("written/saved", strings.Repeat(x.saved, 100))
		write("said", x.said)
		if passes(writerCheck, "written", "said") != x.ok {
			t.Errorf("%s: it should be %v", what, x.ok)
		}
	}
	write("written/new", "")
	write("written/log", "0\n1\n")
	write("written/saved", strings.Repeat("round 1 ", 100))
	write("said", "ROUND 0 1\nROUND 1 2\nALL 2\n")
	if passes(writerCheck, "written", "said") {
		t.Error("a name more")
	}
}

// Commands tells a script that says no from a machine that gives no answer.
func TestCommands(t *testing.T) {
	s := testSite(t)
	login := filepath.Dir(s.StateDir) + "/login"
	if err := os.WriteFile(login, []byte("#!/bin/sh\nexec sh -c \"$1\"\n"), 0o700); err != nil { //nolint:gosec // a program of the test
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(login) //nolint:gosec // as above
	s.Files = append(s.Files, powercycle.File{Path: login, SHA256: hexOfText(string(raw))})
	s.Client.Login = []string{login}
	c := Commands{s}
	run := func(ctx context.Context, script string) (string, error) {
		var out bytes.Buffer
		err := c.Run(ctx, "client", script, strings.NewReader("in"), &out)
		return out.String(), err
	}
	if out, err := run(t.Context(), `printf '%s' "it's $(cat)"`); err != nil || out != "it's in" {
		t.Errorf("%q %v", out, err)
	}
	if _, err := run(t.Context(), "echo why >&2; exit 3"); err == nil || errors.Is(err, errNoAnswer) || !strings.Contains(err.Error(), "why") {
		t.Error(err)
	}
	if _, err := run(t.Context(), "exit 255"); !errors.Is(err, errNoAnswer) {
		t.Error(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	begun := time.Now()
	if _, err := run(ctx, "sleep 30 & sleep 30"); !errors.Is(err, errNoAnswer) || time.Since(begun) > 10*time.Second {
		t.Error(err, time.Since(begun))
	}
	if err := c.Run(t.Context(), "nobody", "true", nil, io.Discard); err == nil {
		t.Error("there is no such machine")
	}
	if err := os.WriteFile(login, append(raw, '\n'), 0o700); err != nil { //nolint:gosec // as above
		t.Fatal(err)
	}
	if _, err := run(t.Context(), "true"); !errors.Is(err, powercycle.ErrChanged) {
		t.Errorf("another program than the reviewed one runs: %v", err)
	}
}

func TestCLI(t *testing.T) {
	s := testSite(t)
	file := filepath.Dir(s.StateDir) + "/site.json"
	if err := labrunner.ReplaceJSON(file, s); err != nil {
		t.Fatal(err)
	}
	cli := func(args ...string) (string, string, error) {
		var out, said bytes.Buffer
		err := CLI(t.Context(), args, &out, &said)
		return out.String(), said.String(), err
	}
	out, said, err := cli("canary-plan", "-site", file, "-exercise", "deploy")
	h, _ := planOf(t, s, Deploy).Hash()
	if err != nil || !json.Valid([]byte(out)) || !strings.Contains(said, h) {
		t.Errorf("%v %s", err, said)
	}
	for _, args := range [][]string{{}, {"canary-plan"}, {"canary-plan", "-site", file}, {"canary-other", "-site", file}, {"canary-run", "-site", file, "-exercise", "deploy"}, {"canary-report", "-site", file},
		{"canary-give-up", "-site", file, "-exercise", "deploy"}, {"canary-power-manifest", "-site", file}, {"canary-join", "-site", file}, {"canary-plan", "-site", file, "-exercise", "deploy", "more"}} {
		if _, _, err := cli(args...); err == nil {
			t.Errorf("%q passes", args)
		}
	}
}
