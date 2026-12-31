//go:build linux

package daemoncli

// The whole way of a rollback by its commands (task or3, R5 and R6): a received set in a directory, three real daemons before and behind, a real etcd.

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/snapshot/restore"
)

// ran is a command of the operator. Its answer is what it printed.
func (x *rolling) ran(args ...string) (map[string]any, error) {
	x.t.Helper()
	var out, logs bytes.Buffer
	if err := Run(x.t.Context(), args, &out, &logs); err != nil {
		return nil, err
	}
	var says map[string]any
	if err := json.Unmarshal(out.Bytes(), &says); err != nil {
		x.t.Fatalf("%s: %v: %s", args[0], err, out.String())
	}
	return says, nil
}

func (x *rolling) says(args ...string) map[string]any {
	x.t.Helper()
	says, err := x.ran(args...)
	if err != nil {
		x.t.Fatalf("%v: %v", args, err)
	}
	return says
}

// operator is a person with files, who goes through one rollback after another.
type operator struct {
	*rolling
	at         string // the files
	set        string
	cert, key  string
	old        []oldPlace
	statements []string
	n          int
}

type oldPlace struct {
	config    Config
	statement rollback.Statement // the last one
	gone      bool               // the disk is lost, and the statement is of before
}

func newOperator(x *rolling) *operator {
	x.t.Helper()
	o := &operator{rolling: x, at: x.t.TempDir()}
	if err := os.Chmod(o.at, 0o700); err != nil {
		x.t.Fatal(err)
	}
	o.cert, o.key = x.e.pki.identity(x.t, "root", false)
	o.receives()
	o.states()
	return o
}

func (o *operator) file(name string) string { return filepath.Join(o.at, name) }

func (o *operator) writes(name string, raw []byte, err error) string {
	o.t.Helper()
	if err = errors.Join(err, os.WriteFile(name, raw, 0o600)); err != nil {
		o.t.Fatal(err)
	}
	return name
}

// receives puts the set where rollback-check looks for it. The records and the authority come with the statements.
func (o *operator) receives() {
	o.set = o.target
	laysOut(o.t, o.set, o.received)
}

