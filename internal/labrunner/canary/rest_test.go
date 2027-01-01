package canary

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/labrunner"
	"git.buetow.org/homelabfs/internal/labrunner/powercycle"
)

// The fake cluster runs no script of a node. So each part whose loss only a machine would show is named here: the step, and what its script and its
// question for the effect have to have.
func TestWhatOnlyAMachineWouldMiss(t *testing.T) {
	s := testSite(t)
	for _, x := range []struct {
		e                  Exercise
		step, script, seen string
		judge              bool
	}{
		{Fence, "takeover", "takeover-start", "replication-lag", false},
		{Fence, "cut", "from any to 192.0.2.11 ", "hfs-canary-cut-done", false},
		{Fence, "cut", "from any to 192.0.2.12 ", "-done", false},
		{Fence, "cut", "tcp from any to 192.0.2.31 dst-port 2379", "-done", false},
		{Fence, "writer-goes-on", "${rounds} + 5", "", false},
		{Fence, "mount-a", "nolock,hard,", "", false},
		{Fence, "mount-c", "noac,lookupcache=none", "", false},
		{Fence, "writer", "writer.py", "writer-1.said.pid", false},
		{Fence, "holder", "holder.py", "holder-1.said.pid", false},
		{Fence, "a-starts", "replication-serve", "replication-serve", false},
		{Restore, "barrier", "snapshot barrier", "snapshot status", false},
		{Restore, "acknowledge", "[ $n = 9 ]", "", false},
		{Restore, "fetch-shelf", "-cf - set bundle", "", false},
		{Restore, "sums", "${sums}", "", true},
		{Restore, "forged", "if true && ", "", true},
		{Restore, "bundle-check", "${signer}", "", true},
		{Restore, "wrong-signer", "exit 1", "", true},
		{Restore, "compare", "", "", true},
		{Remove, "datasets-gone-b", `"$(zfs get -Hp -o value guid hfsdata0/data/hfs-run-7/00000001-n-b)" = ${guid_b_data} ]`, "", false},
		{Remove, "datasets-gone-b", "is not of this run", "", false},
		{Remove, "stop-a", "is not of this run", "", false},
		{Deploy, "first-start-a", "--ordered-formation-dir", "log.first", false},
		{Deploy, "across", "across.py", "", true},
	} {
		p := planOf(t, s, x.e)
		i := p.index(x.step)
		if i < 0 {
			t.Errorf("no %s", x.step)
			continue
		}
		if g := p.Steps[i]; !strings.Contains(g.Script, x.script) || !strings.Contains(g.Seen, x.seen) || (x.seen == "") != (g.Seen == "") || g.Judge != x.judge {
			t.Errorf("%s: %q, seen %q, judge %v", x.step, g.Script, g.Seen, g.Judge)
		}
	}
	p := planOf(t, s, Remove)
	for i, name := range []string{"stop-c", "stop-b", "stop-a"} {
		if at := p.index(name); at != p.index("stop-c")+i || p.Steps[at].At != s.Nodes[2-i].Name {
			t.Errorf("%s ends the daemon of %s at %d: A is the last", name, p.Steps[at].At, at)
		}
	}
}

