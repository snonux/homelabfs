package daemoncli

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// w1KeyNames are the task 155 configuration keys.
var w1KeyNames = []string{"all_origin_readiness", "all_origin_promises", "all_origin_promise_generation", "all_origin_etcd_endpoints",
	"all_origin_etcd_ca", "all_origin_etcd_cert", "all_origin_etcd_key", "all_origin_admin", "all_origin_transition"}

// configName is the configuration file newServeCluster writes for c.
func configName(c Config) string { return filepath.Join(filepath.Dir(c.ControlDir), "config.json") }

// startSolo starts daemon m of s alone, with set applied to its
// configuration, through loadConfig and startReplicationServe, without the
// accept and dial loops. The cleanup closes it as run does.
func startSolo(t *testing.T, s *serveCluster, m int, opts serveOptions, set func(*Config)) *replicationServe {
	t.Helper()
	c := s.configs[m]
	set(&c)
	writeAllOrigin(t, configName(c), c)
	s.configs[m] = c
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		t.Fatal(err)
	}
	serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
	if err != nil {
		t.Fatal(err)
	}
	s.serves[m] = serve
	t.Cleanup(func() { closeSolo(t, serve) })
	return serve
}

func closeSolo(t *testing.T, s *replicationServe) {
	t.Helper()
	if s.node == nil {
		return
	}
	var err error
	if s.admin != nil {
		err = s.admin.close()
	}
	if err = s.closeJournal(errors.Join(err, s.node.Close())); err != nil {
		t.Error(err)
	}
	s.node = nil
}

// soloAuthority installs, through daemon m's installer file, an authority
// naming daemon m as A and the other two registry nodes (not running) as B
// and C.
func soloAuthority(t *testing.T, s *serveCluster, m int) {
	t.Helper()
	id := s.serves[m].node.Identity()
	launches := []record.Launch{{Node: id.Node, Incarnation: id.Incarnation}}
	for o, c := range s.configs {
		if o != m {
			node, err := fsapi.ParseUUID(c.NodeID)
			if err != nil {
				t.Fatal(err)
			}
			launches = append(launches, record.Launch{Node: node, Incarnation: uuidN(byte(40 + o))})
		}
	}
	ids := sortedIDs(launches[0].Node, launches[1].Node, launches[2].Node)
	auth := record.NormalAuthority{Cluster: uuidN(1), Registry: uuidN(10), RegistryRevision: 1, RecoveryGeneration: uuidN(11), Closure: uuidN(12), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: uuidN(7), Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Replicas: ids}},
		Sequencer: launches[0], OwnerPartner: launches[1], FenceLineage: []record.Hash{{1}}}
	if err := normalnode.InstallAuthorityFile(s.configs[m].AllOriginAuthority, auth); err != nil {
		t.Fatal(err)
	}
}

