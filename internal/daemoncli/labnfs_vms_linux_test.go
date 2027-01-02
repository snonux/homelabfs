package daemoncli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// vmStep limits one command on a VM, and the wait for one line of a daemon's log
// or for its end. Without KVM a VM is ten times slower than this host, so it is
// wide. The daemons and the client keep their own limits.
const vmStep = 3 * time.Minute

// labVMs are milestone M1 in VMs: the three daemons run on three FreeBSD VMs
// with a pool each and the client on a fourth, all as programs under ssh. The
// etcd runs in this process, because it is no part of what M1 shows. The
// configs name paths on the VMs until fetch.
type labVMs struct {
	*labProcesses
	names     [4]string // A, B, C, and the client or a fourth node
	addresses [4]string
	dir       string // this run's folder, on every VM; kept
	logsIn    string // the folder of the daemons' logs; "" is dir
	starts    int    // of all daemons
	members   int    // of etcd; 0 is one
	flags     string // of replication-serve
	etcd      *etcdMembers
	export    func(c *Config, listen string)
	user      string                                 // of the daemons and their commands; "" is root
	prepared  func(m int)                            // called when VM m has its folder and node identity, or nil
	keys      func(m int, c *Config, e *etcdMembers) // changes a configuration before it is written, or nil
	tags      string                                 // of the build
	daemon    string                                 // another program than homelabfs replication-serve, or ""
	volume    record.UUID
	port      int       // of the replication
	nodeIDs   [4]string // that the nodes have already, as they have another volume too; or ""
	also      []string  // the other volumes' first authorities, files on A's VM
}

// vm is a command of tools/cloud/vm.sh.
func (v *labVMs) vm(ctx context.Context, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, vmScript(), args...) //nolint:gosec // the names come from who runs the test
	c.WaitDelay = 10 * time.Second                     // a killed ssh must not hold this test by its pipe
	return c
}

// on runs script on VM m, with stdin, and returns its output.
func (v *labVMs) on(m int, stdin io.Reader, script string) []byte {
	v.t.Helper()
	out, err := v.try(m, stdin, script)
	if err != nil {
		v.t.Fatal(err)
	}
	return out
}

// try is on for a script that may fail. The error has all that it said.
func (v *labVMs) try(m int, stdin io.Reader, script string) ([]byte, error) {
	return v.tryFor(vmStep, m, stdin, script)
}

// tryFor is try for a script that takes longer.
func (v *labVMs) tryFor(limit time.Duration, m int, stdin io.Reader, script string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(v.t.Context(), limit)
	defer cancel()
	c := v.vm(ctx, "ssh", v.names[m], script)
	var said bytes.Buffer
	c.Stdin, c.Stderr = stdin, &said
	out, err := c.Output()
	if err != nil {
		return out, fmt.Errorf("%s: %s: %w\n%s%s", v.names[m], script, err, out, said.String())
	}
	return out, nil
}

// put writes a private file of the daemon's user into this run's folder on VM m.
func (v *labVMs) put(m int, name string, r io.Reader) {
	v.t.Helper()
	script := "umask 077; cat >" + v.dir + "/" + name
	if m != 3 {
		script += v.given(v.dir + "/" + name)
	}
	v.on(m, r, script)
}

// given ends a script of root that made names for the daemon's user.
func (v *labVMs) given(names string) string {
	if v.user == "" {
		return ""
	}
	return " && chown " + v.user + " " + names
}

