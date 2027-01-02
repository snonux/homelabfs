//go:build linux

package daemoncli

// The first formation of three daemons with all_origin_takeover, by the commands of the operator alone, with a real etcd
// that has its access control on from the start (ad5, before T10).

import (
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// takeoverFirst are three such daemons, started for the first time with a formation directory and without the ordered port.
type takeoverFirst struct {
	*orderedFirst
	ctl *coord.Client // with the rights of a controller
}

func newTakeoverFirst(t *testing.T, edit func(m int, c *Config, o *serveOptions)) *takeoverFirst {
	t.Helper()
	return newTakeoverFirstBut(t, -1, edit)
}

// newTakeoverFirstBut starts daemon other in a process of its own, which a test can kill.
func newTakeoverFirstBut(t *testing.T, other int, edit func(m int, c *Config, o *serveOptions)) *takeoverFirst {
	t.Helper()
	x := &takeoverFirst{orderedFirst: unstartedFirstOf(t, labNodes)}
	x.other = other
	x.etcd.withRoles(t)
	x.startAll(func(m int, c *Config, o *serveOptions) {
		noLab(c)
		takeoverKeys(t, x.etcd.pki, x.etcd.endpoints...)(c)
		c.AllOriginEtcdCert, c.AllOriginEtcdKey = x.etcd.pki.identity(t, "daemon", false)
		c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = x.etcd.pki.identity(t, "controller", false)
		c.AllOriginEtcdGate = true
		dir := o.formationDir
		*o = anyTakeover()
		o.formationDir = dir
		edit(m, c, o)
	})
	x.ctl = (&proof{e: x.etcd, catchUpCluster: &catchUpCluster{serveCluster: x.serveCluster}}).attemptsAt("controller", x.etcd.endpoints[0])
	return x
}

func (x *takeoverFirst) build() {
	x.t.Helper()
	for m, c := range x.admitted() {
		x.must(ordered(identify(configName(c), x.files[m])))
	}
	x.must(x.spare(ordered(fromIdentities(x.files[:len(x.admitted())], x.dst))))
}

func (x *takeoverFirst) registers() {
	x.t.Helper()
	cert, key := x.etcd.pki.identity(x.t, "root", false) // the operator
	x.must(x.spare([]string{"authority-register", "--config", configName(x.configs[0]), "--authority", x.dst, "--cluster", uuidN(1).String(), "--etcd-cert", cert, "--etcd-key", key}))
}

// spare names the node that is apart, if there is one.
func (x *takeoverFirst) spare(args []string) []string {
	if n := len(x.admitted()); n < len(x.configs) {
		args = append(args, "--spare", x.configs[n].NodeID)
	}
	return args
}

// says is what the status of daemon m tells of the formation.
func (x *takeoverFirst) says(m int) admin.OrderedFormation {
	x.t.Helper()
	r, err := admin.Call(x.t.Context(), filepath.Join(x.configs[m].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "status"})
	if err != nil || r.Status == nil || r.Status.Formation == nil {
		x.t.Fatalf("daemon %d: %+v, %v", m, r, err)
	}
	return *r.Status.Formation
}

func (x *takeoverFirst) saysAll(why string, nodes ...int) {
	x.t.Helper()
	for _, m := range nodes {
		x.await("daemon "+itoa(m)+" to say "+why, func() bool { f := x.says(m); return !f.Formed && strings.Contains(f.Waits, why) })
	}
}

func (x *takeoverFirst) auth() record.NormalAuthority {
	x.t.Helper()
	a, err := readAuthority(x.dst)
	if err != nil {
		x.t.Fatal(err)
	}
	return a
}

// serving are the daemons that tell SERVING.
func (x *takeoverFirst) serving() (nodes []int) {
	x.t.Helper()
	for m, s := range x.serves[:len(x.admitted())] {
		if st, known := s.node.Readiness().Status(x.auth().Closure); known && st.Phase == recovery.Serving || x.says(m).Formed {
			nodes = append(nodes, m)
		}
	}
	return nodes
}

// The way of an operator, from three fresh daemons to a takeover: identities, the file, etcd, the installs, SERVING, writes of
// clients at B and C, the loss of A, and takeover-start at C, which ends behind D5 as C1 is not built. The wrong order,
// authority-install before authority-register, costs nothing.
func TestThreeTakeoverDaemonsFormAndLoseA(t *testing.T) {
	x := newTakeoverFirst(t, func(int, *Config, *serveOptions) {})
	x.saysAll("no authority is installed", 0, 1, 2)
	x.build()
	for _, c := range x.configs {
		if err := Run(t.Context(), install(configName(c), x.dst), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "Run authority-register first") || present(c.AllOriginAuthority) {
			t.Fatalf("installed before etcd knows it: %v", err)
		}
	}
	x.registers()
	installFirst(t, x.serveCluster, x.dst)
	x.saysAll(".attestation.json", 0, 1, 2)
	carryOrderedRecords(t, x.serveCluster, "attestation")
	x.saysAll(".receipt.json", 0, 1, 2)
	carryOrderedRecords(t, x.serveCluster, "receipt")
	x.await("the ordered formation", func() bool { return x.allReady() && len(x.serving()) == 3 })
	checkOrderedFloors(t, x.serveCluster, x.ctl)

	l := &commandLab{&planLab{catchUpCluster: &catchUpCluster{serveCluster: x.serveCluster, auth: x.auth()}, e: x.etcd}}
	hash, err := record.NormalAuthorityHash(l.auth)
	if err != nil {
		t.Fatal(err)
	}
	l.hash = hash
	for m := range x.serves {
		x.await("the etcd gate", func() bool { return x.serves[m].etcdGate.keeper.Status().State == etcdgate.Open })
	}
	x.await("the first write", func() bool { return x.serves[0].node.Replication().FirstWriteWait() == nil })
	l.writesUntil(1, 0)
	for _, m := range []int{1, 2} {
		l.copyCheckpoint(m)
	}
	l.writes(2)
	l.becomes("no block", 2)
	l.stopOne(0)
	attempt := l.begins(2)
	c := l.comesTo(2, "the end behind D5", func(c *admin.TakeoverController) bool { return c.Over && !c.Runs })
	if c.State != throughD5 || c.Attempt != attempt || len(c.Stopped) != 2 || l.reserved(2) != attempt {
		t.Fatalf("%+v", c)
	}
}

// One of the three was started without the formation directory: no file is built for it, neither from the configs nor by its
// identity, as its launch could never serve. The other two are taken.
func TestTakeoverFirstNeedsTheDirectory(t *testing.T) {
	x := newTakeoverFirst(t, func(m int, _ *Config, o *serveOptions) {
		if m == 1 {
			o.formationDir = ""
		}
	})
	x.refused(ordered(x.fromConfigs()), "--ordered-formation-dir")
	x.refused(ordered(identify(configName(x.configs[1]), x.files[1])), "--ordered-formation-dir")
	x.must(ordered(identify(configName(x.configs[0]), x.files[0])))
}

// The three have to have the same all_origin_nameless_end, and the authority says what they have.
func TestTakeoverFirstSaysTheNamelessEnd(t *testing.T) {
	for _, on := range []int{1, 3} {
		x := newTakeoverFirst(t, func(m int, c *Config, _ *serveOptions) { c.AllOriginNamelessEnd = m < on })
		if on == 1 {
			x.refused(ordered(x.fromConfigs()), "all_origin_nameless_end each on every node or on none")
			continue
		}
		x.build()
		if x.auth().ManifestSHA256 != record.SettingsManifest(true) {
			t.Fatal("the authority does not say it")
		}
	}
}

// The same with all_origin_transactions, which each node's own identity file says. The three form, decide a transaction, and lose A.
func TestThreeTakeoverDaemonsWithTransactionsForm(t *testing.T) {
	for _, k := range []struct {
		on       int
		nameless bool // all_origin_nameless_end too
	}{{on: 1}, {on: 3}, {on: 3, nameless: true}} {
		on := k.on
		x := newTakeoverFirst(t, func(m int, c *Config, _ *serveOptions) {
			if m < on {
				withTransactionsInstead(m, c)
			}
			c.AllOriginNamelessEnd = k.nameless
		})
		if on == 1 {
			for m, c := range x.configs {
				x.must(ordered(identify(configName(c), x.files[m])))
			}
			x.refused(ordered(fromIdentities(x.files, x.dst)), "on every node or on none")
			continue
		}
		x.saysAll("no authority is installed", 0, 1, 2)
		x.build()
		if x.auth().ManifestSHA256 != map[bool]record.Hash{false: record.RunsManifest(), true: record.RunsNamelessManifest()}[k.nameless] {
			t.Fatal("the authority does not say it")
		}
		x.registers()
		installFirst(t, x.serveCluster, x.dst)
		x.saysAll(".attestation.json", 0, 1, 2)
		carryOrderedRecords(t, x.serveCluster, "attestation")
		x.saysAll(".receipt.json", 0, 1, 2)
		carryOrderedRecords(t, x.serveCluster, "receipt")
		x.await("the ordered formation", func() bool { return x.allReady() && len(x.serving()) == 3 })
		for m := range x.serves {
			x.await("the etcd gate", func() bool { return x.serves[m].etcdGate.keeper.Status().State == etcdgate.Open })
		}
		x.await("the first write", func() bool { return x.serves[0].node.Replication().FirstWriteWait() == nil })
		txn := &txnCluster{catchUpCluster: &catchUpCluster{serveCluster: x.serveCluster, auth: x.auth()}, session: txnSession}
		txn.register()
		txn.file(1, "one", "1")
		if out := txn.rename("one", "two"); out.State != fsapi.Committed {
			t.Fatalf("%+v", out)
		}
		txn.shows(2, "two", "1")
	}
}

// promises lets daemon m promise the end of the authority, as C1 does.
func (x *takeoverFirst) promises(m int) {
	x.t.Helper()
	a := x.auth()
	v := a.Volumes[0]
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		x.t.Fatal(err)
	}
	p := record.TransitionPromise{Transition: uuidN(90), PredecessorAuthority: hash, RegistryRevision: a.RegistryRevision, Epoch: v.Epoch + 1, Term: 9, Exclusions: []record.NormalRef{{
		Stream:   record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: a.Admitted[0], Journal: uuidN(6)},
		Sequence: 1, Creator: record.Launch{Node: a.Admitted[0], Incarnation: uuidN(30)}, Kind: record.NormalCloseKind, SHA256: record.Hash{2}}}}
	if r, err := x.serves[m].node.Promises().Promise(x.t.Context(), a, p, noGrants{}); err != nil || r.Outcome != promise.Accepted {
		x.t.Fatal(r, err)
	}
}