func listing(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel, _ := filepath.Rel(dir, p); rel != "." {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// settledGoroutines waits up to 5 s for the goroutine count to reach want
// and returns the last count.
func settledGoroutines(want int) int {
	n := runtime.NumGoroutine()
	for deadline := time.Now().Add(5 * time.Second); n != want && time.Now().Before(deadline); n = runtime.NumGoroutine() {
		time.Sleep(10 * time.Millisecond)
	}
	return n
}

// Default-path proof (task 155): with every W1 key absent the serve
// configuration file names none of them, the wiring handed to Start is what
// replication-serve built before (Enabled, the authority file, the roles
// and a zero carrier option, every W1 option nil), and a started serve
// path builds no readiness gate, promise store, grant client or admin
// socket. Its control directory holds exactly main's entries, the
// formation steps refuse and write nothing, and the goroutine count while
// started and after close equals main's (the same body measured on main
// 17cac4b: +2 while started, back to the start after close).
func TestW1KeysAbsentChangeNothing(t *testing.T) {
	s := newServeCluster(t)
	raw, err := os.ReadFile(configName(s.configs[0]))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range w1KeyNames {
		if strings.Contains(string(raw), key) {
			t.Fatalf("default serve configuration names %s: %s", key, raw)
		}
	}
	loaded, err := loadConfig(t.Context(), configName(s.configs[0]))
	if err != nil {
		t.Fatal(err)
	}
	roles := &normalnode.RoleConfig{}
	want := normalnode.ReplicationConfig{Enabled: true, AuthorityFile: loaded.AllOriginAuthority, Roles: roles, Carrier: &normalnode.CarrierOptions{}}
	if got := serveReplication(loaded, roles, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("serve wiring without W1 keys: %+v, want %+v", got, want)
	}

	before := runtime.NumGoroutine()
	serve := startSolo(t, s, 0, defaultServeOptions, func(*Config) {})
	started := settledGoroutines(before + 2)
	if serve.admin != nil || serve.grants != nil || serve.node.Readiness() != nil || serve.node.Promises() != nil {
		t.Fatalf("W1 state built without its keys: admin %v grants %v readiness %v promises %v", serve.admin, serve.grants, serve.node.Readiness(), serve.node.Promises())
	}
	soloAuthority(t, s, 0)
	if installed, err := serve.node.InstallAuthority(); !installed || err != nil {
		t.Fatalf("install without the promise floor: %v %v", installed, err)
	}
	if _, err := serve.node.FormationAttest(t.Context()); err == nil || !strings.Contains(err.Error(), "readiness gating is off") {
		t.Fatalf("formation without readiness: %v", err)
	}
	id := serve.node.Identity().Incarnation.String()
	wantListing := []string{"authority", "cluster.json", "incarnations", "incarnations/" + id + ".json", "node.json", "normal-journal"}
	got := listing(t, s.configs[0].ControlDir)
	got = slices.DeleteFunc(got, func(p string) bool { return strings.HasPrefix(p, "normal-journal/") }) // journal streams, as on main
	if !slices.Equal(got, wantListing) {
		t.Fatalf("control directory %v, want %v", got, wantListing)
	}
	closeSolo(t, serve)
	if after := settledGoroutines(before); started != before+2 || after != before {
		t.Fatalf("goroutines %d -> %d -> %d, want %d -> %d -> %d", before, started, after, before, before+2, before)
	}
}

// Every W1 key needs all_origin, and the keys refuse inconsistent sets.
func TestW1KeysNegatives(t *testing.T) {
	gen := uuidN(11).String()
	for name, set := range map[string]func(*Config){
		"readiness without all_origin": func(c *Config) { c.AllOrigin, c.AllOriginAuthority, c.AllOriginReadiness = false, "", true },
		"admin without all_origin":     func(c *Config) { c.AllOrigin, c.AllOriginAuthority, c.AllOriginAdmin = false, "", true },
		"promises without all_origin": func(c *Config) {
			c.AllOrigin, c.AllOriginAuthority, c.AllOriginPromises, c.AllOriginPromiseGeneration = false, "", true, gen
		},
		"generation without all_origin": func(c *Config) { c.AllOrigin, c.AllOriginAuthority, c.AllOriginPromiseGeneration = false, "", gen },
		"etcd ca without all_origin":    func(c *Config) { c.AllOrigin, c.AllOriginAuthority, c.AllOriginEtcdCA = false, "", "/ca" },
		"transition without admin":      func(c *Config) { c.AllOriginReadiness, c.AllOriginTransition = true, true },
		"transition without readiness":  func(c *Config) { c.AllOriginAdmin, c.AllOriginTransition = true, true },
		"promises without generation":   func(c *Config) { c.AllOriginPromises = true },
		"promises with a bad generation": func(c *Config) {
			c.AllOriginPromises, c.AllOriginPromiseGeneration = true, "not-a-uuid"
		},
		"promises with a zero generation": func(c *Config) {
			c.AllOriginPromises, c.AllOriginPromiseGeneration = true, fsapi.UUID{}.String()
		},
		"generation without promises": func(c *Config) { c.AllOriginPromiseGeneration = gen },
		"etcd without promises": func(c *Config) {
			c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = []string{"https://127.0.0.1:2379"}, "/ca", "/cert", "/key"
		},
		"etcd without a key file": func(c *Config) {
			c.AllOriginPromises, c.AllOriginPromiseGeneration = true, gen
			c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert = []string{"https://127.0.0.1:2379"}, "/ca", "/cert"
		},
		"etcd files without endpoints": func(c *Config) {
			c.AllOriginPromises, c.AllOriginPromiseGeneration = true, gen
			c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = "/ca", "/cert", "/key"
		},
		"seventeen etcd endpoints": func(c *Config) {
			c.AllOriginPromises, c.AllOriginPromiseGeneration = true, gen
			c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = slices.Repeat([]string{"https://127.0.0.1:2379"}, 17), "/ca", "/cert", "/key"
		},
		"relative etcd ca": func(c *Config) {
			c.AllOriginPromises, c.AllOriginPromiseGeneration = true, gen
			c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = []string{"https://127.0.0.1:2379"}, "ca", "/cert", "/key"
		},
		"etcd key in the volume": func(c *Config) {
			c.AllOriginPromises, c.AllOriginPromiseGeneration = true, gen
			c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = []string{"https://127.0.0.1:2379"}, "/ca", "/cert", filepath.Join(c.VolumeDir, "key")
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, file := fixtureConfig(t)
			c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
			set(&c)
			writeAllOrigin(t, file, c)
			if _, err := loadConfig(t.Context(), file); err == nil {
				t.Fatal("accepted")
			}
			if _, err := loadStatusConfig(t.Context(), file); err == nil {
				t.Fatal("status admission accepted")
			}
		})
	}
	// The keys are case-sensitive like every other configuration key.
	c, file := fixtureConfig(t)
	raw := `{"format_version":1,"node_id":"` + c.NodeID + `","volume_id":"` + c.VolumeID + `","control_dir":"` + c.ControlDir + `","volume_dir":"` + c.VolumeDir +
		`","mountpoint":"` + c.Mountpoint + `","all_origin":true,"all_origin_authority":"` + filepath.Join(c.ControlDir, "authority") + `","All_Origin_Admin":true}`
	if err := os.WriteFile(file, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(t.Context(), file); err == nil {
		t.Fatal("a differently cased W1 key was accepted")
	}
}

// all_origin_admin alone opens the replication-serve admin socket (mode
// 0600, in the control directory): status names the node and no volume, and
// readiness, transition, replication lag, formation, test-fault and unknown
// names are denied and audited. It builds no readiness gate. Close removes
// the socket and keeps the audit log.
func TestServeAdminSocket(t *testing.T) {
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) { c.AllOriginAdmin = true })
	c := s.configs[0]
	socket := filepath.Join(c.ControlDir, serveAdminSocket)
	if st, err := os.Lstat(socket); err != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0o600 {
		t.Fatalf("admin socket: %v %v", st, err)
	}
	if serve.node.Readiness() != nil {
		t.Fatal("all_origin_admin built a readiness gate")
	}
	response, err := admin.Call(t.Context(), socket, admin.Request{Version: 1, Operation: "status"})
	if err != nil || response.Status == nil || response.Status.NodeID != c.NodeID || len(response.Status.Volumes) != 0 ||
		response.Readiness != nil || response.Transitions != nil || response.ReplicationLag != nil {
		t.Fatalf("status: %+v %v", response, err)
	}
	denied := []string{"readiness", "transition", "replication-lag", "formation", "test-fault", "unknown"}
	for _, op := range denied {
		response, err := admin.Call(t.Context(), socket, admin.Request{Version: 1, Operation: op, Fault: "journal-before-sync", Enabled: op == "test-fault"})
		if err == nil || !strings.Contains(err.Error(), "control denied or unsupported") || response.Readiness != nil || response.Transitions != nil {
			t.Fatalf("%s answered: %+v %v", op, response, err)
		}
	}
	closeSolo(t, serve)
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Fatalf("admin socket left after close: %v", err)
	}
	audit, err := os.ReadFile(filepath.Join(c.ControlDir, serveAdminAudit))
	if err != nil || strings.Count(string(audit), `"outcome":"denied"`) != len(denied) {
		t.Fatalf("audit: %v %s", err, audit)
	}
}