func (v *labVMs) putFile(m int, name, local string) {
	v.t.Helper()
	f, err := os.Open(local) //nolint:gosec // written by this test
	if err != nil {
		v.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	v.put(m, name, f)
}

func (v *labVMs) homelabfs(m int, args string) []byte {
	v.t.Helper()
	return v.on(m, nil, v.program()+args)
}

// program is how a shell of root on a VM starts homelabfs as the daemon's user.
func (v *labVMs) program() string { return v.as() + v.dir + "/homelabfs " }

// as starts a program as the daemon's user and as this very process: chroot to / only changes the user.
func (v *labVMs) as() string {
	if v.user == "" {
		return ""
	}
	return "chroot -u " + v.user + " -g " + v.user + " / "
}

func (v *labVMs) address(m int) string { return v.addresses[m] }

// startLabVMs takes the running VMs that HFS_M1_VMS names, in the order A, B, C,
// client. tools/cloud/three-nodes.sh makes and starts them. export sets the keys
// of the export.
func startLabVMs(t *testing.T, export func(*Config, string)) *labVMs {
	t.Helper()
	v := newLabVMs(t, export)
	v.start()
	return v
}

// newLabVMs is startLabVMs before anything is on the VMs.
func newLabVMs(t *testing.T, export func(*Config, string)) *labVMs {
	t.Helper()
	names := strings.Fields(os.Getenv("HFS_M1_VMS"))
	if len(names) == 3 && standing() {
		names = append(names, "") // the rows that run there need no fourth
	}
	if len(names) != 4 {
		t.Skip("HFS_M1_VMS does not name four VMs (A, B, C, client): run tools/cloud/three-nodes.sh")
	}
	if labNodes == 4 { // D in the place of the client
		if names[3] = os.Getenv("HFS_M1_FOURTH"); names[3] == "" {
			t.Skip("HFS_M1_FOURTH does not name the VM of a fourth node: run tools/cloud/rows.sh FourthNode")
		}
	}
	v := &labVMs{export: export, names: [4]string(names), volume: uuidN(7), port: 7640, dir: "/" + rowPool() + "/m1-" + time.Now().UTC().Format("20060102-150405"),
		labProcesses: &labProcesses{catchUpCluster: &catchUpCluster{serveCluster: placesFor(t, labNodes)}}}
	if standing() {
		v.logsIn = path.Join(os.Getenv(guestsLogs), path.Base(v.dir))
	}
	for m, name := range names {
		if name == "" {
			continue
		}
		out, err := v.vm(t.Context(), "address", name).Output()
		if err != nil {
			t.Fatalf("no VM %s: %v", name, err)
		}
		v.addresses[m] = strings.TrimSpace(string(out))
	}
	return v
}

func (v *labVMs) start() {
	v.t.Helper()
	v.build()
	v.on(3, nil, "mkdir -p -m 700 "+v.dir)
	v.putFile(3, "hfs-m1-client", filepath.Join(v.bin, "hfs-m1-client"))
	v.on(3, nil, "chmod 700 "+v.dir+"/hfs-m1-client")
	for m := range v.configs {
		v.prepare(m)
	}
	v.etcd = v.configure()
	v.t.Cleanup(v.clean)
	if v.ordered() {
		v.flags = v.formationDirs() // authority-register makes the policy
	} else {
		livePolicyAt(v.t, v.etcd.client(coord.Operator), v.serveCluster, v.address)
	}
	for m := range v.configs {
		v.launch(m)
	}
}

// build builds the daemon for FreeBSD and the client for this Linux.
func (v *labVMs) build() {
	v.t.Helper()
	if v.bin = os.Getenv(guestsBuilt); v.bin != "" {
		return
	}
	v.bin = v.t.TempDir()
	for command, system := range map[string]string{"homelabfs": "freebsd", "hfs-m1-client": "linux"} {
		c := exec.CommandContext(v.t.Context(), "go", "build", "-tags="+v.tags, "-ldflags=-s -w", "-o", v.bin+"/", "./cmd/"+command) //nolint:gosec // two fixed names
		c.Dir, c.Env = "../..", append(os.Environ(), "GOOS="+system, "GOARCH=amd64", "CGO_ENABLED=0")
		if out, err := c.CombinedOutput(); err != nil {
			v.t.Fatalf("build %s: %v\n%s", command, err, out)
		}
	}
}

// prepare gives VM m an empty dataset of its own pool and a new node identity.
func (v *labVMs) prepare(m int) {
	v.t.Helper()
	v.on(m, nil, "! pgrep -l homelabfs && zfs create "+strings.TrimPrefix(v.dir, "/")+" && chmod 700 "+v.dir+" && mkdir -m 700 "+v.dir+"/mount")
	v.putFile(m, "homelabfs", filepath.Join(v.bin, "homelabfs"))
	v.on(m, nil, "chmod 700 "+v.dir+"/homelabfs"+v.given(v.dir+" "+v.dir+"/mount"))
	var node nodeIdentity
	init := "node-init --control " + v.dir + "/control"
	if v.nodeIDs[m] != "" {
		init += " --node-id " + v.nodeIDs[m]
	}
	if err := json.Unmarshal(v.homelabfs(m, init), &node); err != nil {
		v.t.Fatal(err)
	}
	v.configs[m] = Config{FormatVersion: 1, NodeID: node.NodeID, VolumeID: v.volume.String(), ControlDir: v.dir + "/control", VolumeDir: v.dir + "/volume", Mountpoint: v.dir + "/mount"}
	if v.prepared != nil {
		v.prepared(m)
	}
}

// configure starts the etcd and gives each VM its configuration.
func (v *labVMs) configure() *etcdMembers {
	v.t.Helper()
	e := v.etcd
	if e == nil { // no other volume has one
		e = startEtcdMembers(v.t, max(1, v.members))
		v.brings(e)
	}
	ca, cert, key := e.pki.client(v.t)
	for m := range v.configs {
		c := &v.configs[m]
		v.export(c, v.addresses[m]+":20490")
		c.AllOriginNFSLabClient = v.addresses[3]
		c.AllOrigin, c.AllOriginAuthority, c.AllOriginCluster, c.AllOriginPort = true, filepath.Join(c.ControlDir, "authority"), v.dir+"/cluster.json", v.port
		for _, endpoint := range e.endpoints {
			c.AllOriginEtcdEndpoints = append(c.AllOriginEtcdEndpoints, strings.Replace(endpoint, "127.0.0.1", etcdFromVM(), 1))
		}
		c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = v.dir+"/ca.pem", v.dir+"/etcd.crt", v.dir+"/etcd.key"
	}
	for m := range v.configs {
		if v.keys != nil {
			v.keys(m, &v.configs[m], e)
		}
	}
	for m, c := range v.configs {
		raw, err := json.Marshal(c)
		if err != nil {
			v.t.Fatal(err)
		}
		v.put(m, "config.json", bytes.NewReader(raw))
		v.put(m, "cluster.json", bytes.NewReader(v.clusterJSON(v.address)))
		for name, local := range map[string]string{"ca.pem": ca, "etcd.crt": cert, "etcd.key": key} {
			v.putFile(m, name, local)
		}
	}
	return e
}

// launch starts daemon m in the foreground of an ssh session, which carries its
// log and its exit status. The log is kept on the VM too, one file for each start:
// it outlives this test.
func (v *labVMs) launch(m int) {
	v.t.Helper()
	v.starts++
	log := cmp.Or(v.logsIn, v.dir) + "/log" + itoa(v.starts)
	daemon := v.daemon
	if daemon == "" {
		daemon = v.program() + "replication-serve"
	}
	v.track(m, v.vm(context.Background(), "ssh", v.names[m], "cd "+v.dir+" && echo $$ >pid && mkfifo "+log+".pipe && { tee "+log+" <"+log+".pipe & } && exec "+daemon+v.flags+" --config "+v.dir+"/config.json >"+log+".pipe 2>&1"))
}

func (v *labVMs) term(m int) {
	v.t.Helper()
	v.on(m, nil, "kill -TERM $(cat "+v.dir+"/pid)")
	v.ended(m, vmStep)
}

// clean ends the daemons of this run that a failure left running, and no others.
// The folders stay on the VMs.
func (v *labVMs) clean() {
	for m := range v.daemons {
		if v.daemons[m] == nil {
			continue // not started
		}
		if v.t.Failed() {
			ctx, cancel := context.WithTimeout(context.Background(), vmStep)
			out, err := v.vm(ctx, "ssh", v.names[m], "p=$(cat "+v.dir+"/pid) && ! ps -p $p -o args= | grep -q 'homelabfs replication-serve' || { kill -TERM $p; pwait -t 60 $p; }").CombinedOutput()
			cancel()
			if err != nil {
				v.t.Logf("daemon %d on %s may still run: %v\n%s", m, v.names[m], err, out)
			}
			v.t.Logf("daemon %d on %s, files in %s:\n%s", m, v.names[m], v.dir, v.logs[m].String())
		}
		_ = v.daemons[m].Process.Kill() // the ssh of a daemon that is gone already
	}
}

// logged waits for a line in the log of daemon m.
func (v *labVMs) logged(m int, line string) {
	v.t.Helper()
	v.loggedTimes(m, line, 1)
}

// loggedTimes waits until the daemon of this start has said line that many times.
func (v *labVMs) loggedTimes(m int, line string, times int) {
	v.t.Helper()
	for end := time.Now().Add(vmStep); strings.Count(v.logs[m].String(), line) < times; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			v.t.Fatalf("daemon %d on %s never said %q %d times", m, v.names[m], line, times)
		}
	}
}

