package canary

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/labrunner/powercycle"
)

func uuid(t testing.TB, n int) string {
	t.Helper()
	text := fmt.Sprintf("%08x-0000-4000-8000-%012x", n, n)
	if _, err := fsapi.ParseUUID(text); err != nil {
		t.Fatal(err)
	}
	return text
}

// testSite is a whole site with all that it can have, below one directory.
func testSite(t testing.TB) Site {
	t.Helper()
	dir := t.TempDir()
	s := Site{Version: 1, Disposable: true, Run: uuid(t, 1), Cluster: uuid(t, 2), Volume: uuid(t, 3), Generation: uuid(t, 4), RunK: 7, StateDir: dir + "/state",
		Program: "/opt/hfs/homelabfs", SHA256: strings.Repeat("ab", 32), Port: 7600, NFSPort: 12049, NewGuests: true,
		Client: Client{Name: "client", Address: "192.0.2.20", Login: []string{"/usr/bin/ssh", "client"}, Dir: dir + "/client"},
		Etcd: Etcd{Endpoints: []string{"https://192.0.2.30:2379", "https://192.0.2.31:2379"}, CA: "/opt/hfs/ca.pem", DaemonCert: "/opt/hfs/d.pem", DaemonKey: "/opt/hfs/d.key", ControllerCert: "/opt/hfs/c.pem",
			ControllerKey: "/opt/hfs/c.key", OperatorCert: "/opt/hfs/o.pem", OperatorKey: "/opt/hfs/o.key"},
		Limits: Limits{Command: 30, Settle: 30, Recover: 30, Return: 30}}
	for i, name := range []string{"n-a", "n-b", "n-c"} {
		s.Nodes = append(s.Nodes, Node{Name: name, ID: uuid(t, 10+i), Address: fmt.Sprintf("192.0.2.1%d", i), Login: []string{"/usr/bin/ssh", name}, Pool: "hfsdata0", Dir: "/hfsdata0/canary",
			FenceDir: "/hfsdata0/canary/fence", Launch: "/hfsdata0/canary/launch"})
	}
	place := func(name string) Place {
		return Place{Name: name, Login: []string{"/usr/bin/ssh", name}, Dir: "/var/" + name}
	}
	s.Keep = &Keep{Sealer: place("sealer"), Store: place("store"), Recovery: Recovery{User: "hfsrec", UID: 1100, Dir: "/var/run/hfsrec", Ask: "/var/ask/hfsrec"}, Without: []Without{{"boot", "a-test-has-none"}}}
	s.Keep.Sealer.Program = "/opt/hfs/homelabfs"
	for _, role := range []string{"package", "keys", "runbook"} {
		file := dir + "/" + role + ".txt"
		if err := os.WriteFile(file, []byte(role), 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(role))
		s.Keep.Files = append(s.Keep.Files, Paper{role, file, hex.EncodeToString(sum[:])})
	}
	echo := func(ops ...string) map[string][]string {
		m := map[string][]string{}
		for _, op := range ops {
			m[op] = []string{"/bin/echo", op}
		}
		return m
	}
	harness := powercycle.File{Path: "/opt/hfs/hfs-lab", SHA256: strings.Repeat("cd", 32)}
	s.Files = []powercycle.File{harness}
	guests := map[string]map[string][]string{}
	for _, n := range s.Nodes {
		guests[n.Name] = echo("observe", "start")
	}
	s.Power = &Power{StateDir: dir + "/power", Seconds: 7200, Harness: harness.Path, Site: dir + "/site.json", Guests: guests,
		Coordination: []powercycle.Target{{Name: "etcd", Kind: powercycle.Coordination, Commands: echo("observe", "start", "stop")}},
		Limits:       powercycle.Limits{Observe: 60, Client: 300, Drain: 300, Daemon: 300, Coordination: 60, Guest: 120, GuestStart: 900, Recover: 3600, Copies: 900}}
	return s
}

// world answers for all machines. It knows which effects there are, and fails the test if one that must not be had twice is.
type world struct {
	t    *testing.T
	s    Site
	r    *Runner
	a    record.NormalAuthority
	raw  []byte
	hash string

	mu     sync.Mutex
	did    []string        // the scripts that had their effect, in order
	has    map[string]bool // by the exercise, the attempt and the name of the step
	seen   int             // how often somebody asked for an effect
	before func(Step) error
	after  func(Step) error
	says   func(Step, string) string // changes an answer
	client func(ctx context.Context, script string, in io.Reader, out io.Writer) error
}