// With readiness, admin and transition, three serve daemons install the
// authority and stay unready (no status is reported, fail closed); the
// admin socket reads readiness (RECOVERING, the installed closure) and an
// empty transition observation, and the formation steps are available.
func TestServeReadinessKeys(t *testing.T) {
	s := newServeCluster(t)
	for m := range s.configs {
		c := &s.configs[m]
		c.AllOriginReadiness, c.AllOriginAdmin, c.AllOriginTransition = true, true, true
		writeAllOrigin(t, configName(*c), *c)
	}
	s.start(serveOptions{timeout: 5 * time.Second, tick: 20 * time.Millisecond, maxBackoff: 200 * time.Millisecond, etcdTimeout: time.Second})
	auth := s.install(0, 1)
	readiness := func(m int) *admin.Readiness {
		r, err := admin.Call(t.Context(), filepath.Join(s.configs[m].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "readiness"})
		if err != nil {
			t.Fatal(err)
		}
		return r.Readiness
	}
	s.await("every daemon installed the authority", func() bool {
		for m := range s.serves {
			r := readiness(m)
			if r == nil || len(r.Closures) != 1 || !r.Closures[0].Installed {
				return false
			}
		}
		return true
	})
	for m, serve := range s.serves {
		if r := readiness(m); !r.Enabled || r.State != "RECOVERING" || r.Closures[0].Closure != auth.Closure.String() {
			t.Fatalf("daemon %d readiness: %+v", m, r)
		}
		if err := serve.node.Replication().Ready(); !errors.Is(err, normalnode.ErrNotServingReady) {
			t.Fatalf("daemon %d ready without a reported status: %v", m, err)
		}
		r, err := admin.Call(t.Context(), filepath.Join(s.configs[m].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "transition"})
		if err != nil || r.Transitions == nil || !r.Transitions.Enabled || len(r.Transitions.Attempts) != 0 {
			t.Fatalf("daemon %d transition: %+v %v", m, r, err)
		}
	}
	if _, err := s.serves[2].node.FormationAttest(t.Context()); err != nil {
		t.Fatalf("formation with readiness: %v", err)
	}
}