// reserves is a takeover that another controller has begun in etcd.
func (x *takeoverFirst) reserves() {
	x.t.Helper()
	ctx := x.t.Context()
	policy, err := x.ctl.GetPolicy(ctx)
	if err != nil {
		x.t.Fatal(err)
	}
	active, err := x.ctl.GetActivation(ctx, uuidN(7))
	if err != nil {
		x.t.Fatal(err)
	}
	if _, err := x.ctl.Reserve(ctx, coord.ReserveRequest{Attempt: uuidN(40), Controller: coord.Launch{Node: uuidN(93), Incarnation: uuidN(94)}, Trigger: coord.TriggerSequencer,
		Predecessors: []string{active.Activation.Authority}, PolicyRevision: policy.Revision, Members: []coord.MemberRevision{{Volume: uuidN(7), Revision: active.Revision}}}); err != nil {
		x.t.Fatal(err)
	}
}

// A promise at one node, or a reservation in etcd, at each point of the formation where it stands still: nobody tells that it
// serves, also once all the records are there. The status says why.
func TestTakeoverFirstBehindAnotherAttempt(t *testing.T) {
	steps := []string{"registered", "installed", "attested"}
	for _, step := range steps {
		for _, what := range []string{"a promise at A", "a promise at C", "a reservation"} {
			if step == "registered" && what != "a reservation" {
				continue // a node without the authority has no floor to promise from
			}
			t.Run(step+", "+what, func(t *testing.T) { behindAnotherAttempt(t, steps[:slices.Index(steps, step)+1], what) })
		}
	}
}