func newWorld(t *testing.T) *world {
	s := testSite(t)
	w := &world{t: t, s: s, has: map[string]bool{}}
	id := func(text string) record.UUID {
		u, err := fsapi.ParseUUID(text)
		if err != nil {
			t.Fatal(err)
		}
		return record.UUID(u)
	}
	a, b, c := id(s.Nodes[0].ID), id(s.Nodes[1].ID), id(s.Nodes[2].ID)
	w.a = record.NormalAuthority{Cluster: id(s.Cluster), Registry: id(uuid(t, 20)), RegistryRevision: 1, RecoveryGeneration: id(uuid(t, 21)), Closure: id(uuid(t, 22)), ManifestVersion: 1, Admitted: []record.UUID{a, b, c},
		Volumes:   []record.NormalVolume{{Volume: id(s.Volume), Generation: id(uuid(t, 23)), Configuration: id(uuid(t, 24)), Epoch: 1, Replicas: []record.UUID{a, b, c}}},
		Sequencer: record.Launch{Node: a, Incarnation: id(uuid(t, 25))}, OwnerPartner: record.Launch{Node: b, Incarnation: id(uuid(t, 26))}, FenceLineage: []record.Hash{{1}}}
	w.encodes()
	w.again()
	return w
}

func (w *world) encodes() {
	raw, err := record.EncodeNormalAuthority(w.a)
	if err != nil {
		w.t.Fatal(err)
	}
	h, err := record.NormalAuthorityHash(w.a)
	if err != nil {
		w.t.Fatal(err)
	}
	w.raw, w.hash = raw, hex.EncodeToString(h[:])
}

// again is the next call of the tool: another process, with nothing but the files.
func (w *world) again() *Runner {
	w.r = &Runner{Site: w.s, Executor: w, Now: time.Now, Pause: time.Millisecond, Say: func(string) {}}
	return w.r
}

func (w *world) run(e Exercise, attempt int) (Record, error) {
	w.t.Helper()
	p, err := PlanOf(w.s, e, attempt)
	if err != nil {
		w.t.Fatal(err)
	}
	h, err := p.Hash()
	if err != nil {
		w.t.Fatal(err)
	}
	return w.again().Run(w.t.Context(), e, attempt, h)
}

func (w *world) passes(e Exercise, attempt int) {
	w.t.Helper()
	if x, err := w.run(e, attempt); err != nil || x.Result != Pass {
		w.t.Fatalf("%s: %v %+v", e, err, x.Result)
	}
}

// Run finds the step that the script is of, by its whole text.
func (w *world) Run(ctx context.Context, machine, script string, in io.Reader, out io.Writer) error {
	var s Step
	ask := false
	w.r.mu.Lock()
	at := w.r.state.Records[len(w.r.state.Records)-1]
	now, key := at.Steps, func(s Step) string { return fmt.Sprint(at.Exercise, at.Attempt, s.Name) }
	for _, x := range w.r.plan.Steps {
		if !slices.ContainsFunc(now, func(d Done) bool { return d.Name == x.Name && d.Ended.IsZero() }) {
			continue
		}
		text, _ := fill(x.Script, w.r.state.Values)
		look, _ := fill(x.Seen, w.r.state.Values)
		if x.At == machine && (script == text || script == look) {
			s, ask = x, script != text
		}
	}
	w.r.mu.Unlock()
	if s.Name == "" || strings.Contains(script, "${") && !strings.Contains(script, "${rounds") {
		w.t.Errorf("a script at %s is of no step of the plan: %s", machine, script)
		return errors.New("no such step")
	}
	if in != nil {
		if b, err := io.ReadAll(in); err != nil || len(b) == 0 {
			w.t.Errorf("%s reads nothing: %v", s.Name, err)
		} else {
			in = bytes.NewReader(b)
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if ask {
		w.seen++
		if w.client != nil && machine == w.s.Client.Name {
			return w.client(ctx, script, in, out)
		}
		if s.SeenCheck != "" {
			_, err := io.WriteString(out, w.status(w.has[key(s)], false))
			return err
		}
		_, err := io.WriteString(out, map[bool]string{true: "yes\n", false: "no\n"}[w.has[key(s)]])
		return err
	}
	if w.before != nil {
		if err := w.before(s); err != nil {
			return err
		}
	}
	if s.Seen != "" && w.has[key(s)] {
		w.t.Errorf("%s was done twice", s.Name)
	}
	if w.client != nil && machine == w.s.Client.Name {
		if err := w.client(ctx, script, in, out); err != nil {
			return err
		}
	} else {
		text := w.answer(s)
		if w.says != nil {
			text = w.says(s, text)
		}
		if _, err := io.WriteString(out, text); err != nil {
			return err
		}
	}
	w.has[key(s)] = true
	w.did = append(w.did, s.Name)
	if w.after != nil {
		return w.after(s)
	}
	return nil
}

func (w *world) text(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		w.t.Error(err)
	}
	return string(raw) + "\n"
}

const attemptID = "00000077-0000-4000-8000-000000000077"

// status is what C says while a takeover stands.
func (w *world) status(begun, over bool) string {
	c := &admin.TakeoverController{State: "IDLE"}
	if begun {
		c = &admin.TakeoverController{State: "WAITING", Attempt: attemptID, Runs: true, Step: "C5", Approval: &admin.TakeoverApproval{File: "approve-1", VM: w.s.Nodes[0].Name, Node: w.s.Nodes[0].ID, Stop: true}}
	}
	if over {
		c = &admin.TakeoverController{State: "FINISHED", Attempt: attemptID, Over: true}
	}
	return w.text(admin.Response{Version: 1, ReplicationLag: &admin.ReplicationLag{Takeover: &admin.Takeover{Controller: c}, EtcdGate: &admin.EtcdGate{State: "OPEN"},
		Entries: []admin.LagEntry{{ReplicaNode: w.s.Nodes[0].ID, State: "CURRENT"}, {ReplicaNode: w.s.Nodes[1].ID, State: "HOLE", FramesBehind: 7}}}})
}

func (w *world) answer(s Step) string {
	n := w.s.Nodes
	set := func(phase string) string {
		st := admin.SnapshotBarrierStatus{Phase: phase}
		if phase == "RELEASED" {
			is := "CAPTURED"
			st.Outcome = &is
		}
		return w.text(st)
	}
	switch s.Check {
	case "up":
		return "up\n"
	case "json":
		if s.Name == "oracle" {
			return w.text(map[string]seenFile{".": {Kind: "directory", Mode: 0o755}, "x": {Kind: "file", Mode: 0o600, SHA256: hexOfText("x")}})
		}
		return "{}\n"
	case "clock":
		return fmt.Sprintln(time.Now().Unix())
	case "guids-a", "guids-b", "guids-c":
		at := s.Check[len(s.Check)-1] - 'a' + 1
		return fmt.Sprintf("control %d1 -\njournal %d2 -\ndata %d3 -\n", at, at, at)
	case "authority":
		return string(w.raw)
	case "registered":
		return w.text(map[string]any{"authority_hash": w.hash, "revision": 5})
	case "open", "attempt-before":
		return w.status(false, false)
	case "unblocked":
		return w.text(admin.TakeoverPlan{Found: admin.TakeoverFound{Node: n[2].ID, Installed: true, A: &admin.PlanLaunch{Node: n[0].ID}, B: &admin.PlanLaunch{Node: n[1].ID}}})
	case "begun":
		return w.text(admin.TakeoverReply{Attempt: attemptID})
	case "asks":
		return w.status(true, false)
	case "finished", "copied":
		return w.status(true, true)
	case "count":
		return "9\n"
	case "base":
		dir := n[2].Dir + "/control/authority.successor-"
		return w.text(admin.TakeoverReply{Files: []string{dir + strings.Repeat("cd", 32), dir + strings.Repeat("cd", 32) + ".base"}})
	case "held":
		return set("HELD")
	case "captured":
		return set("RELEASED")
	case "forgotten":
		return set("RELEASED")
	case "signer":
		return w.text(map[string]string{"signer": strings.Repeat("12", 32)})
	case "sums":
		return w.text(map[string]string{"sums_sha256": strings.Repeat("34", 32)})
	}
	if s.Name == "fetch-files" {
		return archive(w.t, tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o700}, tar.Header{Name: "./x", Typeflag: tar.TypeReg, Mode: 0o600, Size: 1})
	}
	return "said\n"
}