// laysOut writes what belongs to the set in beside its components, which are in dir.
func laysOut(t *testing.T, dir string, in restore.Input) {
	t.Helper()
	var all []rollback.SetComponent
	for _, c := range in.Components {
		rel, err := filepath.Rel(dir, c.Target)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, rollback.SetComponent{Node: c.Node.String(), Dataset: c.Dataset, Target: rel, DatasetGUID: c.DatasetGUID, SnapshotGUID: c.SnapshotGUID})
	}
	components, err := json.Marshal(all)
	if err = errors.Join(err, os.Mkdir(filepath.Join(dir, rollback.SetInventory), 0o700)); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{rollback.SetComponents: components, rollback.SetAllowlist: in.Allowlist, rollback.SetManifest: in.Manifest, rollback.SetSeal: in.Seal, rollback.SetCoordination: in.Coordination}
	for i, raw := range in.Inventory {
		files[rollback.SetInventory+"/00000"+itoa(i)+".json"] = raw
	}
	for name, raw := range files {
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// states takes the three stopped daemons of now to the old directories, but for those whose disk is lost, and makes new statements of all.
func (o *operator) states(lost ...int) {
	o.t.Helper()
	for m, c := range o.configs {
		if slices.Contains(lost, m) {
			continue
		}
		o.unlocked(m)
		o.old = append(o.old, oldPlace{config: c})
	}
	o.restates()
}

// restates is rollback-state at each old directory that is there.
func (o *operator) restates() {
	o.t.Helper()
	o.statements = nil
	o.n++
	for i := range o.old {
		d := &o.old[i]
		name := o.file("statement-" + itoa(o.n) + "-" + itoa(i))
		if d.gone {
			raw, err := d.statement.Encode()
			o.writes(name, raw, err)
		} else {
			o.says("rollback-state", "--config", configName(d.config), "--set", o.received.Cut.Set.String(), "--out", name)
		}
		var err error
		if d.statement, err = rollback.DecodeStatement(o.reads(name)); err != nil {
			o.t.Fatal(err)
		}
		o.statements = append(o.statements, name)
	}
}

func each(flag string, values []string) (all []string) {
	for _, v := range values {
		all = append(all, flag, v)
	}
	return all
}

// config is that of the new daemon m.
func (o *operator) config(m int) string {
	return filepath.Join(filepath.Dir(o.configs[m].ControlDir), "config.json")
}

func (o *operator) etcd() []string { return []string{"--etcd-cert", o.cert, "--etcd-key", o.key} }

func (o *operator) checks(view, report string, more ...string) (map[string]any, error) {
	return o.ran(append([]string{"rollback-check", "--set-dir", o.set, "--signer", hex.EncodeToString(o.received.Signer), "--view-out", o.file(view), "--report-out", o.file(report)}, more...)...)
}

func (o *operator) plans(checked, dir string, more ...string) (map[string]any, error) {
	args := append([]string{"rollback-plan", "--config", o.config(0), "--view", o.file("view"), "--checked", o.file(checked), "--out", o.file(dir)}, o.etcd()...)
	for m, key := range []string{"--a", "--b", "--c"} {
		name := o.file("identity-" + itoa(m) + "-" + o.configs[m].AllOriginPromiseGeneration)
		if !present(name) {
			o.says("authority-first-identity", "--disposable-validation", "--ordered", "--config", o.config(m), "--output", name)
		}
		args = append(args, key, name)
	}
	return o.ran(append(append(args, each("--statement", o.statements)...), more...)...)
}

// approves types what the plan asks for.
func (o *operator) approves(dir string) {
	o.t.Helper()
	asks := o.says("rollback-approve", "--plan", o.file(dir))
	if present(filepath.Join(o.file(dir), rollback.ApprovalFile)) || asks["approved"] != false {
		o.t.Fatal("a look at the plan has approved it")
	}
	if _, err := o.ran("rollback-approve", "--plan", o.file(dir), "--confirm", "yes"); err == nil {
		o.t.Fatal("yes was enough")
	}
	o.says("rollback-approve", "--plan", o.file(dir), "--confirm", asks["confirm"].(string))
}

func (o *operator) runs(plan, dir string, answers ...string) (map[string]any, error) {
	args := append([]string{"rollback-run", "--config", o.config(0), "--plan", o.file(plan), "--view", o.file("view"), "--dir", o.file(dir)}, o.etcd()...)
	return o.ran(append(args, each("--answer", answers)...)...)
}

// does the command of one order, and gives the file with the answer.
func (o *operator) does(w map[string]any) string {
	o.t.Helper()
	order, command := w["order"].(string), strings.Fields(w["command"].(string))
	answer := order + ".done"
	if command[0] != "rollback-install" {
		o.says(command[0], "--config", configName(o.atOld(w["statement"].(string))), "--order", order, "--out", answer)
		return answer
	}
	m := slices.IndexFunc(o.configs[:], func(c Config) bool { return c.NodeID == w["node"] })
	args := append(command, "--config", o.config(m), "--order", order, "--out", answer)
	if command[1] == "--view" || command[1] == "--authority" && m == 2 {
		if _, err := o.ran(args...); err == nil {
			o.t.Fatalf("%v without the view", args)
		}
		args = append(args, "--view-file", o.file("view"))
	}
	if _, err := o.ran(append(append([]string{}, args...), "--record", "--view")...); err == nil {
		o.t.Fatal("three steps at once were taken")
	}
	other := slices.Clone(args)
	other[slices.Index(other, "--config")+1] = o.config((m + 1) % 3)
	if _, err := o.ran(other...); err == nil {
		o.t.Fatalf("node %d took an order for node %d", (m+1)%3, m)
	}
	o.says(args...)
	return answer
}

// atOld is the configuration of the old directory whose statement an order names.
func (o *operator) atOld(statement string) Config {
	o.t.Helper()
	i := slices.IndexFunc(o.old, func(d oldPlace) bool { h, err := d.statement.Digest(); return err == nil && hexHash(h) == statement })
	if i < 0 || o.old[i].gone {
		o.t.Fatalf("%s is of no directory that is there", statement)
	}
	return o.old[i].config
}

// goes until the run waits for the answers of stop, or to the end.
func (o *operator) goes(plan, dir, stop string) {
	t := o.t
	t.Helper()
	var answers []string
	for range 10 {
		says, err := o.runs(plan, dir, answers...)
		if err != nil {
			t.Fatal(err)
		}
		if says["committed"] == true {
			if next, _ := says["next"].(string); !strings.Contains(next, "begin again") || !strings.Contains(next, "committed.json") {
				o.t.Errorf("behind the commit it says %q", next)
			}
			o.committed()
			return
		}
		answers = nil
		for _, w := range says["waits_for"].([]any) {
			w := w.(map[string]any)
			if stop != "" && strings.HasSuffix(w["command"].(string), stop) {
				return
			}
			answers = append(answers, o.does(w))
		}
	}
	t.Fatal("no end")
}

// committed takes the new authority from the disk of A.
func (o *operator) committed() {
	t := o.t
	t.Helper()
	raw, err := os.ReadFile(o.configs[0].AllOriginAuthority)
	if err != nil {
		t.Fatal(err)
	}
	if o.next, err = record.DecodeNormalAuthority(raw); err != nil {
		t.Fatal(err)
	}
	if o.hash, err = record.NormalAuthorityHash(o.next); err != nil {
		t.Fatal(err)
	}
	o.auth, o.p.hash = o.next, o.hash
	policy, err := o.p.ctl.GetPolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	o.p.revision, o.p.granted = policy.Revision, policy.Revision
}

// checked is a set that was checked with the statements of now.
func (o *operator) checked(report string) {
	o.t.Helper()
	view := "view"
	if present(o.file(view)) {
		view = report + "-view"
	}
	says, err := o.checks(view, report, each("--statement", o.statements)...)
	if err != nil {
		o.t.Fatal(err)
	}
	if says["whole"] != true {
		o.t.Fatalf("%v", says)
	}
	was, now := o.view.Digest(), says["view"]
	if hexHash(was) != now {
		o.t.Fatalf("another view: %v", now)
	}
}

// From a received set to a volume that serves its files, and nothing before the person has said yes to exactly this plan.
func TestARollbackByItsCommands(t *testing.T) {
	x := newRolling(t)
	o := newOperator(x)
	before := readTree(t, o.set)
	says, err := o.checks("content-view", "content", append(each("--statement", o.statements), "--content")...)
	if err != nil || says["whole"] != false || says["note"] == nil {
		t.Fatalf("%v, %v", says, err)
	}
	if _, err := o.checks("v", "r", each("--statement", o.statements[:2])...); err == nil {
		t.Fatal("a node without a statement passed for one that is down")
	}
	o.checked("report")
	if after := readTree(t, o.set); len(after) != len(before) {
		t.Fatalf("the check left %d files of %d", len(after), len(before))
	}
	if _, err := o.checks("view", "report-2", each("--statement", o.statements)...); err == nil {
		t.Fatal("a view was written over")
	}
	o.damaged()
	x.ordered = true
	x.fresh(0x61, nil)
	if _, err := o.plans("content", "plan"); !errors.Is(err, rollback.ErrNoPlan) {
		t.Fatalf("a check without the nodes: %v", err)
	}
	if says, err = o.plans("report", "plan"); err != nil {
		t.Fatal(err)
	}
	if says["slots_lost_at_most"].(float64) < 5 || says["confirm"] == nil {
		t.Fatalf("%v", says)
	}
	if _, err := o.runs("plan", "run"); err == nil {
		t.Fatal("it ran without an approval")
	}
	o.approves("plan")
	o.goes("plan", "run", "")
	x.forms()
	x.makes(1, 2)
	x.has(1, 2)
	if says, err := o.runs("plan", "run"); err != nil || says["committed"] != true {
		t.Fatalf("once more: %v, %v", says, err)
	}
	x.takes(0xc2)
	x.floors()
	x.takenOver()
	x.has(2)
}

// A rollback is given up, before its commit or behind it, and another one with three newer daemons goes to the end. Behind the commit nobody has formed.
func TestARollbackByItsCommandsBeginsAgain(t *testing.T) {
	for name, stop := range map[string]string{"before the commit": "--authority", "behind the commit": ""} {
		t.Run(name, func(t *testing.T) {
			x := newRolling(t)
			o := newOperator(x)
			o.checked("report")
			x.ordered = true
			x.fresh(0x61, nil)
			says, err := o.plans("report", "plan")
			if err != nil {
				t.Fatal(err)
			}
			first := says["transition"].(string)
			o.approves("plan")
			o.goes("plan", "run", stop)
			x.stop()
			o.states()
			o.checked("report-2")
			x.fresh(0x71, nil)
			if _, err := o.plans("report-2", "plan-2"); !errors.Is(err, rollback.ErrNoPlan) {
				t.Fatalf("beside the first one: %v", err)
			}
			if _, err := o.plans("report-2", "plan-2", "--supersede", first); err != nil {
				t.Fatal(err)
			}
			o.approves("plan-2")
			o.goes("plan-2", "run-2", "")
			if stop != "" { // behind its commit the first one stays committed for whoever asks for it
				if _, err := o.runs("plan", "run"); !errors.Is(err, rollback.ErrBeginAgain) {
					t.Fatalf("the first one: %v", err)
				}
			}
			x.forms()
			x.makes(1, 2)
			x.has(1, 2)
			if r, err := x.p.ctl.GetActivation(t.Context(), x.next.Volumes[0].Volume); err != nil || r.Activation.Authority != hexHash(x.hash) || r.Activation.Sequencer != coord.Launch(x.next.Sequencer) {
				t.Fatalf("%+v, %v", r, err)
			}
		})
	}
}

// The disk of a node dies behind L2 and before its shut, once with all that the host had and once alone. The next rollback goes to its end on the word
// of a person. The old disk comes back later and is started beside the volume: it serves nobody, and it can still be stated.
func TestARollbackWithoutADiskThatDied(t *testing.T) {
	for name, m := range map[string]int{"the old directory of A": 0, "the whole host of C": 2} {
		t.Run(name, func(t *testing.T) {
			x := newRolling(t)
			o := newOperator(x)
			o.checked("report")
			x.ordered = true
			x.fresh(0x61, nil)
			says, err := o.plans("report", "plan")
			if err != nil {
				t.Fatal(err)
			}
			first := says["transition"].(string)
			o.approves("plan")
			o.goes("plan", "run", "rollback-shut")
			x.stop()
			old := o.old[m].config
			away := old.ControlDir + "-away"
			if err := os.Rename(old.ControlDir, away); err != nil {
				t.Fatal(err)
			}
			o.old[m].gone = true
			if m == 2 {
				o.states(m)
			} else {
				o.states()
			}
			o.checked("report-2")
			x.fresh(0x71, nil)
			if _, err := o.plans("report-2", "plan-2", "--gone", old.NodeID, "--supersede", first); err == nil {
				t.Fatal("a word without the plan before")
			}
			gone := []string{"--gone", old.NodeID, "--superseded-plan", o.file("plan"), "--supersede", first}
			if says, err = o.plans("report-2", "plan-2", gone...); err != nil {
				t.Fatal(err)
			}
			if want := 1 + m/2; len(says["directories_that_are_gone_by_your_word"].([]any)) != want || !strings.HasSuffix(says["confirm"].(string), old.NodeID+" is gone") {
				t.Fatalf("%v", says)
			}
			usual, _, _ := strings.Cut(says["confirm"].(string), " and ")
			if _, err := o.ran("rollback-approve", "--plan", o.file("plan-2"), "--confirm", usual); err == nil {
				t.Fatal("the usual text was enough")
			}
			o.approves("plan-2")
			o.goes("plan-2", "run-2", "")
			x.forms()
			x.makes(1, 1)
			x.has(1)

			x.stopOne(m)
			if err := os.Rename(away, old.ControlDir); err != nil {
				t.Fatal(err)
			}
			x.configs[m] = old
			x.startOne(m, x.opts())
			back := x.serves[m]
			for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				if back.etcdGate.keeper.Status().State == etcdgate.Open {
					t.Fatal("the gate of the old disk is open")
				}
			}
			if root, err := back.node.Client().Root(); err == nil {
				if _, err := x.s.c.call(m, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "file 0", Unreferenced: true}); err == nil {
					t.Fatal("the old disk answers a client")
				}
			}
			if m == 2 { // the volume does not need C for a write of B
				x.makes(1, 1)
				x.has(1)
			}
			x.stopOne(m)
			x.unlocked(m)
			if s := x.state(m); len(s.Shut) != 0 || len(s.Launches) != 2 {
				t.Fatalf("%+v", s)
			}
		})
	}
}