// all_origin_promises without the etcd keys opens the promise store but no
// grant client: coordination is unreachable, so the authority is not
// installed (fail closed).
func TestServePromisesWithoutCoordination(t *testing.T) {
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) {
		c.AllOriginPromises, c.AllOriginPromiseGeneration = true, uuidN(11).String()
	})
	if serve.node.Promises() == nil || serve.grants != nil {
		t.Fatalf("promises %v grants %v", serve.node.Promises(), serve.grants)
	}
	soloAuthority(t, s, 0)
	if installed, err := serve.node.InstallAuthority(); installed || !errors.Is(err, normalnode.ErrPromiseStartup) {
		t.Fatalf("installed without coordination: %v %v", installed, err)
	}
}

// etcdPKI writes a private CA and a daemon client identity.
func etcdPKI(t *testing.T) (ca, cert, key string) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, kind string, der []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	caPub, caKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, root, root, caPub, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca = write("ca.pem", "CERTIFICATE", der)
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "daemon"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	if der, err = x509.CreateCertificate(rand.Reader, leaf, root, pub, caKey); err != nil {
		t.Fatal(err)
	}
	cert = write("daemon.crt", "CERTIFICATE", der)
	if der, err = x509.MarshalPKCS8PrivateKey(private); err != nil {
		t.Fatal(err)
	}
	return ca, cert, write("daemon.key", "PRIVATE KEY", der)
}

// closedEndpoint is an https etcd endpoint nothing listens on.
func closedEndpoint(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return "https://" + addr
}

// With the etcd keys the serve path opens the daemon grant client and
// hands it to the promise floor; an unreachable etcd refuses the install
// (fail closed). A bad client identity or a plaintext endpoint refuses the
// start before a lifetime exists.
func TestServeEtcdGrantClient(t *testing.T) {
	ca, cert, key := etcdPKI(t)
	opts := defaultServeOptions
	opts.etcdTimeout = 300 * time.Millisecond
	set := func(endpoint, ca string) func(*Config) {
		return func(c *Config) {
			c.AllOriginPromises, c.AllOriginPromiseGeneration = true, uuidN(11).String()
			c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = []string{endpoint}, ca, cert, key
		}
	}
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, opts, set(closedEndpoint(t), ca))
	if serve.grants == nil || serve.node.Promises() == nil {
		t.Fatalf("grants %v promises %v", serve.grants, serve.node.Promises())
	}
	soloAuthority(t, s, 0)
	if installed, err := serve.node.InstallAuthority(); installed || !errors.Is(err, normalnode.ErrPromiseStartup) {
		t.Fatalf("installed with etcd unreachable: %v %v", installed, err)
	}

	for name, bad := range map[string]func(*Config){"private key as CA": set(closedEndpoint(t), key), "plaintext endpoint": set("http://127.0.0.1:2379", ca)} {
		s := newServeCluster(t)
		c := s.configs[1]
		bad(&c)
		writeAllOrigin(t, configName(c), c)
		loaded, err := loadConfig(t.Context(), configName(c))
		if err != nil {
			t.Fatal(err)
		}
		if serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewTextHandler(io.Discard, nil)), opts); err == nil || serve != nil {
			t.Fatalf("%s: started", name)
		}
		if _, err := os.Lstat(filepath.Join(c.ControlDir, "incarnations")); !os.IsNotExist(err) {
			t.Fatalf("%s: a refused start began a lifetime: %v", name, err)
		}
	}
}
