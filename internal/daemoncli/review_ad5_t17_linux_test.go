//go:build linux

package daemoncli

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the independent review of ad5, slice T17 (docs/reviews/REVIEW-ad5-t18.md, part T17). A test
// that names a finding holds what the code does today; its cure turns the test round.

// The documented order with the real commands, real daemons and a real etcd: authority-first,
// authority-register (from A and once more from C), three times authority-install.
func TestReviewAd5T17DocumentedOrder(t *testing.T) {
	e := startEtcdMembers(t, 1)
	ca, cert, key := e.pki.client(t)
	mine, mineKey := e.pki.identity(t, "first", false)
	opts := retentionServeOptions
	opts.grants, opts.etcdTimeout = nil, 5*time.Second // the daemon's own client
	s := newServeCluster(t)
	args := []string{"authority-first", "--disposable-validation"}
	for i, role := range []string{"--a", "--b", "--c"} {
		c := &s.configs[i]
		withRetention(c)
		c.AllOriginClientIO = true
		etcdKeys(e.endpoints[0], ca, cert, key)(c)
		writeAllOrigin(t, configName(*c), *c)
		args = append(args, role, configName(*c))
	}
	dst := t.TempDir() + "/source"
	if err := os.Chmod(strings.TrimSuffix(dst, "/source"), 0o700); err != nil {
		t.Fatal(err)
	}
	s.start(opts)
	if err := Run(t.Context(), append(args, "--output", dst), io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, node := range []int{0, 2} {
		cmd := []string{"authority-register", "--config", configName(s.configs[node]), "--authority", dst, "--cluster", uuidN(1).String(), "--etcd-cert", mine, "--etcd-key", mineKey}
		if err := Run(t.Context(), cmd, io.Discard, io.Discard); err != nil {
			t.Fatalf("node %d: %v", node, err)
		}
	}
	for _, c := range s.configs {
		if err := Run(t.Context(), install(configName(c), dst), io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	s.await("three daemons ready", s.allReady)
	s.await("A may write", func() bool { return s.serves[0].node.Replication().FirstWriteWait() == nil })
	checkOrderedFloors(t, s, e.client(coord.Daemon))
}

// Finding 2, cured. This node promised a takeover (C1), or saw a grant of a later epoch, and etcd was set
// up anew. Its control root says so; a stored successor comes only later (I3).
func TestReviewAd5T17APromiseOnThisDisk(t *testing.T) {
	r := newRegistrar(t, closedEndpoint(t), newEtcdPKI(t))
	c, v := r.s.configs[0], r.a.Volumes[0]
	root, err := vfs.NewOS(t.Context(), c.ControlDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	store, err := promise.Open(t.Context(), root, promise.Config{Cluster: r.a.Cluster, Generation: r.a.RecoveryGeneration})
	if err != nil {
		t.Fatal(err)
	}
	l := promise.Lineage{Cluster: r.a.Cluster, Generation: r.a.RecoveryGeneration, Volume: v.Volume}
	if _, err := store.Startup(t.Context(), l, nil, noGrants{}); err != nil {
		t.Fatal(err)
	}
	h, err := record.NormalAuthorityHash(r.a)
	if err != nil {
		t.Fatal(err)
	}
	p := record.TransitionPromise{Transition: uuidN(60), PredecessorAuthority: h, RegistryRevision: 1, Epoch: 2, Term: 2, Exclusions: []record.NormalRef{{
		Stream:   record.OriginStream{Cluster: r.a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: r.a.Admitted[0], Journal: uuidN(6)},
		Sequence: 1, Creator: record.Launch{Node: r.a.Admitted[0], Incarnation: uuidN(30)}, Kind: record.NormalCloseKind, SHA256: record.Hash{2}}}}
	if got, err := store.Promise(t.Context(), r.a, p, nil); err != nil || got.Outcome != promise.Accepted {
		t.Fatalf("%+v, %v", got, err)
	}
	if store.Shut(r.a) == nil {
		t.Fatal("the promise does not close the first authority")
	}
	if _, _, err := firstInEtcd(t.Context(), c, registerArgs{source: writeSource(t, r.a, nil), cluster: fsapi.UUID(r.a.Cluster)}); err == nil || !strings.Contains(err.Error(), "this node's promises close it") {
		t.Fatal(err)
	}
}

// Finding 5, cured. An authority of another recovery generation than the node's: every install refuses it,
// and etcd would name it for good.
func TestReviewAd5T17AnotherGeneration(t *testing.T) {
	r := newRegistrar(t, closedEndpoint(t), newEtcdPKI(t))
	r.a.RecoveryGeneration = uuidN(90)
	if _, _, err := firstInEtcd(t.Context(), r.s.configs[0], registerArgs{source: writeSource(t, r.a, nil), cluster: fsapi.UUID(r.a.Cluster)}); err == nil || !strings.Contains(err.Error(), "all_origin_promise_generation") {
		t.Fatal(err)
	}
}

// Finding 4. With the three installs before the registration no floor gets the grant while the
// daemons run, and the ordered formation itself never ends: not only the later restart of C.
func TestReviewAd5T17RegisteredAfterTheInstalls(t *testing.T) {
	s := newServeCluster(t)
	m, err := coord.NewMemory(uuidN(1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.stop)
	o := defaultServeOptions
	o.tick, o.timeout, o.restartPort = 20*time.Millisecond, 4*time.Second, freePort(t)
	o.replicaBoot = func() string { return strings.Repeat("0", 31) + "7" }
	var launches [3]record.Launch
	for i, c := range s.configs {
		restartKeys(&c)
		c.AllOriginPromises, c.AllOriginPromiseGeneration = true, uuidN(11).String()
		s.configs[i] = c
		writeAllOrigin(t, configName(c), c)
		d := orderedConnection(t, m, coord.Daemon)
		o.grants, o.activations, o.formationDir = d, d, freshFormationDir(t)
		s.startOne(i, o)
		id := s.serves[i].node.Identity()
		launches[i] = record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	}
	a := firstOver(t, s, launches)
	source := writeSource(t, a, nil)
	for _, c := range s.configs {
		if err := Run(t.Context(), install(configName(c), source), io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	s.await("installed on all", func() bool {
		for _, srv := range s.serves {
			if !srv.node.Replication().Installed() {
				return false
			}
		}
		return true
	})
	p, first, err := firstInEtcd(t.Context(), s.configs[0], registerArgs{source: source, cluster: fsapi.UUID(a.Cluster)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := coord.RegisterFirst(t.Context(), orderedConnection(t, m, coord.Operator), orderedConnection(t, m, coord.Controller), p, first); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second) // 150 ticks
	l := promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: uuidN(7)}
	for i, srv := range s.serves {
		f, err := srv.node.Promises().Floor(l)
		if err != nil || f.Counter != nil {
			t.Fatalf("member %d has the grant: %+v, %v", i, f.Counter, err)
		}
		if files, err := os.ReadDir(srv.opts.formationDir); err != nil || len(files) != 0 {
			t.Fatalf("cured: member %d attests: %v, %v", i, files, err)
		}
		if st, known := srv.node.Readiness().Status(a.Closure); known && st.Phase == recovery.Serving {
			t.Fatalf("member %d serves", i)
		}
	}
	// The next start of a node takes the grant, and the raised floor does not close the authority.
	s.stopOne(2)
	d := orderedConnection(t, m, coord.Daemon)
	o.grants, o.activations, o.formationDir = d, d, ""
	s.startOne(2, o)
	s.await("C installed again", s.serves[2].node.Replication().Installed)
	if f, err := s.serves[2].node.Promises().Floor(l); err != nil || f.Counter == nil || f.Counter.Epoch != 1 || f.Counter.Term != 1 {
		t.Fatalf("the floor of C: %+v, %v", f.Counter, err)
	}
}

// No error prints a secret: the key given as authority or as certificate, and both swapped.
func TestReviewAd5T17SecretsInErrors(t *testing.T) {
	r := newRegistrar(t, closedEndpoint(t), newEtcdPKI(t))
	raw, err := os.ReadFile(r.key)
	if err != nil {
		t.Fatal(err)
	}
	secret := strings.Split(string(raw), "\n")[1]
	good := writeSource(t, r.a, nil)
	for _, x := range [][3]string{{r.key, r.cert, r.key}, {good, r.key, r.key}, {good, r.key, r.cert}, {good, r.cert, r.cert}, {good, r.cert, r.s.configs[0].AllOriginEtcdKey}} {
		var out bytes.Buffer
		err := Run(t.Context(), []string{"authority-register", "--config", configName(r.s.configs[0]), "--authority", x[0], "--cluster", uuidN(1).String(), "--etcd-cert", x[1], "--etcd-key", x[2]}, &out, &out)
		if err == nil || strings.Contains(err.Error()+out.String(), secret) || strings.Contains(err.Error()+out.String(), secret[8:24]) {
			t.Fatalf("%v %s", err, out.String())
		}
		t.Log(err)
	}
}

// Finding 4, the tools. authority-first still wants client I/O and refuses readiness, which an
// ordered formation needs. Cured: the file for one comes with --ordered, and only for it.
func TestReviewAd5T17NoToolForTheOrderedFile(t *testing.T) {
	c := Config{AllOriginClientIO: true, AllOriginPort: 1, AllOriginCluster: "/cluster"}
	if checkFirstMode(c, false) != nil || checkFirstMode(c, true) == nil {
		t.Fatal("a daemon without readiness")
	}
	c = Config{AllOriginReadiness: true, AllOriginPromises: true, AllOriginEtcdEndpoints: []string{"https://127.0.0.1:1"}, AllOriginPort: 1, AllOriginCluster: "/cluster"}
	if err := checkFirstMode(c, true); err != nil || checkFirstMode(c, false) == nil {
		t.Fatalf("a daemon of an ordered formation: %v", err)
	}
	c.Trim = true
	if checkFirstMode(c, true) == nil {
		t.Fatal("trim")
	}
}