// One answer for each check that looks right but for one thing.
func TestAChecksOneThing(t *testing.T) {
	w := newWorld(t)
	w.passes(Deploy, 1)
	r := w.r
	r.state.Values["attempt_before"], r.state.Values["incarnation_a"] = attemptID, "n-atrue"
	right := w.a
	w.a.OwnerPartner.Node = w.a.Admitted[2]
	w.encodes()
	wrong := string(w.raw)
	w.a = right
	w.encodes()
	plan := func(at int) string {
		return w.text(admin.TakeoverPlan{Found: admin.TakeoverFound{Node: w.s.Nodes[at].ID, Installed: true, A: &admin.PlanLaunch{Node: w.s.Nodes[0].ID}, B: &admin.PlanLaunch{Node: w.s.Nodes[1].ID}}})
	}
	gate := w.text(admin.Response{Version: 1, ReplicationLag: &admin.ReplicationLag{Enabled: true, NotInstalled: &admin.NotInstalled{}, EtcdGate: &admin.EtcdGate{State: "OPEN"}}})
	base := strings.Replace(w.answer(Step{Check: "base"}), ".successor-cd", ".successor-xx", 1)
	tree := map[string]seenFile{}
	for n, f := range w.tree() {
		tree[n] = f.seenFile
	}
	h := tree["tree-1/deep/er/holes"]
	h.SHA256 = ""
	tree["tree-1/deep/er/holes"] = h
	for name, x := range map[string][2]string{
		"auth-partner":  {"authority", wrong},
		"not-installed": {"open", gate},
		"asked-at":      {"unblocked", plan(1)},
		"attempt-old":   {"attempt-new", w.status(2, true, true)},
		"copied-new":    {"copied-c", w.status(2, true, true)},
		"launch-err":    {"launch", "{}\n"},
		"owner-word":    {"owner", "\n"},
		"base":          {"base", base},
		"pending":       {"forgotten", `{"phase":"RELEASED","release_pending":true}`},
		"oracle-hole":   {"oracle", w.text(tree)},
	} {
		if _, err := checks[x[0]](r, []byte(x[1])); err == nil {
			t.Errorf("%s passes", name)
		}
	}
	v, err := checks["attempt-before"](r, []byte(w.status(2, false, false)))
	if err != nil || v["incarnation_a"] != "n-afalse" {
		t.Errorf("incarnation: %v %v", v, err)
	}
	if _, err := fill("${x}", map[string]string{"x": "a; b"}); err == nil {
		t.Error("fill")
	}
	ok := Step{Name: "x", At: "client", Does: "d", Script: "s", Limit: 1, Text: "a"}
	two := ok
	two.From = "b"
	if (Plan{Steps: []Step{ok}}).check(w.s) != nil || (Plan{Steps: []Step{ok, ok}}).check(w.s) == nil || (Plan{Steps: []Step{two}}).check(w.s) == nil {
		t.Error("check of a plan")
	}
	if same(map[string]seenFile{".": {}}, map[string]seenFile{".": {Mode: 0o700}}) == nil {
		t.Error("nothing compared")
	}
	if _, err := (&limited{w: io.Discard, left: 1, strict: true}).Write([]byte("ab")); err == nil {
		t.Error("strict")
	}
}

// What a failed, a passed or a removed run does not take any more.
func TestWhatNoLongerFits(t *testing.T) {
	no := func(w *world, e Exercise, want error) {
		t.Helper()
		n := len(w.did)
		if _, err := w.run(e, 1); !errors.Is(err, want) || len(w.did) != n {
			t.Errorf("%s: %v", e, err)
		}
	}
	w := newWorld(t)
	w.passes(Deploy, 1)
	w.before = func(s Step) error {
		if s.Name == "quiet" {
			return errors.New("no")
		}
		return nil
	}
	_, _ = w.run(Fence, 1)
	no(w, Restore, errOrder)
	no(w, Load, errOrder)

	w = newWorld(t)
	w.passes(Deploy, 1)
	if _, err := w.again().GiveUp(Deploy, 1); err == nil {
		t.Error("a PASS is given up")
	}
	site := w.s
	w.s.Limits.Settle++
	no(w, Load, ErrOther)
	w.s = site
	w.passes(Load, 1)
	if err := errors.Join(os.MkdirAll(w.s.Power.StateDir, 0o700), os.WriteFile(w.s.Power.StateDir+"/power.json", []byte("{"), 0o600)); err != nil {
		t.Fatal(err)
	}
	no(w, Remove, errOrder)
	_ = os.Remove(w.s.Power.StateDir + "/power.json")
	w.passes(Remove, 1)
	no(w, Join, errOrder)
	if _, err := w.again().Manifest(); !errors.Is(err, errOrder) {
		t.Error("a manifest of what is gone")
	}
}

// The file of the state knows of a step before its effect is there: what a killed call leaves.
func TestTheStateComesFirst(t *testing.T) {
	w := newWorld(t)
	w.before = func(s Step) error {
		var st State
		if err := labrunner.ReadJSON(w.s.StateDir+"/canary.json", &st); err != nil {
			t.Error(err)
			return nil
		}
		d := st.Records[len(st.Records)-1].Steps
		if i := slices.IndexFunc(d, func(d Done) bool { return d.Name == s.Name }); i < 0 || !d[i].Ended.IsZero() {
			t.Errorf("%s has its effect before the file knows of it", s.Name)
		}
		return nil
	}
	w.passes(Deploy, 1)

}

