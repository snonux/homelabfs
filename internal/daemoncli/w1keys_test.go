package daemoncli

import (
	"context"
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
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/testport"
)

// labCertLife outlives a window and every VM test; the keys are worthless after it.
const labCertLife = 24 * time.Hour

// w1KeyNames are the task 155 configuration keys.
var w1KeyNames = []string{"all_origin_readiness", "all_origin_promises", "all_origin_promise_generation", "all_origin_etcd_endpoints",
	"all_origin_etcd_ca", "all_origin_etcd_cert", "all_origin_etcd_key", "all_origin_admin", "all_origin_transition", "all_origin_accept_loss",
	"all_origin_admin_policy", "all_origin_admin_recovery_dir", "all_origin_emergency", "all_origin_emergency_control",
	"all_origin_emergency_boot_gate", "all_origin_emergency_launch_id", "all_origin_emergency_apply", "all_origin_placement", "all_origin_snapshot_holder", "all_origin_snapshot_signer", "all_origin_snapshot_checkpoints", "all_origin_retention", "all_origin_client_io", "all_origin_checkpoints", "all_origin_retirement", "all_origin_nameless_end", "all_origin_etcd_watch", "all_origin_replica_inspect", "all_origin_replica_resync", "all_origin_replication_interface", "all_origin_security_log", "all_origin_takeover", "all_origin_takeover_etcd_cert", "all_origin_takeover_etcd_key", "all_origin_etcd_gate", "all_origin_takeover_fence_dir", "all_origin_takeover_guest_launch"}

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
	soloAuthorityUnder(t, s, m, 0)
}

// soloAuthorityUnder is soloAuthority with daemon m as A (sequencer 0) or as
// B under another node as A (sequencer 1).
func soloAuthorityUnder(t *testing.T, s *serveCluster, m, sequencer int) {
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
		Sequencer: launches[sequencer], OwnerPartner: launches[1-sequencer], FenceLineage: []record.Hash{{1}}}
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

// goroutines returns the stack of each goroutine that runs now, by its ID.
func goroutines() map[string]string {
	buf := make([]byte, 1<<16)
	n := runtime.Stack(buf, true)
	for ; n == len(buf); n = runtime.Stack(buf, true) {
		buf = make([]byte, 2*len(buf))
	}
	out := map[string]string{}
	for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
		id, _, _ := strings.Cut(strings.TrimPrefix(stack, "goroutine "), " ")
		out[id] = stack
	}
	return out
}

// newGoroutines waits up to 5 s until want goroutines run that are not in
// before, and returns their stacks. A plain count is not enough: a goroutine that
// an earlier test left (an etcd that shuts down) can end in between, which looks
// like one too few and could hide one too many.
func newGoroutines(before map[string]string, want int) []string {
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var stacks []string
		for id, stack := range goroutines() {
			if _, old := before[id]; !old {
				stacks = append(stacks, stack)
			}
		}
		if len(stacks) == want || time.Now().After(deadline) {
			return stacks
		}
	}
}

func TestNewGoroutinesIgnoresWhatEndsMeanwhile(t *testing.T) {
	old, fresh := make(chan struct{}), make(chan struct{})
	go func() { <-old }()
	before := goroutines()
	go func() { <-fresh }()
	close(old)
	if got := newGoroutines(before, 1); len(got) != 1 || !strings.Contains(got[0], "TestNewGoroutinesIgnoresWhatEndsMeanwhile") {
		t.Fatalf("one new goroutine while an old one ends: %q", got)
	}
	close(fresh)
	if got := newGoroutines(before, 0); len(got) != 0 {
		t.Fatalf("left: %q", got)
	}
}

// Default-path proof (task 155): with every W1 key absent the serve
// configuration file names none of them, the wiring handed to Start is what
// replication-serve built before (Enabled, the authority file, the roles
// and a zero carrier option, every W1 option nil), and a started serve
// path builds no readiness gate, promise store, grant client or admin
// socket. Its control directory holds exactly main's entries, the
// formation steps refuse and write nothing, and the new goroutines while
// started and after close are main's (the same body measured on main
// 17cac4b: 2 while started, none after close).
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

	before := goroutines()
	serve := startSolo(t, s, 0, defaultServeOptions, func(*Config) {})
	if started := newGoroutines(before, 2); len(started) != 2 {
		t.Fatalf("%d new goroutines while started, want 2:\n%s", len(started), strings.Join(started, "\n\n"))
	}
	if serve.watch != nil {
		t.Fatal("etcd watch built without its key")
	}
	if serve.catchUp != nil {
		t.Fatal("catch-up built without its key")
	}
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
	if left := newGoroutines(before, 0); len(left) != 0 {
		t.Fatalf("%d goroutines left after close:\n%s", len(left), strings.Join(left, "\n\n"))
	}
}

