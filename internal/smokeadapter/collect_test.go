package smokeadapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// collected is a lab after L09 whose volume is on three nodes: every record of the steps is the
// adapter's own, and the receipt of L07 is kept as the driver keeps it. The last slot is 31.
func collected(t *testing.T) *machines {
	t.Helper()
	m, digest := replicated(t)
	m.hosts(t)
	m.req.Plan.Steps = labrunner.SmokeSteps(m.req.Plan, 60)
	m.answers(t, digest, "")
	seven, err := m.ask(t, "L07", 2*time.Minute)
	if err != nil || !seven.Success {
		t.Fatalf("L07: %q, %v", seven.Message, err)
	}
	must(t, labrunner.WriteJSON(labrunner.SmokeOraclePath(m.req.Plan, m.req.Volume), seven))
	if r, err := m.step(t, "L09"); err != nil || !slices.Contains(r.Checks, "bounded-mix") {
		t.Fatalf("L09: %q, %v", r.Message, err)
	}
	m.answers(t, digest, "newest=31")
	m.journal(t, "passed")
	return m
}

// journal is what the runner has written when it starts collect, with this state of L03.
func (m *machines) journal(t *testing.T, third string) {
	t.Helper()
	s := labrunner.State{PlanHash: m.req.PlanHash}
	for _, step := range m.req.Plan.Steps {
		status := map[string]string{"collect": "started", "cleanup": "pending"}[step.Phase]
		if status == "" {
			status = "passed"
		}
		if step.ID == "L03-0" {
			status = third
		}
		s.Results = append(s.Results, labrunner.Result{ID: step.ID, Phase: step.Phase, Status: status})
	}
	raw, err := json.Marshal(s)
	must(t, err)
	m.stateFile(t, journalName, string(raw))
}

// gathers runs collect with so much time, and fails the test if it changed anything: a record on
// the controller, or, by a script or a program that is not one of the reads, a machine.
func (m *machines) gathers(t *testing.T, d time.Duration) (labrunner.SmokeReceipt, error) {
	t.Helper()
	before, calls := m.records(t), len(m.calls(t))
	volume := m.req.Volume
	m.req.Volume, m.req.Operation, m.req.Step = "all", "collect", labrunner.Step{ID: "live-collect", Phase: "collect"}
	defer func() { m.req.Volume = volume }()
	r, err := m.adapter.handle(within(t, d), m.req)
	if after := m.records(t); after != before {
		t.Errorf("the records changed:\n%s\n%s", before, after)
	}
	for _, c := range m.calls(t)[calls:] {
		_, c, _ = strings.Cut(c, "timeout -k 5 ")
		_, c, _ = strings.Cut(strings.TrimSpace(c), " ")
		if !slices.ContainsFunc([]string{"uname -", "rpm -qa ", "sha256 -q ", daemonBinary + " -version", daemonBinary + " nfs-status ", daemonBinary + " status ", daemonBinary + " inspect ", daemonBinary + " replica-inspect "},
			func(read string) bool { return strings.HasPrefix(c, read) }) {
			t.Errorf("not a read: %s", c)
		}
	}
	return r, err
}

// records are the names and digests of all in the controller's directory.
func (m *machines) records(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("sh", "-c", `cd "$0" && ls -A && sha256sum -- *`, m.req.Plan.StateDir).Output()
	must(t, err)
	return string(out)
}

const wholeCollect = 3 * time.Minute