// client runs the test client on its own VM. B's daemon stops half way.
func (v *labVMs) client() {
	v.t.Helper()
	ctx, cancel := context.WithTimeout(v.t.Context(), 2*vmStep)
	defer cancel()
	from := v.addresses[3]
	exchange(v.t, v.vm(ctx, "ssh", v.names[3], v.dir+"/hfs-m1-client --disposable-validation --volume "+v.configs[0].VolumeID+
		" --a "+v.configs[0].AllOriginNFSLabListen+" --c "+v.configs[2].AllOriginNFSLabListen+" --a-source "+from+":900 --c-source "+from+":901"), func() { v.term(1) })
}

// fetch copies the control directories of the stopped daemons here, where the
// checks of labProcesses read them.
func (v *labVMs) fetch() {
	v.t.Helper()
	for m := range v.configs {
		local := v.t.TempDir()
		c := exec.CommandContext(v.t.Context(), "tar", "-xpf", "-", "-C", local) //nolint:gosec // a folder of this test
		c.Stdin = bytes.NewReader(v.on(m, nil, "tar -C "+v.dir+" --exclude '*.sock' -cf - control"))
		if out, err := c.CombinedOutput(); err != nil {
			v.t.Fatalf("control directory of %s: %v\n%s", v.names[m], err, out)
		}
		v.configs[m].ControlDir = filepath.Join(local, "control")
	}
}

