//go:build linux

package daemoncli

// The whole way of a rollback by its commands (task or3, R6): a received set in a directory, three real daemons before and behind, a real etcd. What the
// old directories say and do is made here by small helpers; rollback-state, rollback-shut and rollback-retire are R5.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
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
	statement rollback.Statement
	mark      string
}

func newOperator(x *rolling) *operator {
	x.t.Helper()
	o := &operator{rolling: x, at: x.t.TempDir()}
	if err := os.Chmod(o.at, 0o700); err != nil {
		x.t.Fatal(err)
	}
	o.cert, o.key = x.e.pki.identity(x.t, "root", false)
	o.receives()
	o.states(x.view.Old())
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
	in := o.received
	var all []rollback.SetComponent
	for _, c := range in.Components {
		rel, err := filepath.Rel(o.set, c.Target)
		if err != nil {
			o.t.Fatal(err)
		}
		all = append(all, rollback.SetComponent{Node: c.Node.String(), Dataset: c.Dataset, Target: rel, DatasetGUID: c.DatasetGUID, SnapshotGUID: c.SnapshotGUID})
	}
	raw, err := json.Marshal(all)
	o.writes(filepath.Join(o.set, rollback.SetComponents), raw, err)
	for name, raw := range map[string][]byte{rollback.SetAllowlist: in.Allowlist, rollback.SetManifest: in.Manifest, rollback.SetSeal: in.Seal, rollback.SetCoordination: in.Coordination} {
		o.writes(filepath.Join(o.set, name), raw, nil)
	}
	inventory := filepath.Join(o.set, rollback.SetInventory)
	if err := os.Mkdir(inventory, 0o700); err != nil {
		o.t.Fatal(err)
	}
	for i, raw := range in.Inventory {
		o.writes(filepath.Join(inventory, "00000"+itoa(i)+".json"), raw, nil)
	}
}

// states is rollback-state at the three directories that the configurations name now.
func (o *operator) states(authorities ...record.NormalAuthority) {
	t := o.t
	t.Helper()
	for m, c := range o.configs {
		node := o.node(m)
		s := rollback.Statement{Cluster: o.before.Cluster, Node: node, Set: &rollback.StatedSet{Set: o.received.Cut.Set}}
		ids, err := incarnations(c.ControlDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			raw, err := fsapi.ParseUUID(id)
			if err != nil {
				t.Fatal(err)
			}
			s.Launches = append(s.Launches, raw)
		}
		generation, err := fsapi.ParseUUID(c.AllOriginPromiseGeneration)
		if err != nil {
			t.Fatal(err)
		}
		s.Generations = []record.UUID{generation}
		if present(c.AllOriginAuthority) {
			for _, a := range authorities {
				raw, err := record.EncodeNormalAuthority(a)
				if err != nil {
					t.Fatal(err)
				}
				s.Authorities, s.Epoch = append(s.Authorities, raw), max(s.Epoch, a.Volumes[0].Epoch)
			}
		}
		journal := openRoot(t, filepath.Join(c.ControlDir, "normal-journal"))
		for i := range o.configs {
			streams, err := segment.OriginStreams(t.Context(), journal, o.before.Cluster, o.before.Volumes[0].Volume, o.node(i))
			if err != nil {
				t.Fatal(err)
			}
			for _, stream := range streams {
				x := rollback.StatedStream{Stream: stream, Copy: i != m}
				for _, raw := range o.s.frames(journal, stream) {
					ref, err := record.NormalReference(raw)
					if err != nil {
						t.Fatal(err)
					}
					frame, err := record.DecodeNormal(raw)
					if err != nil {
						t.Fatal(err)
					}
					x.Last = &ref
					switch p := frame.Payload.(type) {
					case record.NormalGrant:
						s.Slot = max(s.Slot, p.Slot.Serial)
					case record.SnapshotBarrier:
						if p.Set == s.Set.Set {
							s.Set.Records = append(s.Set.Records, raw)
						}
					case record.SnapshotHoldAck:
						if p.Set == s.Set.Set {
							s.Set.Records = append(s.Set.Records, raw)
						}
					}
				}
				s.Streams = append(s.Streams, x)
			}
		}
		slices.SortFunc(s.Launches, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
		s.Files = record.Hash{0xf1, byte(len(o.old))}
		o.old = append(o.old, oldPlace{config: c, statement: s, mark: filepath.Join(filepath.Dir(c.ControlDir), "rolled-back")})
	}
	o.restates()
}

// restates makes new statements of all directories, with the marks that they have by now.
func (o *operator) restates() {
	o.statements = nil
	o.n++
	for i, d := range o.old {
		if raw, err := os.ReadFile(d.mark); err == nil {
			d.statement.Shut = []record.UUID{record.UUID(raw)}
		}
		raw, err := d.statement.Encode()
		o.statements = append(o.statements, o.writes(o.file("statement-"+itoa(o.n)+"-"+itoa(i)), raw, err))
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
		raw, err := o.atOld(order).Encode()
		return o.writes(answer, raw, err)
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

// atOld is rollback-shut and rollback-retire. The retirement is a real one.
func (o *operator) atOld(name string) rollback.Answer {
	t := o.t
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	order, err := rollback.DecodeOrder(raw)
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(o.old, func(d oldPlace) bool { h, err := d.statement.Digest(); return err == nil && h == order.Statement })
	if at < 0 {
		t.Fatalf("%s is for no directory", name)
	}
	d := o.old[at]
	a := rollback.Answer{Order: hashBytes(raw), Step: order.Step, Node: order.Node, By: order.Transition}
	if mark, err := os.ReadFile(d.mark); err == nil {
		a.By = record.UUID(mark)
	} else if order.Step == rollback.StepShut {
		o.writes(d.mark, order.Transition[:], nil)
	} else {
		t.Fatal("retired and not shut")
	}
	a.What = hashBytes(a.By[:])
	if order.Step == rollback.StepShut || len(d.statement.Authorities) == 0 {
		return a // an abandoned directory without an authority has nothing to retire
	}
	start, err := rollback.DecodeStart(order.Start)
	if err != nil {
		t.Fatal(err)
	}
	store, err := promise.Open(t.Context(), openRoot(t, d.config.ControlDir), promise.Config{Cluster: d.statement.Cluster, Generation: d.statement.Generations[0]})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range d.statement.Authorities {
		old, err := record.DecodeNormalAuthority(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Retire(t.Context(), old, start.Loss); err != nil && !errors.Is(err, promise.ErrRetired) {
			t.Fatal(err)
		}
		if err := store.Shut(old); !errors.Is(err, promise.ErrRetired) {
			t.Fatalf("not retired: %v", err)
		}
	}
	a.What = hashBytes(start.Loss)
	return a
}

func hashBytes(raw []byte) record.Hash { return sha256.Sum256(raw) }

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
			o.states(x.next)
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