func TestCollect(t *testing.T) {
	t.Parallel()
	m := collected(t)
	const id = "hfs-smoke-run-f0"
	state := func(name string) string { return filepath.Join(m.req.Plan.StateDir, name) }
	all := labrunner.SmokeChecks(labrunner.SmokeRequest{Operation: "collect"})
	digest := strings.Repeat("e", 64) // of every slot but the one of L07

	t.Run("a whole run", func(t *testing.T) {
		r, err := m.gathers(t, wholeCollect)
		if err != nil || !r.Success || !slices.Equal(r.Checks, all) || r.IOBytes != 0 || r.Operations != 0 || r.Message != "" {
			t.Fatalf("%q, %q, %v", r.Checks, r.Message, err)
		}
		for check, want := range map[string][]string{
			"versions":              {`"` + id + ` r0":`, `"` + id + ` f0 running daemon":"`, `"` + id + ` f2":{`},
			"operation-history":     {`"L09-0.probe":"exit 0"`, `"create-0.mount":"exit 0"`, `"L08-0":"passed"`, `"live-collect":"started"`},
			"replication-positions": {`"` + id + ` f0":{`, `"` + id + ` f2":{`, `"slot":31`, digest},
			"health":                {`"` + id + ` f0":"the test says so"`},
		} {
			for _, w := range want {
				if !strings.Contains(string(r.Evidence[check]), w) {
					t.Errorf("%s: no %s in %s", check, w, r.Evidence[check])
				}
			}
		}
		// A person with the directory gets the same digests.
		var sums map[string]map[string]any
		must(t, json.Unmarshal(r.Evidence["checksums"], &sums))
		out, err := exec.Command("sh", "-c", `LC_ALL=C; export LC_ALL; cd "$0" && sha256sum smoke-ended.$1.* smoke-sent.$1.* | sha256sum | cut -d" " -f1; sha256sum <smoke-seen.$1.L06-0.json | cut -d" " -f1`, m.req.Plan.StateDir, id).Output()
		must(t, err)
		by := strings.Fields(string(out))
		if got := sums[id+" commands"]["sha256_of_sha256sum"]; got != by[0] {
			t.Errorf("commands: %v, by hand %s", got, by[0])
		}
		if got := sums[id+" records"]["L06 read back"]; got != by[1] || len(sums[id+" records"]) != 9 {
			t.Errorf("records: %v, by hand %s", sums[id+" records"], by[1])
		}
	})

	// lost takes a record away, foreign adds one, and edited changes one, each for one run.
	lost := func(name string) func(*testing.T) func() {
		return func(t *testing.T) func() {
			must(t, os.Rename(state(name), filepath.Join(m.dir, "aside")))
			return func() { must(t, os.Rename(filepath.Join(m.dir, "aside"), state(name))) }
		}
	}
	foreign := func(name string) func(*testing.T) func() {
		return func(t *testing.T) func() {
			m.stateFile(t, name, "{}")
			return func() { must(t, os.Remove(state(name))) }
		}
	}
	edited := func(name, from, to string) func(*testing.T) func() {
		return func(t *testing.T) func() {
			raw, err := os.ReadFile(state(name))
			must(t, err)
			if !strings.Contains(string(raw), from) {
				t.Fatalf("no %q in %s", from, raw)
			}
			must(t, os.WriteFile(state(name), []byte(strings.Replace(string(raw), from, to, 1)), 0o600))
			return func() { must(t, os.WriteFile(state(name), raw, 0o600)) }
		}
	}
	answers := func(first string) func(*testing.T) func() {
		return func(t *testing.T) func() {
			old := m.text(t, "replica")
			m.file(t, "replica", strings.Replace(old, "\nnewest=31\n", "\nnewest=31\n"+first+"\n", 1))
			return func() { m.file(t, "replica", old) }
		}
	}
	const hash = `"plan_hash": "`
	for name, tc := range map[string]struct {
		change func(*testing.T) func()
		open   []string // the checks that are not proven
		want   string   // begins with the volume
	}{
		"no record of create":       {lost("smoke-made." + id + ".json"), []string{"checksums", "replication-positions"}, id + " create: no record of what create made"},
		"no record of a step":       {lost("smoke-operation." + id + ".L03-0.json"), []string{"checksums", "operation-history"}, id + " L03: record of L03"},
		"no read-back":              {lost("smoke-seen." + id + ".L06-0.json"), []string{"checksums"}, id + " L06: what the client read in L06"},
		"no receipt of L07":         {lost("smoke-oracle-" + id + ".json"), []string{"checksums"}, id + " L07 receipt: no receipt of L07"},
		"a record of another plan":  {edited("smoke-operation."+id+".L04-0.json", hash, hash+"0"), []string{"checksums", "operation-history"}, id + " L04: the record of L04 is of another step"},
		"another probe":             {edited("smoke-operation."+id+".L04-0.json", `"probe_sha256": "`, `"probe_sha256": "0`), []string{"checksums"}, id + " L04: the record names another probe"},
		"an old receipt of L07":     {edited("smoke-oracle-"+id+".json", hash, hash+"0"), []string{"checksums"}, id + " L07 receipt: the receipt of L07 is of another step"},
		"another tree in L07":       {edited("smoke-oracle-"+id+".json", `"oracle_digest": "`, `"oracle_digest": "0`), []string{"checksums", "replication-positions"}, "the records give the digest"},
		"a command of another plan": {edited("smoke-sent."+id+".L05-0.probe.json", hash, hash+"0"), []string{"checksums"}, id + " L05-0.probe: the record is of another plan"},
		"a command by another name": {edited("smoke-sent."+id+".L05-0.probe.json", `"attempt": 1`, `"attempt": 2`), []string{"checksums"}, id + " L05-0.probe: the record is of another plan"},
		"another volume's record":   {foreign("smoke-operation.hfs-smoke-run-f7.L02-0.json"), []string{"checksums"}, "smoke-operation.hfs-smoke-run-f7.L02-0.json: a record of no step of this plan"},
		"another step's command":    {foreign("smoke-sent." + id + ".L77-0.probe.json"), []string{"checksums", "operation-history"}, "L77-0.probe.json: a record of no step of this plan"},
		"an end of nothing":         {foreign("smoke-ended." + id + ".L02-0.other.json"), []string{"checksums"}, id + " L02-0.other: an end without the record"},
		"a command without an end":  {lost("smoke-ended." + id + ".L05-0.probe.json"), []string{"operation-history"}, id + " L05-0.probe has no certain end"},
		"a half end":                {edited("smoke-ended."+id+".L05-0.probe.json", `"busy": false,`, ""), []string{"operation-history"}, id + " L05-0.probe has no certain end: smoke-ended." + id + ".L05-0.probe.json does not say busy"},
		"a failed probe":            {edited("smoke-ended."+id+".L05-0.probe.json", `"exit": 0`, `"exit": 10`), []string{"operation-history"}, id + " L05-0.probe has a failure as its recorded end"},
		"a replica behind":          {answers(`[ $1 = f2 ] && newest=30`), []string{"replication-positions"}, id + " f2: "},
		"not durable":               {answers(`[ $1 = f1 ] && [ $3 = 31 ] && durable=30`), []string{"replication-positions"}, id + " f1: f1: not an answer to the question: received 31, durable 30"},
		"another content":           {answers(`[ $1 = f1 ] && digest=` + strings.Repeat("c", 64)), []string{"replication-positions"}, id + " f1: its digest at slot 31 is cccc"},
		"slots that are gone":       {answers(`newest=20`), []string{"replication-positions"}, id + " f0: its newest slot is 20, L07 had 26"},
		"nothing since L07":         {answers(`newest=26`), []string{"replication-positions"}, id + " f0: its newest slot is 26, L07 had 26"},
	} {
		t.Run(name, func(t *testing.T) {
			defer tc.change(t)()
			d := wholeCollect
			if name == "a replica behind" { // asked until the time is over
				d = (askSeconds + 25) * time.Second
			}
			r, err := m.gathers(t, d)
			want := slices.DeleteFunc(slices.Clone(all), func(c string) bool { return slices.Contains(tc.open, c) })
			if err != nil || r.Success || !r.Terminal || !slices.Equal(r.Checks, want) || !strings.Contains(r.Message, tc.want) || strings.Contains(r.Message, "%!") {
				t.Errorf("%q, %q, %v; want %q", r.Checks, r.Message, err, tc.want)
			}
		})
	}

	t.Run("a step that failed", func(t *testing.T) {
		m.journal(t, "failed")
		defer m.journal(t, "passed")
		r, err := m.gathers(t, wholeCollect)
		if err != nil || r.Success || !strings.Contains(r.Message, "operation-history (runner: the runner has step L03-0 as failed)") || !strings.Contains(string(r.Evidence["operation-history"]), `"L03-0":"failed"`) || len(r.Checks) != 4 {
			t.Errorf("%q, %q, %v", r.Checks, r.Message, err)
		}
	})
	// The owner's daemon ended: what the others have installed is still looked at, but nobody
	// waits for a slot that nobody can name.
	t.Run("no daemon", func(t *testing.T) {
		must(t, os.Rename(m.path("serving"), m.path("aside")))
		defer func() { must(t, os.Rename(m.path("aside"), m.path("serving"))) }()
		before := len(m.calls(t))
		r, err := m.gathers(t, wholeCollect)
		if err != nil || r.Success || !strings.Contains(r.Message, id+" f0 running daemon: nfs-status on the host: status") || !strings.Contains(r.Message, "nobody was asked: f0 does not say its newest slot") ||
			!strings.Contains(string(r.Evidence["versions"]), id+` f2":{`) || !slices.Contains(r.Checks, "checksums") {
			t.Errorf("%q, %q, %v", r.Checks, r.Message, err)
		}
		if n := m.asked(t, "host", before); len(n) != 0 {
			t.Errorf("replicas were asked: %q", n)
		}
	})
	t.Run("no health", func(t *testing.T) {
		old := m.adapter.health
		defer func() { m.adapter.health = old }()
		m.adapter.health = nil
		r, err := m.gathers(t, wholeCollect)
		if err != nil || !strings.Contains(r.Message, "not proven: health ("+id+" "+noFacts+")") {
			t.Errorf("%q, %v", r.Message, err)
		}
		m.adapter.health = func(context.Context, *Transport, labrunner.SmokeVolume) (any, error) {
			return map[string]int{"seen": 1}, errors.New("started again")
		}
		r, err = m.gathers(t, wholeCollect)
		if err != nil || !strings.Contains(r.Message, "not proven: health ("+id+" f0: started again)") {
			t.Errorf("%q, %v", r.Message, err)
		}
	})
	// The records need no time and no machine.
	t.Run("no time left", func(t *testing.T) {
		before := len(m.calls(t))
		r, err := m.gathers(t, 20*time.Second)
		if err != nil || !slices.Equal(r.Checks, []string{"checksums", "operation-history"}) || !strings.Contains(r.Message, id+" no machine was asked: too little time is left") || len(m.calls(t)) != before {
			t.Errorf("%q, %q, %v", r.Checks, r.Message, err)
		}
	})
	t.Run("no time for the replicas", func(t *testing.T) {
		before := len(m.calls(t))
		r, err := m.gathers(t, (askSeconds-1)*time.Second)
		if err != nil || !slices.Equal(r.Checks, []string{"versions", "checksums", "operation-history", "health"}) || !strings.Contains(r.Message, id+" f0: f0 was not asked: too little time is left") || len(m.asked(t, "host", before)) != 0 {
			t.Errorf("%q, %q, %v", r.Checks, r.Message, err)
		}
	})
	t.Run("a lost connection", func(t *testing.T) {
		defer answers(`[ $1 = f1 ] && exit 255`)(t)()
		if r, err := m.gathers(t, wholeCollect); !isUncertain(err) || r.Terminal || !strings.Contains(err.Error(), id+": ") || !strings.Contains(err.Error(), "replica f1") {
			t.Errorf("%+v, %v", r, err)
		}
	})
	t.Run("another program", func(t *testing.T) {
		must(t, os.Remove(m.path("asked.f2.31")))
		old := m.text(t, "bin/sha256")
		defer func() { must(t, writeProgram(m.path("bin/sha256"), old)) }()
		must(t, writeProgram(m.path("bin/sha256"), strings.Replace(old, "#!/bin/sh\n", "#!/bin/sh\n[ $H = f2 ] && { echo "+strings.Repeat("b", 64)+"; exit; }\n", 1)))
		before := len(m.calls(t))
		r, err := m.gathers(t, wholeCollect)
		if err != nil || !slices.Equal(r.Checks, []string{"checksums", "operation-history", "health"}) || !strings.Contains(r.Message, id+" f2: the replica f2's "+daemonBinary+" has SHA-256") || !strings.Contains(r.Message, id+" f2: not asked, its installed program") {
			t.Errorf("%q, %q, %v", r.Checks, r.Message, err)
		}
		if len(m.asked(t, "host", before)) == 0 || m.exists("asked.f2.31") {
			t.Error("f2 was asked, or nobody")
		}
	})
	// The plain volume: create's record names no nodes.
	t.Run("a volume of one node", func(t *testing.T) {
		m.record(t, func(r *made) { r.Nodes = nil })
		defer m.record(t, func(r *made) { r.Nodes = nodeIDs })
		r, err := m.gathers(t, wholeCollect)
		if err != nil || !strings.Contains(r.Message, "not proven: replication-positions ("+id+" nobody was asked: "+noNodes+")") {
			t.Errorf("%q, %q, %v", r.Checks, r.Message, err)
		}
	})
}