func behindAnotherAttempt(t *testing.T, steps []string, what string) {
	x := newTakeoverFirst(t, func(int, *Config, *serveOptions) {})
	x.build()
	for _, step := range steps {
		switch step {
		case "registered":
			x.registers()
		case "installed":
			installFirst(t, x.serveCluster, x.dst)
			x.saysAll(".attestation.json", 0, 1, 2)
		case "attested":
			carryOrderedRecords(t, x.serveCluster, "attestation")
			x.saysAll(".receipt.json", 0, 1, 2)
		}
	}
	reason, at := "this node promised to end it", []int{0}
	switch what {
	case "a promise at A":
		x.promises(0)
	case "a promise at C":
		x.promises(2)
		at = []int{2}
	default:
		x.reserves()
		reason, at = "has reserved the volume", []int{0, 1, 2}
	}
	switch {
	case len(steps) == 1:
		installFirst(t, x.serveCluster, x.dst)
	case len(steps) == 3:
		carryOrderedRecords(t, x.serveCluster, "receipt")
	}
	x.saysAll(reason, at...)
	time.Sleep(50 * x.serves[0].opts.tick)
	if nodes := x.serving(); len(nodes) != 0 {
		t.Fatalf("daemons %v tell SERVING", nodes)
	}
}

// Only the formation directory is lifted for a daemon with all_origin_takeover: the ordered port, which lets A replace a launch
// of C beside the steps of a takeover, stays refused, with --restart and without it. So does a restart that forms.
func TestTakeoverFirstWithoutTheOrderedPort(t *testing.T) {
	c, err := loadTakeover(t, func(c *Config) { c.AllOriginCluster, c.AllOriginPort = "/cluster", 1 })
	if err != nil {
		t.Fatal(err)
	}
	dir := freshFormationDir(t)
	if err := (&serveOptions{formationDir: dir}).checkStart(c); err != nil {
		t.Fatal(err)
	}
	for name, o := range map[string]serveOptions{
		"port":              {restartPort: 2},
		"port, directory":   {restartPort: 2, formationDir: dir},
		"restart":           {restartPort: 2, restart: true},
		"restart directory": {restart: true, formationDir: dir},
		"version gate":      {formationDir: dir, versionGate: true},
	} {
		if err := o.checkStart(c); err == nil {
			t.Errorf("%s is taken", name)
		}
	}
}

// authority-install beside an ordered launch installs only what etcd names now.
func TestInstallAsksEtcdFirst(t *testing.T) {
	x := newTakeoverFirst(t, func(int, *Config, *serveOptions) {})
	x.build()
	refused := func(why, src string) {
		t.Helper()
		c := x.configs[1]
		if err := Run(t.Context(), install(configName(c), src), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), why) || present(c.AllOriginAuthority) {
			t.Fatalf("wanted %q, got %v", why, err)
		}
	}
	refused("Run authority-register first", x.dst)
	x.registers()
	other := x.auth()
	other.FenceLineage = []record.Hash{{9}}
	refused("etcd names authority", writeSource(t, other, nil))
	x.etcd.stop(0)
	refused("etcd did not say", x.dst)
}