// Nobody begins an effect again as long as nobody can say whether it is there, and a person who ends a call costs no try.
func TestNoAnswerIsNoNo(t *testing.T) {
	w := newWorld(t)
	w.passes(Deploy, 1)
	first := true
	w.before = func(s Step) error {
		if s.Name == "holder" && first {
			first = false
			return errNoAnswer
		}
		return nil
	}
	_, _ = w.run(Fence, 1)
	w.client = func(_ context.Context, script string, _ io.Reader, _ io.Writer) error {
		if strings.Contains(script, "echo yes") {
			return errNoAnswer
		}
		return nil
	}
	if _, err := w.run(Fence, 1); err == nil || slices.Contains(w.did, "holder") {
		t.Errorf("it starts a second one without an answer: %v", err)
	}
	w.client = nil
	ctx, cancel := context.WithCancel(t.Context())
	w.before = func(Step) error { cancel(); return context.Canceled }
	h, _ := planOf(t, w.s, Fence).Hash()
	x, _ := w.again().Run(ctx, Fence, 1, h)
	if d := x.Steps[len(x.Steps)-1]; d.Tries != 2 {
		t.Errorf("a call that a person ended is a try: %+v", d)
	}
}

// A program that died ends its question at once.
func TestDiedIsNotAskedAgain(t *testing.T) {
	w := newWorld(t)
	w.passes(Deploy, 1)
	n := 0
	w.says = func(s Step, old string) string {
		if s.Name == "writer-goes-on" {
			n++
			if n < 3 {
				return "Traceback\ndied\n"
			}
		}
		return old
	}
	if _, err := w.run(Fence, 1); !errors.Is(err, ErrFail) || n != 1 {
		t.Errorf("asked %d times: %v", n, err)
	}
}

// The report says what nobody saw, and nothing of what another build did.
func TestTheReportIsHonest(t *testing.T) {
	w := newWorld(t)
	w.passes(Deploy, 1)
	w.says = func(s Step, old string) string {
		if s.Name == "owner-lives" {
			return "ended\n"
		}
		return old
	}
	w.passes(Fence, 1)
	rep, err := w.again().Report()
	if i := slices.IndexFunc(rep.Cases, func(c Case) bool { return c.ID == "fence" }); err != nil || rep.Cases[i].Why == "" {
		t.Errorf("nobody says that the owner had ended: %v", err)
	}

	w.again()
	if err := w.r.open(false); err != nil {
		t.Fatal(err)
	}
	w.r.state.Records[0].Plan = strings.Repeat("0", 64)
	if err := errors.Join(w.r.save(), w.r.lock.Close()); err != nil {
		t.Fatal(err)
	}
	if rep, err := w.again().Report(); err != nil || rep.Cases[0].Shows != "" || rep.Cases[0].Why == "" {
		t.Errorf("it says what another build showed: %v %+v", err, rep.Cases[0])
	}
}

