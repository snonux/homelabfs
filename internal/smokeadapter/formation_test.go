package smokeadapter

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// The formation of a volume on three nodes, whose scripts run here for real. The fake daemon
// serves once the authority is installed. TestFormationThreeVMs has the real one.

// fakeAuthority is authority-first-identity and authority-first. The authority has a byte that
// is no text, as the real one.
func fakeAuthority(args []string) error {
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	config, output := f.String("config", "", ""), f.String("output", "", "")
	f.Bool("disposable-validation", false, "")
	f.Bool("from-identities", false, "")
	var said [3]*string
	for i, name := range []string{"a", "b", "c"} {
		said[i] = f.String(name, "", "")
	}
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] == "authority-first-identity" {
		raw, err := os.ReadFile(*config)
		if err != nil {
			return err
		}
		var c fakeConfig
		if err := json.Unmarshal(raw, &c); err != nil {
			return err
		}
		return os.WriteFile(*output, fmt.Appendf(nil, "{\"format_version\":1,\"node_id\":%q}\n", c.NodeID), 0o600)
	}
	authority := []byte{0, 0xff, '\n'}
	for _, file := range said {
		raw, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		authority = append(authority, raw...)
	}
	return os.WriteFile(*output, authority, 0o600)
}

// replicate is replication-serve: it has a socket at once, and an export once it has an authority.
func (c fakeConfig) replicate(dir, ready string) {
	if _, err := os.Stat(filepath.Join(dir, "dies")); err == nil {
		fail(io.ErrUnexpectedEOF)
	}
	for _, d := range []string{"incarnations", "normal-journal"} {
		fail(os.Mkdir(filepath.Join(c.Control, d), 0o700))
	}
	fail(os.WriteFile(filepath.Join(c.Control, "incarnations", "i.json"), nil, 0o600))
	fail(os.WriteFile(filepath.Join(c.Control, "normal-journal", "born"), nil, 0o600))
	fail(os.WriteFile(filepath.Join(c.Control, "replication-admin.audit.jsonl"), nil, 0o600))
	lock, err := os.Open(filepath.Join(c.Control, "normal-journal"))
	fail(err)
	fail(syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB))
	end := make(chan os.Signal, 1)
	signal.Notify(end, syscall.SIGTERM)
	socket, err := net.Listen("unix", filepath.Join(c.Control, serveSocket))
	fail(err)
	fmt.Println("serving")
	for {
		select {
		case <-end:
			_ = os.Remove(ready)
			fail(socket.Close())
			if _, err := os.Stat(filepath.Join(dir, "is-a")); err != nil { // A's last calls fail
				fail(os.WriteFile(filepath.Join(c.Control, endsNote), nil, 0o600))
				fmt.Println("closed")
				return
			}
			fmt.Println("closed")
			fmt.Print(endOfA)
			return
		case <-time.After(20 * time.Millisecond):
		}
		_, never := os.Stat(filepath.Join(dir, "no-export"))
		if _, err := os.Stat(c.Authority); err == nil && never != nil {
			if _, err := os.Stat(filepath.Join(dir, "mirrors")); err == nil {
				if _, err := os.Stat(filepath.Join(dir, "mirror")); err != nil {
					fail(newMirror(dir, c))
				}
			}
			fail(os.WriteFile(ready, nil, 0o600))
		}
	}
}

// threeNodes is a lab with a directory of its own for each node. The owner is in the middle of
// the plan's list, so that no place in it passes for a role.
func threeNodes(t *testing.T) *machines {
	t.Helper()
	m := fakeMachines(t)
	live := m.req.Plan.Live
	live.ReplicaInspect, live.FailedRun = true, true
	v := &live.Volumes[0]
	v.Replicas, v.MaxBytes = []string{"f1", "f0", "f2"}, labrunner.SmokeFormedBytes
	v.ReplicaSSH = []labrunner.SmokeSSH{{Address: "192.0.2.21", Port: 22, User: "operator", HostKeyAlias: "f1"}, v.HostSSH,
		{Address: "192.0.2.22", Port: 22, User: "operator", HostKeyAlias: "f2"}}
	v.Formation = &labrunner.SmokeFormation{Addresses: []string{"172.31.254.11", v.NFSServer, "172.31.254.12"}, Port: 7640,
		Etcd: labrunner.SmokeEtcd{Endpoints: []string{"https://172.31.254.20:2379"}, CA: m.path("ca"), Cert: m.path("cert"), Key: m.path("key")}}
	m.pin(t, "keys", "r0 "+hostKey(0)+"\nf0 "+hostKey(1)+"\nf1 "+hostKey(2)+"\nf2 "+hostKey(3)+"\n")
	m.authorize(t)
	m.adapter.pause = 50 * time.Millisecond
	m.file(t, "node", nodeIDs["f0"])
	m.peers = []string{"f1", "f2"}
	for _, name := range m.peers {
		must(t, os.MkdirAll(m.path("nodes", name, "db"), 0o700))
		must(t, os.Symlink(m.path("bin"), m.path("nodes", name, "bin")))
		m.file(t, "nodes/"+name+"/node", nodeIDs[name])
	}
	m.file(t, "nodes/f1/is-a", "")
	m.file(t, "nodes/f2/is-b", "")
	for _, at := range []string{"", "nodes/f1/", "nodes/f2/"} {
		for _, file := range []string{"ca", "cert", "key"} {
			m.file(t, at+file, "a file that nobody may read\n")
		}
	}
	return m
}

