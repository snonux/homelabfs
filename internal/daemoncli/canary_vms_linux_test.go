package daemoncli

// The canary exercises of hfs-lab (docs/Canary-exercises.md) as an operator gives them, each as a program of its own, on real VMs: this test is
// the person at the machines, and the host of the guests with its fence broker.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/labrunner"
	"git.buetow.org/homelabfs/internal/labrunner/canary"
	"git.buetow.org/homelabfs/internal/labrunner/powercycle"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/fencehost"
)

// canaryProgram is where the daemon and the recovery administrator both reach it.
const canaryProgram = "/var/db/hfs-canary/homelabfs"

type vmCanary struct {
	*takeoverVMs
	site    canary.Site
	file    string // of the site
	harness string
	spare   string // the VM of the store, or ""
	person  sync.WaitGroup
}

func fileHash(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name) //nolint:gosec // of this test or this repository
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// newVMCanary starts the three VMs, and does all that a person does before a deployment: the program, the certificates of etcd, and what the host
// of the guests says to the fence broker and to them.
func newVMCanary(t *testing.T, spare string) *vmCanary {
	t.Helper()
	x := &vmCanary{takeoverVMs: &takeoverVMs{labVMs: newLabVMs(t, nil), at: 2, lost: 0, next: 1}, spare: spare}
	var all sync.WaitGroup
	all.Go(func() {
		x.build()
		x.harness = x.bin + "/hfs-lab"
		for _, command := range []string{"hfs-lab", "homelabfs"} {
			c := exec.CommandContext(t.Context(), "go", "build", "-o", x.bin+"/"+map[string]string{"hfs-lab": "hfs-lab", "homelabfs": "sealer-homelabfs"}[command], "./cmd/"+command) //nolint:gosec // two fixed names
			c.Dir = "../.."
			if out, err := c.CombinedOutput(); err != nil {
				t.Errorf("%v\n%s", err, out)
			}
		}
	})
	x.starts3()
	all.Wait()
	if t.Failed() {
		t.FailNow()
	}
	var members []fencehost.Member
	for m := range x.configs {
		x.configs[m].NodeID = uuidN(0x60 + byte(m)).String()
		members = append(members, fencehost.Member{Node: nodeOf(t, x.configs[m]), Roles: []fencebroker.Role{{Kind: fencebroker.RoleSequencer, Subject: x.volume}, {Kind: fencebroker.RolePartner, Subject: x.volume}, {Kind: fencebroker.RoleReplica, Subject: x.volume}}})
	}
	if err := x.fences.Enrol(uuidN(1), members...); err != nil {
		t.Fatal(err)
	}
	e := startEtcdMembers(t, 1)
	e.withRoles(t)
	x.etcd = e
	for m := range x.configs {
		x.on(m, nil, "! pgrep -l homelabfs && zfs create "+strings.TrimPrefix(x.dir, "/")+" && chmod 700 "+x.dir)
		x.putFile(m, "homelabfs", x.bin+"/homelabfs")
		x.on(m, nil, "chmod 700 "+x.dir+"/homelabfs; set -e; umask 022; mkdir -p "+filepath.Dir(canaryProgram)+"; cp "+x.dir+"/homelabfs "+canaryProgram+"; chmod 755 "+canaryProgram)
		x.putFile(m, "ca.pem", e.pki.ca)
		for _, user := range []string{"daemon", "controller", "root"} {
			if user == "root" && m != 0 {
				continue
			}
			cert, key := e.pki.identity(t, user, false)
			x.putFile(m, user+".crt", cert)
			x.putFile(m, user+".key", key)
		}
		x.handsIn(m)
	}
	if t.Failed() {
		t.FailNow()
	}
	x.writesSite()
	return x
}

