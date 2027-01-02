//go:build linux

package daemoncli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/testport"
)

// orderedFirst are three daemons with their first start behind them, each with its own
// connection to a real etcd: nothing is injected, and no authority is there.
type orderedFirst struct {
	*serveCluster
	etcd  *etcdMembers
	opts  serveOptions
	dst   string
	files []string
	other int      // this daemon runs in a process of its own; -1 is none
	dirs  []string // the formation directories
	child *exec.Cmd
}

func newOrderedFirst(t *testing.T, edit func(m int, c *Config, o *serveOptions)) *orderedFirst {
	t.Helper()
	x := unstartedFirst(t)
	x.startAll(edit)
	return x
}

func unstartedFirst(t *testing.T) *orderedFirst { return unstartedFirstOf(t, 3) }

func unstartedFirstOf(t *testing.T, n int) *orderedFirst {
	t.Helper()
	testNFSLoopback, testNFSUnreservedPorts = true, true // reserved ports need root
	t.Cleanup(func() { testNFSLoopback, testNFSUnreservedPorts = false, false })
	x := &orderedFirst{serveCluster: newServeClusterOf(t, n), files: make([]string, n), dirs: make([]string, n), etcd: startEtcdMembers(t, 1), opts: defaultServeOptions, other: -1}
	x.published = true // the export's open handles
	x.opts.tick, x.opts.timeout, x.opts.restartPort = 20*time.Millisecond, 4*time.Second, freePort(t)
	x.opts.replicaBoot = func() string { return strings.Repeat("0", 31) + "7" }
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	x.dst = filepath.Join(dir, "source")
	t.Cleanup(x.stop)
	return x
}

func (x *orderedFirst) startAll(edit func(m int, c *Config, o *serveOptions)) {
	t := x.t
	t.Helper()
	for m := range x.configs {
		c, o := &x.configs[m], x.opts
		o.formationDir = freshFormationDir(t)
		withLabRestart(c, "127.0.0.1:"+itoa(testport.Reserve(t)))
		ca, cert, key := x.etcd.pki.client(t)
		etcdKeys(x.etcd.endpoints[0], ca, cert, key)(c)
		c.AllOriginAdmin = true
		edit(m, c, &o)
		writeAllOrigin(t, configName(*c), *c)
		x.dirs[m] = o.formationDir
		if m == x.other {
			x.child = startTakeoverFirstChild(t, *c, o.formationDir)
		} else if m < len(x.admitted()) {
			x.startOne(m, o)
		}
		x.files[m] = filepath.Join(filepath.Dir(x.dst), "node"+itoa(m))
	}
}

func plainFirst(int, *Config, *serveOptions) {}

// ordered puts the flag into a command of authority-first or of authority-first-identity.
func ordered(args []string) []string { return slices.Insert(slices.Clone(args), 2, "--ordered") }

func (x *orderedFirst) fromConfigs() []string {
	var names []string
	for _, c := range x.configs {
		names = append(names, configName(c))
	}
	return firstFrom([]string{"authority-first", "--disposable-validation", "--output", x.dst}, names)
}

func (x *orderedFirst) must(args []string) map[string]any {
	x.t.Helper()
	var out bytes.Buffer
	if err := Run(x.t.Context(), args, &out, io.Discard); err != nil {
		x.t.Fatalf("%s: %v", args[0], err)
	}
	var said map[string]any
	if err := json.Unmarshal(out.Bytes(), &said); err != nil {
		x.t.Fatal(err)
	}
	return said
}

func (x *orderedFirst) refused(args []string, why string) {
	x.t.Helper()
	dst := args[len(args)-1]
	if err := Run(x.t.Context(), args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), why) || present(dst) {
		x.t.Errorf("%v: wanted %q, got %v", args[:3], why, err)
	}
}

func (x *orderedFirst) registers() {
	x.t.Helper()
	cert, key := x.etcd.pki.identity(x.t, "first", false)
	x.must([]string{"authority-register", "--config", configName(x.configs[0]), "--authority", x.dst, "--cluster", uuidN(1).String(), "--etcd-cert", cert, "--etcd-key", key})
}

// form is all that an operator does after the file is built: etcd, the installs, the copies.
func (x *orderedFirst) form() {
	x.t.Helper()
	x.registers()
	installFirst(x.t, x.serveCluster, x.dst)
	carryOrderedRecords(x.t, x.serveCluster, "attestation")
	carryOrderedRecords(x.t, x.serveCluster, "receipt")
	x.await("the ordered formation", x.allReady)
}

// From three fresh daemons to a client's write by the operator's commands alone: identities,
// the file, authority-register, the installs, SERVING.
func TestOrderedFirstToAWrite(t *testing.T) { orderedFirstToAWrite(t, plainFirst) }

// The same for a volume that goes on, with node C's return.
func TestOrderedFirstGoesOn(t *testing.T) {
	orderedFirstToAWrite(t, func(_ int, c *Config, _ *serveOptions) { withLabGoesOn(c) })
}

func orderedFirstToAWrite(t *testing.T, edit func(int, *Config, *serveOptions)) {
	x := newOrderedFirst(t, edit)
	for m, c := range x.configs {
		x.must(ordered(identify(configName(c), x.files[m])))
	}
	said := x.must(ordered(fromIdentities(x.files, x.dst)))
	if said["next"] != orderedNext || said["note"] != identitiesNote {
		t.Fatalf("the output: %v", said)
	}
	x.form()
	a, err := readAuthority(x.dst)
	if err != nil {
		t.Fatal(err)
	}
	for m, serve := range x.serves {
		if st, known := serve.node.Readiness().Status(a.Closure); !known || st.Phase != recovery.Serving {
			t.Errorf("node %d: %+v", m, st)
		}
	}
	checkOrderedFloors(t, x.serveCluster, x.etcd.client(coord.Daemon))
	lab := &labMounts{catchUpCluster: &catchUpCluster{serveCluster: x.serveCluster, auth: a}}
	lab.dial(0)
	lab.dial(2)
	file := lab.create(2, "first")
	if st := lab.write(2, file, "written at C"); st != 0 {
		t.Fatalf("WRITE: %d", st)
	}
	if st, got := lab.read(0, file); st != 0 || got != "written at C" {
		t.Fatalf("READ at A: %d %q", st, got)
	}
}