var formScripts = []string{"etcd-files", "etcd-files", "etcd-files",
	"host-dir-a", "node-init-a", "host-dir-b", "node-init-b", "host-dir", "node-init",
	"cluster-a", "config-a", "serve-a", "cluster-b", "config-b", "serve-b", "cluster", "config", "serve",
	"identity-a", "join-a", "identity-b", "join-b", "identity", "join-c",
	"authority", "install-a", "authority-copy-b", "install-b", "authority-copy", "install", "mount"}

// formedAt is where the control directory of the volume is on each node.
func (m *machines) formedAt() string {
	return strings.Replace(m.req.Plan.Live.Volumes[0].ControlDir("run"), labrunner.SmokeFormedRoot, "formed", 1)
}

// create forms the volume; a preservation stops all three daemons and keeps what each node
// has; and a second one, which finds them ended, says the same.
func TestFormVolumeAndKeepIt(t *testing.T) {
	m := threeNodes(t)
	m.mustCreate(t)
	if got := m.sent(t); !slices.Equal(got, formScripts) {
		t.Errorf("sent %q", got)
	}
	record, err := readMade(m.req)
	must(t, err)
	v := m.req.Plan.Live.Volumes[0]
	if err := errors.Join(record.nodesOf(v), record.peersOf(v)); err != nil || record.Nodes["f1"] != nodeIDs["f1"] || record.NodeID != nodeIDs["f0"] {
		t.Errorf("record: %+v, %v", record, err)
	}
	// A is the first node of the plan that is not the owner, and all have its authority.
	want := "\x00\xff\n"
	for _, name := range []string{"f1", "f2", "f0"} {
		want += fmt.Sprintf("{\"format_version\":1,\"node_id\":%q}\n", nodeIDs[name])
	}
	places := map[string]string{"f1": "nodes/f1/", "f2": "nodes/f2/", "f0": ""}
	for name, at := range places {
		if raw, err := os.ReadFile(m.path(at + m.formedAt() + "/authority")); err != nil || string(raw) != want {
			t.Errorf("authority of %s: %q, %v", name, raw, err)
		}
		if !m.exists(at + "serving") {
			t.Errorf("%s does not serve", name)
		}
	}
	for _, c := range m.calls(t) {
		if strings.Contains(c, "nobody may read") {
			t.Errorf("a key went out: %s", c)
		}
	}
	if r, err := m.step(t, "create"); err != nil || r.Success || len(m.since(t, len(formScripts))) != 0 {
		t.Errorf("again: %q, %v, %q", r.Message, err, m.since(t, len(formScripts)))
	}

	m.req.PreserveFailedData = true
	for round, want := range [][]string{{"views-before", "names", "unmount", "views-after", "stop", "stop-b", "stop-a", "kept", "kept", "kept"}, {"views-after", "kept", "kept", "kept"}} {
		before := len(m.sent(t))
		r, err := m.step(t, "L10")
		if err != nil || r.Success || !r.ClientsStopped || !r.PreservedFailedData || r.VolumeDeleted || !strings.Contains(string(r.Evidence["failed-data-preserved"]), nodeIDs["f2"]) {
			t.Fatalf("round %d: %+v, %v", round, r, err)
		}
		if got := m.since(t, before); !slices.Equal(got, want) {
			t.Errorf("round %d: sent %q", round, got)
		}
		for name, at := range places {
			if m.exists(at+"serving") || !m.exists(at+volumeAt+"/daemon.log") || !m.exists(at+m.formedAt()+"/authority") || !m.exists(at+m.formedAt()+"/normal-journal") {
				t.Errorf("round %d: %s still serves, or something is gone", round, name)
			}
		}
	}
}