func hexOfText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// archive has an x in each file of one byte.
func archive(t *testing.T, all ...tar.Header) string {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, h := range all {
		h.ModTime = time.Unix(0, 0)
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := io.WriteString(w, strings.Repeat("x", int(h.Size))); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// realClient runs the scripts of the client here. Both mounts are one directory, which the test sees too.
func (w *world) realClient() (volume string) {
	w.t.Helper()
	for _, name := range []string{"python3", "setsid", "tar"} {
		if _, err := exec.LookPath(name); err != nil {
			w.t.Skip(err)
		}
	}
	if os.Geteuid() != 0 {
		w.t.Skip("the files of the client have other owners, which needs root")
	}
	top := filepath.Dir(w.s.Client.Dir)
	volume = top + "/volume"
	bin := top + "/bin"
	last := "#!/bin/sh\nfor at; do :; done\n"
	for name, text := range map[string]string{
		"mount":      last + "rmdir $at && ln -s " + volume + " $at\n",
		"mount.nfs":  last,
		"umount":     last + "rm $at && mkdir $at\n",
		"mountpoint": last + "[ -L $at ]\n",
		"sleep":      last + "exec /bin/sleep $(python3 -c \"print(min(3, $at))\")\n",
	} {
		if err := errors.Join(os.MkdirAll(bin, 0o700), os.MkdirAll(volume, 0o700), os.WriteFile(filepath.Join(bin, name), []byte(text), 0o700)); err != nil { //nolint:gosec // a program of the test
			w.t.Fatal(err)
		}
	}
	w.client = func(ctx context.Context, script string, in io.Reader, out io.Writer) error {
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script) //nolint:gosec // of the plan
		cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin:/usr/sbin:/sbin"}
		var said bytes.Buffer
		cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, &said
		cmd.WaitDelay = time.Second
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%w: %s", err, said.String())
		}
		return nil
	}
	w.t.Cleanup(func() {
		files, _ := filepath.Glob(w.s.Client.Dir + "/*.pid")
		for _, f := range files {
			raw, _ := os.ReadFile(f)                                                               //nolint:gosec // of this test
			_ = exec.Command("/bin/kill", "-KILL", "--", "-"+strings.TrimSpace(string(raw))).Run() //nolint:gosec // the group that the test started
		}
	})
	return volume
}