// lostDisk: A loses its disk, B and C take the volume over by the command, and A comes back with an empty one. It gives A's lost launch.
func (l *snapshotLab) lostDisk() record.Launch {
	t := l.t
	t.Helper()
	was := launchOf(l.serves[0])
	first := l.configs[0].AllOriginAuthority
	l.takenOver()
	r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID)
	if err != nil || len(r.Files) != 2 {
		t.Fatalf("%+v, %v", r, err)
	}
	l.mu.Lock()
	l.rig.Boot(l.node(0), 9, true)
	l.mu.Unlock()
	l.boots(0, l.configs[0].AllOriginTakeoverGuestLaunch)
	dir := filepath.Join(shortBase(t), "control")
	if err := Run(t.Context(), []string{"node-init", "--control", dir, "--node-id", l.configs[0].NodeID}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	l.set(0, func(c *Config) {
		c.ControlDir, c.VolumeDir, c.AllOriginAuthority = dir, filepath.Join(filepath.Dir(dir), "volume"), filepath.Join(dir, "authority")
	})
	l.brings(first)
	for _, name := range r.Files {
		l.brings(name)
	}
	l.startOne(0, l.opts())
	_, hash, _ := l.serves[2].node.Replication().InstalledAuthority()
	l.p.await("A under the successor", func() bool {
		if held, ok := l.serves[0].node.Held(); ok {
			t.Log(held.Err)
		}
		return l.wholeLab.follows(hash)
	})
	return was
}