// After create failed there is next to nothing, and collect says so of each check and goes on to
// the next volume.
func TestCollectAfterAFailedCreate(t *testing.T) {
	m := fakeMachines(t).hosts(t)
	m.file(t, "mount-fails", "")
	if r, err := m.step(t, "create"); err != nil || r.Success {
		t.Fatalf("%q, %v", r.Message, err)
	}
	second := m.req.Plan.Live.Volumes[0]
	second.ID, second.HostDir = "hfs-smoke-run-f1", labrunner.SmokeHostDir("run", "hfs-smoke-run-f1")
	m.req.Plan.Live.Volumes = append(m.req.Plan.Live.Volumes, second)
	m.req.Plan.Targets = append(m.req.Plan.Targets, m.req.Plan.Targets[0])
	m.req.Plan.Steps = labrunner.SmokeSteps(m.req.Plan, 60)
	m.authorize(t)
	m.journal(t, "pending")
	r, err := m.gathers(t, wholeCollect)
	if err != nil || r.Success || !slices.Equal(r.Checks, []string{"health"}) {
		t.Fatalf("%q, %q, %v", r.Checks, r.Message, err)
	}
	for _, want := range []string{"hfs-smoke-run-f0 create-0.mount has a failure as its recorded end", "hfs-smoke-run-f1 create has no mount on record", "hfs-smoke-run-f1 f0 running daemon: ",
		"replication-positions (hfs-smoke-run-f0 nobody was asked: " + noNodes + "; hfs-smoke-run-f1 nobody was asked: " + noNodes + ")"} {
		if !strings.Contains(r.Message, want) {
			t.Errorf("no %q in %q", want, r.Message)
		}
	}
	if !strings.Contains(string(r.Evidence["operation-history"]), `"create-0.serve":"exit 0"`) {
		t.Errorf("%s", r.Evidence["operation-history"])
	}
}