// refusedConfigs checks that loadConfig and status admission refuse each
// set applied to an all_origin fixture configuration.
func refusedConfigs(t *testing.T, cases map[string]func(*Config)) {
	t.Helper()
	for name, set := range cases {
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
}

// withEtcd sets promises and a complete etcd key set (fake paths).
func withEtcd(c *Config) {
	c.AllOriginPromises, c.AllOriginPromiseGeneration = true, uuidN(11).String()
	c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = []string{"https://127.0.0.1:2379"}, "/ca", "/cert", "/key"
}

// Every W1 key needs all_origin.
func TestW1KeysNeedAllOrigin(t *testing.T) {
	off := func(c *Config) { c.AllOrigin, c.AllOriginAuthority = false, "" }
	refusedConfigs(t, map[string]func(*Config){
		"readiness":   func(c *Config) { off(c); c.AllOriginReadiness = true },
		"admin":       func(c *Config) { off(c); c.AllOriginAdmin = true },
		"transition":  func(c *Config) { off(c); c.AllOriginTransition = true },
		"accept loss": func(c *Config) { off(c); c.AllOriginAcceptLoss = true },
		"promises":    func(c *Config) { off(c); c.AllOriginPromises, c.AllOriginPromiseGeneration = true, uuidN(11).String() },
		"generation":  func(c *Config) { off(c); c.AllOriginPromiseGeneration = uuidN(11).String() },
		"retention":   func(c *Config) { off(c); c.AllOriginRetention = true },
		"client io":   func(c *Config) { off(c); c.AllOriginClientIO = true },
		"checkpoints": func(c *Config) { off(c); c.AllOriginCheckpoints = true },
		"retirement":  func(c *Config) { off(c); c.AllOriginRetirement = true },
		"nameless":    func(c *Config) { off(c); c.AllOriginNamelessEnd = true },
		"etcd watch":  func(c *Config) { off(c); c.AllOriginEtcdWatch = true },
		"inspection":  func(c *Config) { off(c); c.AllOriginReplicaInspect = true },
		"resync":      func(c *Config) { off(c); c.AllOriginReplicaResync = true },
		"etcd ca":     func(c *Config) { off(c); c.AllOriginEtcdCA = "/ca" },
		"etcd":        func(c *Config) { withEtcd(c); off(c) },
		"takeover":    func(c *Config) { off(c); c.AllOriginTakeover = true },
		"controller":  func(c *Config) { off(c); c.AllOriginTakeoverEtcdCert = "/controller.crt" },
		"etcd gate":   func(c *Config) { off(c); c.AllOriginEtcdGate = true },
	})
}

// Each emergency key alone, with all_origin unset, is refused: every row
// sets exactly one key, so each depends on its own term of hasW1Key
// (review of C1/C2: an assertion on a config with all_origin set proved
// nothing).
func TestEmergencyKeysNeedAllOrigin(t *testing.T) {
	off := func(c *Config) { c.AllOrigin, c.AllOriginAuthority = false, "" }
	refusedConfigs(t, map[string]func(*Config){
		"admin policy": func(c *Config) { off(c); c.AllOriginAdminPolicy = "/policy.json" },
		"emergency":    func(c *Config) { off(c); c.AllOriginEmergency = true },
		"control":      func(c *Config) { off(c); c.AllOriginEmergencyControl = "/binding.json" },
		"boot gate":    func(c *Config) { off(c); c.AllOriginEmergencyBootGate = true },
		"launch id":    func(c *Config) { off(c); c.AllOriginEmergencyLaunchID = uuidN(12).String() },
		"apply":        func(c *Config) { off(c); c.AllOriginEmergencyApply = true },
	})
}

// The keys refuse inconsistent sets.
func TestW1KeysCombinations(t *testing.T) {
	refusedConfigs(t, map[string]func(*Config){
		"transition without admin":              func(c *Config) { c.AllOriginReadiness, c.AllOriginTransition = true, true },
		"transition without readiness":          func(c *Config) { c.AllOriginAdmin, c.AllOriginTransition = true, true },
		"accept loss without admin":             func(c *Config) { c.AllOriginAcceptLoss = true },
		"retention without promises":            func(c *Config) { c.AllOriginAdmin, c.AllOriginRetention = true, true },
		"retention without admin":               func(c *Config) { withRetention(c); c.AllOriginAdmin = false },
		"snapshot checkpoints without a holder": func(c *Config) { withRetention(c); c.AllOriginSnapshotCheckpoints = true },
		"snapshot checkpoints without retention": func(c *Config) {
			c.AllOriginAdmin, c.AllOriginSnapshotHolder, c.AllOriginSnapshotCheckpoints = true, "h", true
		},
		"snapshot checkpoints with transition": func(c *Config) {
			withSnapshotCheckpoints(c)
			c.AllOriginReadiness, c.AllOriginTransition = true, true
		},
		"a barrier beside the clients' producer with transition": func(c *Config) {
			besideProducer(c)
			c.AllOriginReadiness, c.AllOriginTransition = true, true
		},
		"snapshot checkpoints with the clients' producer": func(c *Config) { withSnapshotCheckpoints(c); c.AllOriginClientIO, c.AllOriginCheckpoints = true, true },
		"snapshot checkpoints with the lab export": func(c *Config) {
			withSnapshotCheckpoints(c)
			c.AllOriginClientIO, c.AllOriginNFSLab, c.AllOriginNFSLabListen, c.AllOriginNFSLabClient = true, true, "127.0.0.1:2049", "127.0.0.1"
		},
		"client io without retention":                    func(c *Config) { withRetention(c); c.AllOriginRetention, c.AllOriginClientIO = false, true },
		"client io with a snapshot gate and no producer": func(c *Config) { withRetention(c); c.AllOriginClientIO, c.AllOriginSnapshotHolder = true, "h" },
		"client io with a snapshot gate and checkpoints alone": func(c *Config) {
			besideProducer(c)
			c.AllOriginRetirement = false
		},
		"checkpoints without client io":  func(c *Config) { withRetention(c); c.AllOriginCheckpoints = true },
		"retirement without checkpoints": func(c *Config) { withRetention(c); c.AllOriginClientIO, c.AllOriginRetirement = true, true },
		"nameless end without retirement": func(c *Config) {
			withRetention(c)
			c.AllOriginClientIO, c.AllOriginCheckpoints, c.AllOriginNamelessEnd = true, true, true
		},
		"promises without generation":     func(c *Config) { c.AllOriginPromises = true },
		"promises with a bad generation":  func(c *Config) { c.AllOriginPromises, c.AllOriginPromiseGeneration = true, "not-a-uuid" },
		"promises with a zero generation": func(c *Config) { c.AllOriginPromises, c.AllOriginPromiseGeneration = true, fsapi.UUID{}.String() },
		"generation without promises":     func(c *Config) { c.AllOriginPromiseGeneration = uuidN(11).String() },
		"etcd without promises":           func(c *Config) { withEtcd(c); c.AllOriginPromises, c.AllOriginPromiseGeneration = false, "" },
		"etcd watch without etcd":         func(c *Config) { withRetention(c); c.AllOriginEtcdWatch = true },
		"etcd gate without takeover":      func(c *Config) { withEtcd(c); c.AllOriginEtcdGate = true },
		"etcd without a key file":         func(c *Config) { withEtcd(c); c.AllOriginEtcdKey = "" },
		"etcd files without endpoints":    func(c *Config) { withEtcd(c); c.AllOriginEtcdEndpoints = nil },
	})
}

// The etcd endpoints and paths follow coord.NewEtcd's and the cluster
// file's rules; loadConfig refuses them before any start.
func TestW1KeysEtcdValues(t *testing.T) {
	refusedConfigs(t, map[string]func(*Config){
		"seventeen endpoints": func(c *Config) {
			withEtcd(c)
			c.AllOriginEtcdEndpoints = slices.Repeat([]string{"https://127.0.0.1:2379"}, 17)
		},
		"plaintext endpoint": func(c *Config) { withEtcd(c); c.AllOriginEtcdEndpoints = []string{"http://127.0.0.1:2379"} },
		"endpoint with path": func(c *Config) { withEtcd(c); c.AllOriginEtcdEndpoints = []string{"https://127.0.0.1:2379/x"} },
		"endpoint with user": func(c *Config) { withEtcd(c); c.AllOriginEtcdEndpoints = []string{"https://u@127.0.0.1:2379"} },
		"endpoint no host":   func(c *Config) { withEtcd(c); c.AllOriginEtcdEndpoints = []string{"https://"} },
		"relative ca":        func(c *Config) { withEtcd(c); c.AllOriginEtcdCA = "ca" },
		"unclean cert":       func(c *Config) { withEtcd(c); c.AllOriginEtcdCert = "/x/../cert" },
		"key in the volume":  func(c *Config) { withEtcd(c); c.AllOriginEtcdKey = filepath.Join(c.VolumeDir, "key") },
		"ca is the mount":    func(c *Config) { withEtcd(c); c.AllOriginEtcdCA = c.Mountpoint },
	})
}

// The client key must be private, as ssh requires: a group- or
// world-readable key, a symlink to it or a missing key is refused by
// loadConfig (status admission does not inspect it); a 0600 key passes.
func TestW1KeysEtcdKeyFilePrivate(t *testing.T) {
	_, _, key := newEtcdPKI(t).client(t)
	for name, mode := range map[string]os.FileMode{"0600": 0o600, "0640": 0o640, "0604": 0o604, "0400": 0o400} {
		t.Run(name, func(t *testing.T) {
			if err := os.Chmod(key, mode); err != nil {
				t.Fatal(err)
			}
			c, file := fixtureConfig(t)
			c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
			withEtcd(&c)
			c.AllOriginEtcdKey = key
			writeAllOrigin(t, file, c)
			_, err := loadConfig(t.Context(), file)
			if private := mode&0o077 == 0; private != (err == nil) {
				t.Fatalf("mode %o: %v", mode, err)
			}
			if _, err := loadStatusConfig(t.Context(), file); err != nil {
				t.Fatalf("status admission inspected the key: %v", err)
			}
		})
	}
	if err := os.Chmod(key, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(key), "link.key")
	if err := os.Symlink(key, link); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"symlink": link, "missing": filepath.Join(filepath.Dir(key), "absent.key")} {
		c, file := fixtureConfig(t)
		c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
		withEtcd(&c)
		c.AllOriginEtcdKey = path
		writeAllOrigin(t, file, c)
		if _, err := loadConfig(t.Context(), file); err == nil {
			t.Fatalf("%s key accepted", name)
		}
	}
}