// The way of decision 5: a node lost its disk, the volume was taken over, the node came back, and then the volume goes back to a set. No statement has
// the launch that ran on the lost disk, and the takeover is the proof that it is over.
func TestARollbackBehindALostDisk(t *testing.T) {
	var lost record.Launch
	x := newRollingBehind(t, func(l *snapshotLab) { lost = l.lostDisk() })
	o := newOperator(x)
	o.checked("report")
	x.ordered = true
	x.fresh(0x61, nil)
	says, err := o.plans("report", "plan")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := says["launches_of_lost_disks_that_ended_before"], lost.Node.String()+" "+lost.Incarnation.String(); len(got.([]any)) != 1 || got.([]any)[0] != want {
		t.Fatalf("%v, want %s", got, want)
	}
	o.approves("plan")
	o.goes("plan", "run", "")
	x.forms()
	x.makes(1, 2)
	x.has(1, 2)
}

// damaged: whatever is wrong in the directory of the set, or missing in the statements, ends the check without a file.
func (o *operator) damaged() {
	t := o.t
	t.Helper()
	refused := func(what string, more ...string) {
		t.Helper()
		if _, err := o.checks("damaged-view", "damaged", more...); err == nil {
			t.Fatalf("%s was taken", what)
		} else {
			t.Logf("%s: %v", what, err)
		}
		if present(o.file("damaged-view")) || present(o.file("damaged")) {
			t.Fatalf("%s left a file", what)
		}
	}
	all := each("--statement", o.statements)
	components := string(o.reads(filepath.Join(o.set, rollback.SetComponents)))
	target := o.received.Components[0].Target
	rel := filepath.Base(target)
	for what, change := range map[string][3]string{
		"a component outside":        {rollback.SetComponents, `"` + rel + `"`, `"../` + rel + `"`},
		"a component that is shared": {rollback.SetComponents, `"publication":false`, `"publication":true`},
		"another snapshot":           {rollback.SetComponents, `"snapshot_guid":`, `"snapshot_guid":1`},
		"an unknown field":           {rollback.SetComponents, `"publication"`, `"published"`},
		"another allowlist":          {rollback.SetAllowlist, o.received.Components[0].Dataset, "tank/other"},
		"another manifest":           {rollback.SetManifest, `"checkpoint_sha256":"`, `"checkpoint_sha256":"0`},
		"another export of etcd":     {rollback.SetCoordination, "disposable", "disposed"},
		"a broken inventory":         {rollback.SetInventory + "/000001.json", "RECEIVED_VERIFIED", "RECEIVED"},
	} {
		name := filepath.Join(o.set, change[0])
		raw := o.reads(name)
		changed := strings.Replace(string(raw), change[1], change[2], 1)
		if changed == string(raw) {
			t.Fatalf("%s changes nothing", what)
		}
		o.writes(name, []byte(changed), nil)
		refused(what, all...)
		o.writes(name, raw, nil)
	}
	if err := errors.Join(os.Rename(target, target+"-2"), os.Symlink(target+"-2", target)); err != nil {
		t.Fatal(err)
	}
	refused("a link in the place of a component", all...)
	if err := errors.Join(os.Remove(target), os.Rename(target+"-2", target)); err != nil {
		t.Fatal(err)
	}
	if string(o.reads(filepath.Join(o.set, rollback.SetComponents))) != components {
		t.Fatal("the test left another set")
	}
	refused("a set in the directory of a daemon", append(slices.Clone(all), "--live", o.set)...)
	for what, change := range map[string]func(*rollback.Statement){
		"no record of the set": func(s *rollback.Statement) { s.Set = nil },
		"a set without its last record": func(s *rollback.Statement) {
			s.Set = &rollback.StatedSet{Set: s.Set.Set, Records: s.Set.Records[:min(1, len(s.Set.Records))]}
		},
		"no authority of the set":  func(s *rollback.Statement) { s.Authorities = nil },
		"a statement of a cluster": func(s *rollback.Statement) { s.Cluster = uuidN(0xee) },
	} {
		var names []string
		for i, d := range o.old {
			change(&d.statement)
			raw, err := d.statement.Encode()
			names = append(names, o.writes(o.file("damaged-statement-"+itoa(i)), raw, err))
		}
		refused(what, each("--statement", names)...)
	}
}

func (o *operator) reads(name string) []byte {
	o.t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		o.t.Fatal(err)
	}
	return raw
}