// Milestone M1 in VMs: TestLabNFSThreeProcesses with three FreeBSD machines that
// have a disk each, and a client on a fourth. All three stay out when they start
// again.
func TestLabNFSThreeVMs(t *testing.T) {
	v := startLabVMs(t, withLabNFS)
	a := v.form()
	v.logged(0, labReady)
	v.logged(2, labReady)
	v.logged(1, labIsB)
	v.client()
	v.notOver(2) // before A stops: that ends the session, and C may say so
	v.term(0)
	v.notOver(0)
	v.term(2)
	v.fetch()
	v.journals(a)
	for m := range v.configs {
		v.launch(m)
		select {
		case err := <-v.exits[m]:
			if err == nil || !strings.Contains(v.logs[m].String(), "stays out") {
				t.Errorf("daemon %d started again: %v", m, err)
			}
		case <-time.After(vmStep):
			t.Errorf("daemon %d runs again", m)
		}
	}
}

// form makes the one authority of the three live daemons and installs it. Each
// node writes its public identity; A's VM makes the source from the three files.
func (v *labVMs) form() record.NormalAuthority {
	v.t.Helper()
	v.builds()
	if v.ordered() {
		v.register()
	}
	return v.installs()
}

// builds has the first authority built, in the file exchange/source at A.
func (v *labVMs) builds() {
	v.t.Helper()
	var from, kind string
	if v.ordered() {
		kind = "--ordered "
	}
	for m, node := range []string{"a", "b", "c", "d"}[:len(v.configs)] {
		v.on(m, nil, "for i in $(jot 120); do test -S "+v.dir+"/control/"+serveAdminSocket+" && exit 0; sleep 1; done; exit 1")
		v.on(m, nil, "mkdir -m 700 "+v.dir+"/exchange"+v.given(v.dir+"/exchange"))
		file := "exchange/" + node + ".identity"
		v.homelabfs(m, "authority-first-identity --disposable-validation "+kind+"--config "+v.dir+"/config.json --output "+v.dir+"/"+file)
		if m != 0 {
			v.put(0, file, bytes.NewReader(v.on(m, nil, "cat "+v.dir+"/"+file)))
		}
		from += " --" + node + " " + v.dir + "/" + file
	}
	v.homelabfs(0, "authority-first --disposable-validation "+kind+"--from-identities"+from+" --output "+v.dir+"/exchange/source")
}

// installs brings the file to all nodes and installs it.
func (v *labVMs) installs() record.NormalAuthority {
	v.t.Helper()
	raw := v.on(0, nil, "cat "+v.dir+"/exchange/source")
	for m := range v.configs {
		if m != 0 {
			v.put(m, "exchange/source", bytes.NewReader(raw))
		}
		v.homelabfs(m, "authority-install --config "+v.dir+"/config.json --authority "+v.dir+"/exchange/source --cluster "+uuidN(1).String())
	}
	local := filepath.Join(v.t.TempDir(), "source")
	if err := os.WriteFile(local, raw, 0o600); err != nil {
		v.t.Fatal(err)
	}
	a, err := readAuthority(local)
	if err != nil {
		v.t.Fatal(err)
	}
	return a
}