// The keys are case-sensitive like every other configuration key.
func TestW1KeysCaseSensitive(t *testing.T) {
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
	denied := []string{"readiness", "transition", "replication-lag", "formation", "test-fault", "unknown", "placement", admin.OpReplicaInspect, admin.OpReplicaResync,
		admin.OpRecoveryEvidence, admin.OpLossPreview, admin.OpLossApprove, admin.OpAcceptLoss, admin.OpLossStatus, admin.OpLossResume}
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

// etcdPKI is a private test CA for the etcd client and server identities.
type etcdPKI struct {
	dir, ca string
	root    *x509.Certificate
	key     ed25519.PrivateKey
	serial  int64
}

func newEtcdPKI(t *testing.T) *etcdPKI {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := &etcdPKI{dir: t.TempDir(), key: key, serial: 1}
	p.root = &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(labCertLife),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, p.root, p.root, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	p.ca = p.write(t, "ca.pem", "CERTIFICATE", der)
	return p
}

func (p *etcdPKI) write(t *testing.T, name, kind string, der []byte) string {
	t.Helper()
	path := filepath.Join(p.dir, name)
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// hostFromVM is this host's loopback as a VM of tools/cloud/vm.sh reaches it.
const hostFromVM = "10.0.2.2"

// identity issues a certificate and key named name (when server is set, a
// server identity for 127.0.0.1 and for hostFromVM).
func (p *etcdPKI) identity(t *testing.T, name string, server bool) (cert, key string) {
	t.Helper()
	p.serial++
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(p.serial), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(labCertLife),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	if server {
		leaf.ExtKeyUsage, leaf.IPAddresses = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP(hostFromVM)}
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, p.root, pub, p.key)
	if err != nil {
		t.Fatal(err)
	}
	cert = p.write(t, name+".crt", "CERTIFICATE", der)
	if der, err = x509.MarshalPKCS8PrivateKey(private); err != nil {
		t.Fatal(err)
	}
	return cert, p.write(t, name+".key", "PRIVATE KEY", der)
}

// client is the CA and the daemon client identity.
func (p *etcdPKI) client(t *testing.T) (ca, cert, key string) {
	t.Helper()
	cert, key = p.identity(t, "daemon", false)
	return p.ca, cert, key
}

// closedEndpoint is an https etcd endpoint nothing listens on.
func closedEndpoint(t *testing.T) string {
	t.Helper()
	return "https://127.0.0.1:" + itoa(testport.Reserve(t))
}

// etcdKeys sets promises and the etcd keys for endpoint and an identity.
func etcdKeys(endpoint, ca, cert, key string) func(*Config) {
	return func(c *Config) {
		c.AllOriginPromises, c.AllOriginPromiseGeneration = true, uuidN(11).String()
		c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = []string{endpoint}, ca, cert, key
	}
}

// grantReader never turns a nil client into a non-nil interface (a typed
// nil would read as reachable coordination).
func TestGrantReaderTypedNil(t *testing.T) {
	if r := grantReader(nil); r != nil {
		t.Fatalf("grantReader(nil) = %#v, want a nil interface", r)
	}
	client := &coord.Client{}
	if r := grantReader(client); r != promise.GrantReader(client) {
		t.Fatalf("grantReader(client) = %#v", r)
	}
}

// serveReplication hands the grant reader to the promise floor unchanged,
// and gives the floor none without one.
func TestServeReplicationPassesGrants(t *testing.T) {
	c, _ := fixtureConfig(t)
	c.AllOrigin, c.AllOriginAuthority, c.AllOriginPromises, c.AllOriginPromiseGeneration = true, "/authority", true, uuidN(11).String()
	client := &coord.Client{}
	got := serveReplication(c, nil, client)
	if got.Promises == nil || got.Promises.Grants != promise.GrantReader(client) || got.Promises.Generation != uuidN(11) {
		t.Fatalf("promises %+v", got.Promises)
	}
	if got := serveReplication(c, nil, nil); got.Promises == nil || got.Promises.Grants != nil {
		t.Fatalf("promises without a reader %+v", got.Promises)
	}
}

// With the etcd keys the serve path opens the daemon grant client; an
// unreachable etcd refuses the install (fail closed). A bad client identity
// refuses the start before a lifetime exists. That the client reaches the
// promise floor is proved against a real etcd
// (TestServeEtcdGrantClientInstalls).
func TestServeEtcdGrantClient(t *testing.T) {
	ca, cert, key := newEtcdPKI(t).client(t)
	opts := defaultServeOptions
	opts.etcdTimeout = 300 * time.Millisecond
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, opts, etcdKeys(closedEndpoint(t), ca, cert, key))
	if serve.grants == nil || serve.node.Promises() == nil {
		t.Fatalf("grants %v promises %v", serve.grants, serve.node.Promises())
	}
	soloAuthority(t, s, 0)
	if installed, err := serve.node.InstallAuthority(); installed || !errors.Is(err, normalnode.ErrPromiseStartup) {
		t.Fatalf("installed with etcd unreachable: %v %v", installed, err)
	}

	bad := newServeCluster(t)
	c := bad.configs[1]
	etcdKeys(closedEndpoint(t), key, cert, key)(&c) // a private key as the CA
	writeAllOrigin(t, configName(c), c)
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		t.Fatal(err)
	}
	if serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewTextHandler(io.Discard, nil)), opts); err == nil || serve != nil {
		t.Fatal("started with a private key as the CA")
	}
	if _, err := os.Lstat(filepath.Join(c.ControlDir, "incarnations")); !os.IsNotExist(err) {
		t.Fatalf("a refused start began a lifetime: %v", err)
	}
}