// On one host the three configs give the same, and the flag has to fit the daemons: without
// it readiness is refused as ever, and a file of one kind is none of the other.
func TestOrderedFirstOnOneHost(t *testing.T) {
	x := newOrderedFirst(t, plainFirst)
	x.refused(x.fromConfigs(), "without readiness")
	x.refused(identify(configName(x.configs[1]), x.files[1]), "without readiness")
	for m, c := range x.configs {
		x.must(ordered(identify(configName(c), x.files[m])))
	}
	x.refused(fromIdentities(x.files, x.dst), "unsupported format 2")
	x.must(ordered(x.fromConfigs()))
	x.form()
	x.refused(ordered(identify(configName(x.configs[0]), x.files[0]+".late")), "existing authority")
}

// What authority-first refuses for safety is refused with the flag too.
func TestOrderedFirstRefuses(t *testing.T) {
	x := newOrderedFirst(t, plainFirst)
	both := func(why string) {
		t.Helper()
		x.refused(ordered(x.fromConfigs()), why)
		x.refused(ordered(identify(configName(x.configs[1]), x.files[1])), why)
	}
	c := x.configs[1]
	with := func(why string, change func(*Config)) {
		t.Helper()
		other := c
		change(&other)
		writeAllOrigin(t, configName(c), other)
		both(why)
		writeAllOrigin(t, configName(c), c)
	}
	with("begins no ordered formation", func(c *Config) { c.AllOriginReadiness, c.AllOriginNFSLab = false, false; noLab(c) })
	with("all_origin_etcd keys", func(c *Config) {
		c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = nil, "", "", ""
	})
	with("names a different node", func(c *Config) { c.ControlDir = x.configs[0].ControlDir })

	put := func(dir, name string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		name = filepath.Join(dir, name)
		if err := os.WriteFile(name, []byte("earlier"), 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	journal := filepath.Join(c.ControlDir, "normal-journal")
	for _, dir := range []string{journal, filepath.Join(journal, tornwitness.BirthTree)} {
		name := put(dir, "prior")
		both("birth")
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	data := put(c.VolumeDir, "file")
	both("populated local volume")
	if err := os.Remove(data); err != nil {
		t.Fatal(err)
	}
	x.stopOne(1)
	both("no such file")
}

// noLab takes the export's keys away: a plain replica may take part too.
func noLab(c *Config) {
	c.AllOriginClientIO, c.AllOriginNFSLab, c.AllOriginNFSLabMount, c.AllOriginNFSLabRestart = false, false, false, false
	c.AllOriginNFSLabListen, c.AllOriginNFSLabClient = "", ""
}

// A daemon that started without the ordered port would never serve, and once its launch is in
// etcd the cluster ID is spent. Its keys say nothing of it, so the record of the launch must.
// A second launch is refused as ever.
func TestOrderedFirstNeedsTheOrderedStart(t *testing.T) {
	x := newOrderedFirst(t, func(m int, c *Config, o *serveOptions) {
		noLab(c)
		if m == 1 {
			o.formationDir, o.restartPort = "", 0
		}
	})
	x.refused(ordered(x.fromConfigs()), "not started with --ordered-restart-port")
	x.refused(ordered(identify(configName(x.configs[1]), x.files[1])), "not started with --ordered-restart-port")
	x.must(ordered(identify(configName(x.configs[0]), x.files[0]))) // a plain replica that did
	x.stopOne(0)
	x.startOne(0, x.opts)
	x.refused(ordered(identify(configName(x.configs[0]), x.files[0]+".again")), "exactly one launch")
	x.refused(ordered(x.fromConfigs()), "exactly one launch")
}

// --ordered takes the keys by the daemon's own rule: those of one with all_origin_takeover, which forms without the ordered
// port, and none that this daemon would refuse at its start.
func TestOrderedFirstFollowsTheDaemonsRule(t *testing.T) {
	c, err := loadTakeover(t, func(c *Config) { c.AllOriginCluster, c.AllOriginPort = "/cluster", 1 })
	if err != nil {
		t.Fatal(err)
	}
	for _, holder := range []string{"", "tool"} { // also with a snapshot barrier (cb5)
		c := c
		c.AllOriginSnapshotHolder = holder
		if err := checkFirstMode(c, true); err != nil {
			t.Fatal(err)
		}
		o := serveOptions{formationDir: freshFormationDir(t)}
		if err := o.checkStart(c); err != nil {
			t.Fatalf("the start with the holder %q: %v", holder, err)
		}
	}
	for name, set := range map[string]func(*Config){
		"transition": func(c *Config) { c.AllOriginTransition = true },
		"loss":       func(c *Config) { c.AllOriginAcceptLoss = true },
		"emergency":  func(c *Config) { c.AllOriginEmergency = true },
		"no promise": func(c *Config) { c.AllOriginPromises = false },
	} {
		c := c
		set(&c)
		o := serveOptions{formationDir: freshFormationDir(t)}
		if err := checkFirstMode(c, true); err == nil || !strings.Contains(err.Error(), "begins no ordered formation") || o.checkStart(c) == nil {
			t.Errorf("%s: %v, and the start: %v", name, err, o.checkStart(c))
		}
	}
}