// The plan's size decides about one key, the same on all three nodes, and the daemon must say
// that size.
func TestFormLargeVolume(t *testing.T) {
	const key = "all_origin_nfs_lab_large"
	for name, c := range map[string]struct {
		size int64
		key  bool
	}{"small": {labrunner.SmokeFormedBytes, false}, "large": {labrunner.SmokeFormedLarge, true}, "neither": {labrunner.SmokeFormedLarge + 1, false}} {
		t.Run(name, func(t *testing.T) {
			m := threeNodes(t)
			v := &m.req.Plan.Live.Volumes[0]
			v.MaxBytes = c.size
			m.authorize(t)
			raw, err := formedConfig(m.req.PlanHash, *v, formed{}, "/control")
			if must(t, err); strings.Contains(string(raw), `"`+key+`":true`) != c.key || strings.Contains(string(raw), key) != c.key {
				t.Errorf("configuration: %s", raw)
			}
			if name != "neither" {
				m.mustCreate(t)
				return
			}
			if r, err := m.step(t, "create"); err != nil || r.Success || !strings.Contains(r.Message, "the plan names 524289") {
				t.Errorf("another size than the plan's: %+v, %v", r, err)
			}
		})
	}
}

// tryToForm wants a create that stops with want, after the script last. The case in which C never
// has an export waits until its time is over. On a busy machine that can be before it comes to
// that wait; then it is asked again, on new machines and with twice the time.
func tryToForm(t *testing.T, spare time.Duration, before func(*testing.T, *machines), want, last string) {
	m := threeNodes(t)
	before(t, m)
	m.req.Operation, m.req.Step.ID = "create", "create-0"
	r, err := m.adapter.handle(within(t, keepSeconds*time.Second+spare), m.req)
	if err == nil && !r.Success && spare < time.Minute && strings.Contains(r.Message, " was not asked who it is: ") {
		t.Logf("not enough with %s to spare: %s", spare, r.Message)
		t.Run("again", func(t *testing.T) { tryToForm(t, 2*spare, before, want, last) })
		return
	}
	sent := m.sent(t)
	if err != nil || r.Success || !strings.Contains(r.Message, want) || sent[len(sent)-1] != last {
		t.Errorf("%q, %v, sent %q", r.Message, err, sent)
	}
	if m.exists("mounted") {
		t.Error("it was mounted")
	}
}

// What is missing at one node stops create, and before anything is made if that can be known.
func TestFormVolumeStops(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		before func(*testing.T, *machines)
		want   string
		last   string // the script that is sent last
	}{
		"a key for all at B":    {func(t *testing.T, m *machines) { must(t, os.Chmod(m.path("nodes/f2/key"), 0o640)) }, "failed: private key file", "etcd-files"},
		"no key at B":           {func(t *testing.T, m *machines) { must(t, os.Remove(m.path("nodes/f2/key"))) }, "failed: file", "etcd-files"},
		"no root at A":          {func(t *testing.T, m *machines) { must(t, os.Remove(m.path("nodes/f1/db"))) }, "failed: root", "host-dir-a"},
		"one ID twice":          {func(t *testing.T, m *machines) { m.file(t, "nodes/f2/node", nodeIDs["f1"]) }, "have the same node ID", "node-init-b"},
		"the daemon of B dies":  {func(t *testing.T, m *machines) { m.file(t, "nodes/f2/dies", "") }, "unexpected EOF", "serve-b"},
		"C never has an export": {func(t *testing.T, m *machines) { m.file(t, "no-export", "") }, "does not serve the volume", "install"},
	} {
		t.Run(name, func(t *testing.T) {
			tryToForm(t, 10*time.Second, tc.before, tc.want, tc.last)
		})
	}
}

// A clean L10 that lacks a proof unmounts and keeps such a volume with its daemons. The
// preservation that follows stops them.
func TestCleanL10KeepsAFormedVolume(t *testing.T) {
	m := threeNodes(t)
	m.adapter.health = nil
	m.mustCreate(t)
	r, err := m.step(t, "L10")
	if err != nil || r.Success || r.VolumeDeleted || !strings.Contains(r.Message, "another check is not proven") || !m.exists("serving") || !m.exists("nodes/f1/serving") {
		t.Fatalf("clean: %+v, %v", r, err)
	}
	m.req.PreserveFailedData = true
	if r, err = m.step(t, "L10"); err != nil || !r.PreservedFailedData || m.exists("serving") || m.exists("nodes/f1/serving") || m.exists("nodes/f2/serving") {
		t.Fatalf("then: %+v, %v", r, err)
	}
}