// A file that changed behind the deployment does not go into the bundle, and a run goes on by its own plan only.
func TestChangedMeanwhile(t *testing.T) {
	w := newWorld(t)
	w.passes(Deploy, 1)
	if err := os.WriteFile(w.s.Keep.Files[0].Path, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.run(Restore, 1); !errors.Is(err, powercycle.ErrChanged) {
		t.Errorf("a changed file goes into the bundle: %v", err)
	}
	w.again()
	if err := w.r.open(false); err != nil {
		t.Fatal(err)
	}
	w.r.state.Records[1].Plan = strings.Repeat("0", 64)
	if err := errors.Join(w.r.save(), w.r.lock.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.run(Restore, 1); !errors.Is(err, ErrOther) {
		t.Errorf("it goes on by another plan: %v", err)
	}
}

// The manifest is of the load that passed, and starts the daemons for a cold start.
func TestTheManifestIsOfTheLastLoad(t *testing.T) {
	w := newWorld(t)
	w.passes(Deploy, 1)
	w.before = func(s Step) error {
		if s.Name == "program-writer" {
			return errNoAnswer
		}
		return nil
	}
	_, _ = w.run(Load, 1)
	if _, err := w.again().GiveUp(Load, 1); err != nil {
		t.Fatal(err)
	}
	w.before = nil
	w.passes(Load, 2)
	m, err := w.again().Manifest()
	raw, _ := json.Marshal(m)
	if err != nil || !strings.Contains(string(raw), "writer-2.said") || strings.Contains(string(raw), "writer-1.said") || !strings.Contains(string(raw), "--cold") {
		t.Errorf("%v %s", err, raw)
	}
}

// The two pieces of a script that decide whether a file is whole and whether a program died.
func TestPiecesOfScripts(t *testing.T) {
	dir := t.TempDir()
	sh := func(script, in string) (string, error) {
		cmd := exec.Command("/bin/sh", "-c", "set -eu; "+script)
		cmd.Stdin = strings.NewReader(in)
		out, err := cmd.Output()
		return string(out), err
	}
	to := dir + "/file"
	whole := strings.ReplaceAll(put(to), "${input}", hexOfText("whole"))
	if _, err := sh(whole, "who"); err == nil {
		t.Error("half a file passes")
	}
	if left, _ := filepath.Glob(dir + "/*"); len(left) != 0 {
		t.Error(left)
	}
	if _, err := sh(whole, "whole"); err != nil {
		t.Error(err)
	}
	if i, err := os.Stat(to); err != nil || i.Mode().Perm() != 0o600 {
		t.Error(i, err)
	}
	said := dir + "/said"
	_ = os.WriteFile(said, []byte("ROUND 0 1\nTraceback (most recent\nX\n"), 0o600)
	if out, _ := sh(lives(said)+"echo up", ""); !strings.HasSuffix(out, "died\n") {
		t.Errorf("%q", out)
	}
}

// A site with one thing wrong, and a login that leaves nothing behind.
func TestSitesAndLogins(t *testing.T) {
	for what, slip := range map[string]func(*Site){
		"a node named r2": func(s *Site) {
			s.Nodes[0].Name = "r2"
			s.Power.Guests["r2"] = s.Power.Guests["n-a"]
			delete(s.Power.Guests, "n-a")
		},
		"UUID":       func(s *Site) { s.Volume = "ABCDEF00-0000-4000-8000-000000000003" },
		"fence_dir":  func(s *Site) { s.Nodes[1].FenceDir = "fence" },
		"own oracle": func(s *Site) { s.Keep.Files = append(s.Keep.Files, Paper{"oracle", "/opt/x", strings.Repeat("0", 64)}) },
		"both":       func(s *Site) { s.Keep.Files = append(s.Keep.Files, Paper{"hosts", "/opt/x", strings.Repeat("0", 64)}) },
	} {
		s := testSite(t)
		slip(&s)
		if s.Validate() == nil {
			t.Errorf("%s passes", what)
		}
	}
	s := testSite(t)
	dir := filepath.Dir(s.StateDir)
	_ = os.WriteFile(dir+"/conf", []byte("a"), 0o600)
	s.Files = append(s.Files, powercycle.File{Path: dir + "/conf", SHA256: hexOfText("b")})
	s.Client.Login = []string{"/bin/echo", "-F" + dir + "/conf"}
	if err := (Commands{s}).Run(t.Context(), "client", "x", nil, io.Discard); !errors.Is(err, powercycle.ErrChanged) {
		t.Errorf("a changed file of a login: %v", err)
	}
	login := dir + "/login"
	_ = os.WriteFile(login, []byte("#!/bin/sh\nsh -c \"$1\"\n"), 0o700)
	raw, _ := os.ReadFile(login)
	s.Files, s.Client.Login = append(s.Files, powercycle.File{Path: login, SHA256: hexOfText(string(raw))}), []string{login}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_ = (Commands{s}).Run(ctx, "client", "(sleep 1; touch "+dir+"/late) & wait", nil, io.Discard)
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(dir + "/late"); err == nil {
		t.Error("what the login began goes on")
	}
}