func (x *vmCanary) writesSite() {
	t := x.t
	t.Helper()
	dir := t.TempDir()
	script, err := filepath.Abs("../../tools/cloud/vm.sh")
	if err != nil {
		t.Fatal(err)
	}
	vm, here := dir+"/vm-login", dir+"/here-login" // the sealer is this machine
	for name, text := range map[string]string{vm: "#!/bin/bash\nexport SSH_PATIENCE=60 HFS_VMS=" + vmFolder(t) + "\nexec " + script + " ssh \"$@\"\n", here: "#!/bin/bash\neval \"$1\"\n"} {
		if err := os.WriteFile(name, []byte(text), 0o700); err != nil { //nolint:gosec // programs of this test
			t.Fatal(err)
		}
	}
	login := func(name string) []string { return []string{vm, name} }
	s := canary.Site{Version: 1, Disposable: true, Run: uuidN(0x50).String(), Cluster: uuidN(1).String(), Volume: x.volume.String(), Generation: uuidN(0x51).String(), RunK: int(time.Now().Unix() % (1 << 30)), StateDir: dir + "/state",
		Program: canaryProgram, SHA256: fileHash(t, x.bin+"/homelabfs"), Port: 7640, NFSPort: 20490, NewGuests: true, Client: canary.Client{Name: x.names[3], Address: x.addresses[3], Login: login(x.names[3]), Dir: x.dir},
		Etcd: canary.Etcd{CA: x.dir + "/ca.pem", DaemonCert: x.dir + "/daemon.crt", DaemonKey: x.dir + "/daemon.key", ControllerCert: x.dir + "/controller.crt", ControllerKey: x.dir + "/controller.key",
			OperatorCert: x.dir + "/root.crt", OperatorKey: x.dir + "/root.key"},
		Limits: canary.Limits{Command: 180, Settle: 900, Recover: 3600, Return: 1800},
		Files:  []powercycle.File{{Path: vm, SHA256: fileHash(t, vm)}, {Path: here, SHA256: fileHash(t, here)}, {Path: x.harness, SHA256: fileHash(t, x.harness)}}}
	for _, endpoint := range x.etcd.endpoints {
		s.Etcd.Endpoints = append(s.Etcd.Endpoints, strings.Replace(endpoint, "127.0.0.1", hostFromVM, 1))
	}
	// A run has its own UUIDs: the run is in the names of datasets, and the VMs keep those of a run that failed.
	s.Run = fmt.Sprintf("%08x", s.RunK) + s.Run[8:]
	for m := range x.configs {
		s.Nodes = append(s.Nodes, canary.Node{Name: x.names[m], ID: x.configs[m].NodeID, Address: x.addresses[m], Login: login(x.names[m]), Pool: "hfsdata0", Dir: x.dir, FenceDir: x.fence(), Launch: x.dir + "/guest/launch"})
	}
	x.file = dir + "/site.json"
	if x.spare != "" {
		s.Keep = x.keeps(here, login, dir)
	} else {
		no := []string{"/usr/bin/false"} // this process does it
		guests := map[string]map[string][]string{}
		for _, n := range s.Nodes {
			guests[n.Name] = map[string][]string{powercycle.Observe: no, powercycle.Start: no}
		}
		s.Power = &canary.Power{StateDir: dir + "/power", Guests: guests, Harness: x.harness, Site: x.file, Seconds: 3 * 60 * 60,
			Coordination: []powercycle.Target{{Name: "etcd", Kind: powercycle.Coordination, Commands: map[string][]string{powercycle.Observe: no, powercycle.Stop: no, powercycle.Start: no}}},
			Limits:       powercycle.Limits{Observe: 60, Client: 300, Drain: 300, Daemon: 300, Coordination: 60, Guest: 120, GuestStart: 900, Recover: 3600, Copies: 900}}
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := labrunner.ReplaceJSON(x.file, s); err != nil {
		t.Fatal(err)
	}
	x.site = s
}

// keeps makes the recovery administrator on each node, the package, and the machine that never knew the volume.
func (x *vmCanary) keeps(here string, login func(string) []string, dir string) *canary.Keep {
	t := x.t
	t.Helper()
	for m := range x.configs {
		x.on(m, nil, "set -e; pw user show "+snapUser+" >/dev/null 2>&1 || pw useradd "+snapUser+" -u "+strconv.Itoa(snapUID)+" -d /nonexistent -s /usr/sbin/nologin; mkdir -p "+vmEntrance+" "+vmAsk+
			"; rm -f "+vmEntrance+"/* "+vmAsk+"/*; chown root:"+snapUser+" "+vmEntrance+"; chmod 750 "+vmEntrance+"; chown "+snapUser+" "+vmAsk+"; chmod 700 "+vmAsk)
	}
	in := "/root/package-" + filepath.Base(x.dir)
	pkg := x.on(1, strings.NewReader(`{"name":"homelabfs-lab","origin":"sysutils/homelabfs-lab","version":"0.0.1","comment":"test","desc":"test","maintainer":"ports@localhost.invalid","www":"https://example.invalid","prefix":"/usr/local"}`),
		"set -e; umask 077; mkdir "+in+"; cat >"+in+"/manifest; umask 022; mkdir -p "+in+"/root/usr/local/bin; cp "+canaryProgram+" "+in+"/root/usr/local/bin/; echo bin/homelabfs >"+in+
			"/plist; pkg create -M "+in+"/manifest -p "+in+"/plist -r "+in+"/root -o "+in+" >/dev/null 2>&1; cat "+in+"/homelabfs-lab-0.0.1.pkg; rm -r "+in)
	k := &canary.Keep{Sealer: canary.Place{Name: "sealer", Login: []string{here}, Dir: dir + "/sealer", Program: x.bin + "/sealer-homelabfs"}, Store: canary.Place{Name: x.spare, Login: login(x.spare), Dir: "/root/" + filepath.Base(x.dir)},
		Recovery: canary.Recovery{User: snapUser, UID: snapUID, Dir: vmEntrance, Ask: vmAsk}}
	doc, err := os.ReadFile("../../docs/spec/Backup-policy/07-recovery-bundle.md")
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"homelabfs-lab-0.0.1.pkg": pkg, "runbook.md": doc, "keys.txt": []byte("The signer is with the operator, on no host of the volume.\n")} {
		if err := os.WriteFile(dir+"/"+name, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range [][2]string{{"package", "homelabfs-lab-0.0.1.pkg"}, {"runbook", "runbook.md"}, {"keys", "keys.txt"}} {
		k.Files = append(k.Files, canary.Paper{Role: f[0], Path: dir + "/" + f[1], SHA256: fileHash(t, dir+"/"+f[1])})
	}
	for _, role := range []string{"previous", "source", "hosts", "etcd", "fence", "client", "images"} {
		k.Without = append(k.Without, canary.Without{Role: role, Reason: "not-needed-in-this-test"})
	}
	spare := func(args ...string) {
		t.Helper()
		if out, err := x.vm(context.Background(), args...).CombinedOutput(); err != nil {
			t.Errorf("%s: %v: %s", x.spare, err, out)
		}
	}
	t.Cleanup(func() { spare("stop", x.spare) })
	spare("start", x.spare)
	spare("ssh", x.spare, "pkg delete -fy homelabfs-lab >/dev/null 2>&1 || true")
	return k
}

// lab runs hfs-lab. Each line that it says is logged, and given to hears.
func (x *vmCanary) lab(ctx context.Context, hears func(line string), args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, x.harness, args...) //nolint:gosec // built by this test
	var out bytes.Buffer
	said, w := io.Pipe()
	c.Stdout, c.Stderr = &out, w
	c.Cancel = func() error { return c.Process.Signal(os.Interrupt) }
	var reads sync.WaitGroup
	reads.Go(func() {
		for s := bufio.NewScanner(said); s.Scan(); {
			x.t.Log(s.Text())
			if hears != nil {
				hears(s.Text())
			}
		}
	})
	err := c.Run()
	_ = w.Close()
	reads.Wait()
	return out.Bytes(), err
}

// exercise reads the plan, and gives its hash. hears may end the program, which is given again then.
func (x *vmCanary) exercise(name canary.Exercise, persons map[string]func()) {
	t := x.t
	t.Helper()
	began, hash := time.Now(), ""
	if _, err := x.lab(t.Context(), func(line string) { _, hash, _ = strings.Cut(line, "SHA-256 ") }, "canary-plan", "-site", x.file, "-exercise", string(name)); err != nil {
		t.Fatal(err)
	}
	did := map[string]bool{}
	for n := 1; ; n++ {
		ctx, cancel := context.WithCancel(t.Context())
		stop := time.AfterFunc(time.Hour, cancel)
		out, err := x.lab(ctx, func(line string) {
			for at, person := range persons {
				if strings.Contains(line, " "+at+", ") && !did[at] {
					did[at] = true
					if person == nil { // the tool is ended here, and goes on in the next call
						cancel()
						continue
					}
					x.person.Go(person)
				}
			}
		}, "canary-run", "-site", x.file, "-exercise", string(name), "-sha256", hash)
		stop.Stop()
		ended := ctx.Err() != nil
		cancel()
		var rec canary.Record
		if err2 := json.Unmarshal(out, &rec); err == nil && err2 == nil && rec.Result == canary.Pass {
			break
		}
		if !ended || n > 9 {
			for _, d := range rec.Steps {
				if d.Ended.IsZero() {
					t.Logf("%+v", d)
				}
			}
			t.Fatalf("%s: %v %s: %s", name, err, rec.Result, rec.Why)
		}
	}
	x.person.Wait()
	for at := range persons {
		if !did[at] {
			t.Errorf("%s: nobody came to %s", name, at)
		}
	}
	t.Logf("%s PASS after %v", name, time.Since(began).Round(time.Second))
}

func (x *vmCanary) operatorGone() { x.on(0, nil, "rm "+x.dir+"/root.crt "+x.dir+"/root.key") }

// approvesAll carries between C and the fence broker, and approves the stop of A's guest and nothing else, which approves looks at.
func (x *vmCanary) approvesAll() {
	ctx, cancel := context.WithCancel(x.t.Context())
	defer cancel()
	x.person.Go(func() { x.carries(ctx, x.at, x.fence()) })
	attempt, did := "", map[string]bool{}
	x.until("an attempt", func() error {
		lag, err := x.lag(x.at)
		if err == nil && (lag.Takeover == nil || lag.Takeover.Controller == nil || lag.Takeover.Controller.Attempt == "") {
			err = fmt.Errorf("none")
		}
		if err == nil {
			attempt = lag.Takeover.Controller.Attempt
		}
		return err
	})
	x.comesTo(attempt, "the end", func(c *admin.TakeoverController) bool {
		if a := c.Approval; a != nil && !did[a.File] {
			did[a.File] = true
			x.approves(*a, attempt)
		}
		return c.Over
	})
}

func (x *vmCanary) report(want map[string]canary.Result) {
	x.t.Helper()
	out, err := x.lab(x.t.Context(), nil, "canary-report", "-site", x.file)
	var rep canary.Report
	if err != nil || json.Unmarshal(out, &rep) != nil {
		x.t.Fatalf("%v %s", err, out)
	}
	x.t.Logf("%s", out)
	for _, c := range rep.Cases {
		if is, ok := want[c.ID]; ok && c.Result != is || !ok && c.Result != canary.NotRun {
			x.t.Errorf("%s is %s", c.ID, c.Result)
		}
	}
}

// nothingLeft looks itself whether the exercise remove did what it says.
func (x *vmCanary) nothingLeft() {
	x.t.Helper()
	for m := range x.configs {
		if out := x.on(m, nil, "pgrep -l homelabfs; zfs list -H -t all -o name | grep "+x.site.Run[:8]+"; exit 0"); len(out) != 0 {
			x.t.Errorf("%s has %s", x.names[m], out)
		}
	}
	x.on(3, nil, "! grep "+x.dir+" /proc/mounts && ! pgrep -fa '[/]"+x.dir[1:]+"/c'") // which does not name the shell that asks
}

// A volume is deployed, a set of it is kept and brought back on a machine that never knew it, its owner is cut off below a client with open and
// mapped files, and all of it is removed: TestLabCanaryVMs needs the fifth VM of TestLabRecoveryBundleVMs, FreeBSD and off. The tool is ended
// in the middle of each exercise, and given again.
func TestLabCanaryVMs(t *testing.T) {
	spare := os.Getenv("HFS_BUNDLE_VM")
	if spare == "" {
		t.Skip("HFS_BUNDLE_VM does not name a fifth VM")
	}
	x := newVMCanary(t, spare)
	x.exercise(canary.Deploy, map[string]func(){"first-start-b": nil, "operator-gone": x.operatorGone, "install-b": nil})
	x.stateAll()
	x.exercise(canary.Restore, map[string]func(){"pack-b": nil, "seal": nil})
	x.exercise(canary.Fence, map[string]func(){"cut": nil, "mark-stopped": nil, "approved": x.approvesAll, "a-runs": func() {
		if err := x.startsGuest(0); err != nil {
			t.Error(err)
		}
	}})
	x.report(map[string]canary.Result{"deploy": canary.Pass, "restore": canary.Pass, "fence": canary.Pass})
	x.exercise(canary.Remove, map[string]func(){"datasets-gone-b": nil})
	x.nothingLeft()
}

// canaryPower gives the commands of the generated manifest, but for those of the host of the guests, which is this process.
type canaryPower struct {
	*vmPower
	commands powercycle.Commands
}

func (p *canaryPower) Run(ctx context.Context, t powercycle.Target, op string) ([]byte, error) {
	if t.Kind == powercycle.Coordination || t.Kind == powercycle.Guest && op != powercycle.Stop || op == powercycle.Takeover {
		return p.vmPower.Run(ctx, t, op)
	}
	return p.commands.Run(ctx, t, op)
}

// The same deployment is powered off and on again with the manifest that the tool writes, below a client that it started.
func TestLabCanaryPowerVMs(t *testing.T) {
	x := newVMCanary(t, "")
	x.exercise(canary.Deploy, map[string]func(){"operator-gone": x.operatorGone})
	x.stateAll()
	x.exercise(canary.Load, nil)
	out, err := x.lab(t.Context(), nil, "canary-power-manifest", "-site", x.file)
	var m powercycle.Manifest
	if err != nil || json.Unmarshal(out, &m) != nil {
		t.Fatalf("%v %s", err, out)
	}
	p := &canaryPower{&vmPower{takeoverVMs: x.takeoverVMs, commands: powercycle.Commands{Manifest: m}}, powercycle.Commands{Manifest: m}}
	r := func() *powercycle.Runner {
		return &powercycle.Runner{Manifest: m, Executor: p, Clock: powercycle.Wall{}, Say: func(s string) { t.Log(time.Now().Format(time.TimeOnly), s) }}
	}
	if rep, err := r().Off(t.Context()); err != nil || !rep.Complete || !rep.Drained {
		t.Fatalf("%+v, %v", rep, err)
	}
	rep, err := r().On(t.Context())
	if err != nil || !rep.Complete || len(rep.Verified) != 1 {
		t.Fatalf("%+v, %v", rep, err)
	}
	p.person.Wait()
	x.report(map[string]canary.Result{"deploy": canary.Pass, "load": canary.Pass, "power": canary.Pass})
	x.exercise(canary.Remove, nil)
	x.nothingLeft()
}