// runSolo runs daemon m of s alone through run, with set applied, and
// returns a stop function that cancels it and returns run's error.
func runSolo(t *testing.T, s *serveCluster, m int, opts serveOptions, set func(*Config)) (*replicationServe, func() error) {
	t.Helper()
	c := s.configs[m]
	set(&c)
	writeAllOrigin(t, configName(c), c)
	s.configs[m] = c
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	logs := io.Discard
	if s.logs[m] != nil {
		logs = s.logs[m]
	}
	serve, err := startReplicationServe(ctx, loaded, slog.New(slog.NewTextHandler(logs, nil)), opts)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- serve.run(ctx) }()
	var once sync.Once
	var runErr error
	stop := func() error { once.Do(func() { cancel(); runErr = <-done }); return runErr }
	t.Cleanup(func() { _ = stop() })
	return serve, stop
}

// run closes the admin socket: a daemon stopped through run leaves no
// socket, so the next start on the same control directory opens it again
// (a lost close would leave the path, and Listen refuses an existing path).
func TestServeRunClosesAdminSocket(t *testing.T) {
	s := newServeCluster(t)
	opts := serveOptions{timeout: time.Second, tick: 20 * time.Millisecond, maxBackoff: 100 * time.Millisecond, etcdTimeout: time.Second}
	admin := func(c *Config) { c.AllOriginAdmin = true }
	_, stop := runSolo(t, s, 0, opts, admin)
	socket := filepath.Join(s.configs[0].ControlDir, serveAdminSocket)
	if _, err := os.Lstat(socket); err != nil {
		t.Fatal(err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Fatalf("socket left after run: %v", err)
	}
	_, stop = runSolo(t, s, 0, opts, admin)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