// Three volumes with the longest names, each on three nodes: the evidence fits.
func TestCollectEvidenceFits(t *testing.T) {
	t.Parallel()
	l := labWithAgent(t, "collect")
	req := l.req
	req.Plan.Live.Volumes = nil
	f := newFindings()
	for i := range 3 {
		id := fmt.Sprintf("hfs-smoke-run-%s%d", strings.Repeat("x", 49), i)
		req.Plan.Live.Volumes = append(req.Plan.Live.Volumes, labrunner.SmokeVolume{ID: id})
	}
	req.Plan.Steps = labrunner.SmokeSteps(req.Plan, 60)
	for i, v := range req.Plan.Live.Volumes {
		one := req
		one.Volume = v.ID
		send := func(step, command string) {
			key := ledger{volume: v.ID, step: step}.key(command, 1)
			must(t, labrunner.WriteJSON(filepath.Join(req.Plan.StateDir, sentPrefix+key), sentRecord{PlanHash: req.PlanHash, Step: step, Command: command, Attempt: 1}))
			must(t, labrunner.WriteJSON(filepath.Join(req.Plan.StateDir, endedPrefix+key), endedRecord{Sent: true}))
		}
		for _, name := range formScripts[3:] {
			send(fmt.Sprintf("create-%d", i), name)
		}
		for _, name := range writeSteps {
			send(fmt.Sprintf("%s-%d", name, i), "probe")
			step, err := stepOf(one, name)
			must(t, err)
			must(t, labrunner.WriteJSON(operationPath(step), operation{}))
			must(t, labrunner.WriteJSON(seenPath(step), seenFiles{}))
		}
		must(t, labrunner.WriteJSON(madePath(one), made{}))
		must(t, labrunner.WriteJSON(labrunner.SmokeOraclePath(req.Plan, v.ID), labrunner.SmokeReceipt{}))
		g := &gathered{req: one, v: v, f: newFindings()}
		g.checksums()
		g.history()
		f.take(v.ID, g.f)
	}
	for _, check := range []string{"checksums", "operation-history"} {
		raw, err := json.Marshal(f.observed[check])
		if err != nil || len(raw) > maxSeen/2 || len(raw) < 2000 {
			t.Errorf("%s: %d bytes, %v", check, len(raw), err)
		}
	}
}