// The preservation believes no node: another configuration or a daemon that is not the
// recorded one leaves the data unproven, and that daemon gets no signal.
func TestKeepNodesRefuses(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		before func(*testing.T, *machines)
		want   string
	}{
		"another configuration at A": {func(t *testing.T, m *machines) { m.file(t, "nodes/f1/"+volumeAt+"/config.json", `{"node_id":"x"}`) }, "failed: recorded configuration"},
		"another PID at B": {func(t *testing.T, m *machines) {
			m.file(t, "nodes/f2/"+m.formedAt()+".pid", fmt.Sprint(os.Getpid()))
		}, "failed: recorded PID"},
		"no authority at A": {func(t *testing.T, m *machines) { must(t, os.Remove(m.path("nodes/f1", m.formedAt(), "authority"))) }, "failed: authority"},
	} {
		t.Run(name, func(t *testing.T) {
			m := threeNodes(t)
			m.mustCreate(t)
			tc.before(t, m)
			m.req.PreserveFailedData = true
			r, err := m.step(t, "L10")
			if err != nil || r.PreservedFailedData || !strings.Contains(r.Message, tc.want) {
				t.Errorf("%q, %v", r.Message, err)
			}
		})
	}
}

// A daemon that died by itself did not end normally, whichever L10 finds that. What it kept is
// kept all the same, once nothing says any more that it runs.
func TestKeepNodesAfterADeath(t *testing.T) {
	m := threeNodes(t)
	m.mustCreate(t)
	raw, err := os.ReadFile(m.path("nodes/f2/" + m.formedAt() + ".pid"))
	must(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	must(t, err)
	must(t, syscall.Kill(pid, syscall.SIGKILL))
	for deadline := time.Now().Add(10 * time.Second); syscall.Kill(pid, 0) == nil && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	m.req.PreserveFailedData = true
	r, err := m.step(t, "L10")
	if err != nil || r.PreservedFailedData || slices.Contains(r.Checks, "normal-unpublish") || slices.Contains(r.Checks, "retained-inventory") || !strings.Contains(r.Message, "f2 stop") {
		t.Fatalf("the first: %+v, %v", r, err)
	}
	// daemon(8) removes the PID file of a daemon that dies; after a boot a person has to.
	if err := os.Remove(m.path("nodes/f2/" + m.formedAt() + ".pid")); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	before := len(m.sent(t))
	r, err = m.step(t, "L10")
	if err != nil || !r.PreservedFailedData || slices.Contains(r.Checks, "normal-unpublish") || !slices.Contains(r.Checks, "failed-data-preserved") || !strings.Contains(r.Message, "f2 stop: an earlier L10 could not stop") {
		t.Errorf("the second: %+v, %v", r, err)
	}
	if got := m.since(t, before); !slices.Equal(got, []string{"views-after", "kept", "kept", "kept"}) {
		t.Errorf("sent %q", got)
	}
}

// With too little time left no daemon is told to stop, since a stop that is cut has no end; and
// a record of create that lacks a daemon stops L10 before the unmount.
func TestKeepNodesSendsNothingInVain(t *testing.T) {
	m := threeNodes(t)
	m.mustCreate(t)
	record := madePath(m.req)
	raw, err := os.ReadFile(record)
	must(t, err)
	var made map[string]any
	must(t, json.Unmarshal(raw, &made))
	delete(made["peers"].(map[string]any), "f2")
	must(t, os.Remove(record))
	must(t, labrunner.WriteJSON(record, made))
	m.req.PreserveFailedData = true
	before := len(m.sent(t))
	if r, err := m.step(t, "L10"); err != nil || r.PreservedFailedData || !strings.Contains(r.Message, "names no daemon of f2") || len(m.since(t, before)) != 0 {
		t.Errorf("a record without f2: %q, %v, sent %q", r.Message, err, m.since(t, before))
	}
	must(t, os.WriteFile(record, raw, 0o600))
	r, err := m.adapter.handle(within(t, (stopSeconds-2)*time.Second), m.req)
	if err != nil || r.PreservedFailedData || !strings.Contains(r.Message, "it was not told to stop") || slices.Contains(m.sent(t), "stop") || !m.exists("serving") {
		t.Errorf("no time: %q, %v", r.Message, err)
	}
	if r, err := m.step(t, "L10"); err != nil || !r.PreservedFailedData || !slices.Contains(r.Checks, "normal-unpublish") || m.exists("serving") {
		t.Errorf("then: %+v, %v", r, err)
	}
}

// If create sent nothing, all three nodes are asked whether anything is there.
func TestPreservationWithoutAFormedVolume(t *testing.T) {
	m := threeNodes(t)
	m.req.PreserveFailedData = true
	if r, err := m.step(t, "L10"); err != nil || !r.Success || !r.PreservedFailedData {
		t.Fatalf("%+v, %v", r, err)
	}
	must(t, os.MkdirAll(m.path("nodes/f2", volumeAt), 0o700))
	if r, err := m.step(t, "L10"); err != nil || r.PreservedFailedData || !strings.Contains(r.Message, "create was never sent, but there is") {
		t.Fatalf("something at f2: %+v, %v", r, err)
	}
}
