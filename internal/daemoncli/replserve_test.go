package daemoncli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/testport"
)

// serveCluster is three in-process replication-serve daemons on loopback,
// each with its own control directory and configuration, sharing one
// static cluster file and one volume ID.
type serveCluster struct {
	settings record.Hash // what the authority says of its settings (record.SettingsManifest); zero: nothing
	t        *testing.T
	configs  []Config
	serves   []*replicationServe
	done     []chan error
	cancels  []func()
	logs     []*syncBuffer
	copies   int    // of the first nodes, with a copy of the volume; the others are outside of R(V)
	pairs    uint64 // earlier pairs: each new one takes a new epoch
	// published: an A that published closes with Busy, as its view still
	// retains published claims (normalnode.Replication.Close).
	published bool
	limit     time.Duration // of await and call, 0: 30 s
	// apart: the last node has a place in the registry only. It is not in the first authority, and nobody starts its daemon.
	apart bool
}

// syncBuffer is a log sink safe for the serve loops.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	if s == nil {
		return "" // of a daemon that nobody started
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func serveAddress(m int) string { return fmt.Sprintf("127.0.1.%d", 20+m) }

// freePort is a TCP port free on every address the daemons of these tests
// bind (the three serve addresses and 127.0.0.2 of the NFS and CSI tests),
// reserved until t ends: the daemon binds it itself, once or again.
func freePort(t *testing.T) int {
	t.Helper()
	return testport.Reserve(t, "127.0.0.2", serveAddress(0), serveAddress(1), serveAddress(2))
}

// newServeCluster writes three daemon configurations with all_origin set
// (no authority installed yet) and the shared static cluster file.
func newServeCluster(t *testing.T) *serveCluster { return newServeClusterOf(t, 3) }

// labApart has the last node of each new cluster apart (serveCluster.apart).
var labApart bool

// placesFor has room for n nodes and nothing in it: no configuration, no daemon.
func placesFor(t *testing.T, n int) *serveCluster {
	return &serveCluster{t: t, configs: make([]Config, n), serves: make([]*replicationServe, n), done: make([]chan error, n), cancels: make([]func(), n), logs: make([]*syncBuffer, n), copies: 3, apart: labApart}
}

// newServeClusterOf has n nodes, of which the first three have a copy of the volume.
func newServeClusterOf(t *testing.T, n int) *serveCluster {
	t.Helper()
	s := placesFor(t, n)
	volume, clusterFile, port := uuidN(7), filepath.Join(t.TempDir(), "cluster.json"), freePort(t)
	for m := range s.configs {
		c, _ := fixtureConfig(t)
		c.VolumeID, c.AllOrigin, c.AllOriginAuthority = volume.String(), true, filepath.Join(c.ControlDir, "authority")
		c.AllOriginCluster, c.AllOriginPort = clusterFile, port
		writeAllOrigin(t, filepath.Join(filepath.Dir(c.ControlDir), "config.json"), c)
		s.configs[m] = c
	}
	if err := os.WriteFile(clusterFile, s.clusterJSON(serveAddress), 0o600); err != nil {
		t.Fatal(err)
	}
	return s
}

// clusterJSON is the static cluster file of the three nodes, with node m at address(m).
func (s *serveCluster) clusterJSON(address func(int) string) []byte {
	s.t.Helper()
	type node struct {
		ID        string   `json:"node_id"`
		Admission string   `json:"admission"`
		Addresses []string `json:"replication_addresses"`
	}
	var nodes []node
	for m, c := range s.configs {
		nodes = append(nodes, node{ID: c.NodeID, Admission: "admitted", Addresses: []string{address(m)}})
	}
	// In the order of the nodes: the volumes of a guest have one file, whoever is A of them.
	slices.SortFunc(nodes, func(a, b node) int { return strings.Compare(a.ID, b.ID) })
	raw, err := json.Marshal(map[string]any{"format_version": 1, "cluster_id": uuidN(1).String(), "registry_revision": 1, "nodes": nodes, "volumes": []any{}})
	if err != nil {
		s.t.Fatal(err)
	}
	return raw
}

// start starts every daemon through loadConfig and runs its loops.
func (s *serveCluster) start(opts serveOptions) {
	for m := range s.admitted() {
		s.startOne(m, opts)
	}
	s.t.Cleanup(s.stop)
}

// admitted are the configurations of the nodes of the first authority.
func (s *serveCluster) admitted() []Config {
	if s.apart {
		return s.configs[:len(s.configs)-1]
	}
	return s.configs
}

// startOne starts daemon m through loadConfig and runs its loops.
func (s *serveCluster) startOne(m int, opts serveOptions) {
	s.startOneLogging(m, opts, nil)
}

func (s *serveCluster) startOneLogging(m int, opts serveOptions, observe io.Writer) {
	t := s.t
	ctx, cancel := context.WithCancel(t.Context())
	s.cancels[m] = cancel
	loaded, err := loadConfig(ctx, filepath.Join(filepath.Dir(s.configs[m].ControlDir), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.logs[m] = &syncBuffer{}
	var sink io.Writer = s.logs[m]
	if observe != nil {
		sink = io.MultiWriter(sink, observe)
	}
	serve, err := startReplicationServe(ctx, loaded, slog.New(slog.NewJSONHandler(sink, nil)), opts)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	s.serves[m], s.done[m] = serve, done
	go func() { done <- serve.run(ctx) }()
}

// stop cancels every daemon and waits for its clean close.
func (s *serveCluster) stop() {
	for m := range s.done {
		s.stopOne(m)
	}
}

// stopOne cancels daemon m and waits for its clean close.
func (s *serveCluster) stopOne(m int) {
	if s.done[m] == nil {
		return
	}
	s.cancels[m]()
	if err := <-s.done[m]; err != nil && (!s.published || !errors.Is(err, fsapi.Busy)) {
		s.t.Errorf("daemon %d closed with %v", m, err)
	}
	s.done[m] = nil
}

// install writes the authority naming daemon a as A and b as B, each with
// its running incarnation, through each daemon's installer file.
func (s *serveCluster) install(a, b int) record.NormalAuthority {
	var ids []fsapi.UUID
	for m := range s.admitted() {
		ids = append(ids, s.serves[m].node.Identity().Node)
	}
	copies := sortedIDs(slices.Clone(ids[:s.copies])...)
	ids = sortedIDs(ids...)
	launch := func(m int) record.Launch {
		id := s.serves[m].node.Identity()
		return record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	}
	auth := record.NormalAuthority{Cluster: uuidN(1), Registry: uuidN(10), RegistryRevision: 1, RecoveryGeneration: uuidN(11), Closure: uuidN(12), ManifestVersion: 1, ManifestSHA256: s.settings, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: uuidN(7), Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1 + s.pairs, Replicas: copies}},
		Sequencer: launch(a), OwnerPartner: launch(b), FenceLineage: []record.Hash{{1}}}
	for _, c := range s.admitted() {
		if err := normalnode.InstallAuthorityFile(c.AllOriginAuthority, auth); err != nil {
			s.t.Fatal(err)
		}
	}
	return auth
}

func (s *serveCluster) await(what string, cond func() bool) {
	s.t.Helper()
	deadline := time.Now().Add(cmp.Or(s.limit, 30*time.Second))
	for !cond() {
		if time.Now().After(deadline) {
			for m, l := range s.logs {
				s.t.Logf("daemon %d log:\n%s", m, l.String())
			}
			s.t.Logf("all goroutines:\n%s", allGoroutines())
			s.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// allGoroutines is what every goroutine of the process does: a wait that ends by its time
// limit says with it whether the product stands still, and where.
func allGoroutines() []byte {
	for size := 1 << 20; ; size *= 2 {
		if b := make([]byte, size); size >= 64<<20 || runtime.Stack(b, true) < size {
			return b[:runtime.Stack(b, true)]
		}
	}
}

func (s *serveCluster) allReady() bool {
	for m := range s.admitted() {
		if s.serves[m].node.Replication().Ready() != nil {
			return false
		}
	}
	return true
}

// Three in-process replication-serve daemons build the static registry, a
// Normal Endpoint, the role state and the carrier, pick up an authority
// installed while they run, and reach READY over loopback sockets: A-B
// dialled by the smaller node ID, C dialling A (A pins C's first
// incarnation). A builds its closure over the empty baseline. Each daemon
// then closes cleanly on cancel.
func TestReplicationServeThreeDaemonsReady(t *testing.T) {
	s := newServeCluster(t)
	s.start(defaultServeOptions)
	for _, serve := range s.serves {
		if serve.node.Replication() == nil || serve.node.Carrier() == nil || serve.node.Replication().Ready() == nil {
			t.Fatal("a daemon started without its wiring or READY before an authority")
		}
	}
	auth := s.install(0, 1)
	s.await("three daemons READY", s.allReady)
	for m, serve := range s.serves {
		if _, err := serve.node.Replication().Origin(); err != nil {
			t.Fatalf("daemon %d built no origin on its READY session: %v", m, err)
		}
	}
	a := s.serves[0].node.Replication()
	if _, ok := a.SessionWith(auth.OwnerPartner.Node); !ok {
		t.Fatal("A has no session with B")
	}
	if _, ok := s.serves[1].node.Replication().SessionWith(s.serves[2].node.Identity().Node); ok {
		t.Fatal("B and C opened a session neither depends on")
	}
	s.stop()
	for m, c := range s.configs {
		if entries, err := os.ReadDir(filepath.Join(c.ControlDir, "normal-journal")); err != nil || m != 0 && len(entries) == 0 {
			t.Fatalf("daemon %d origin journal root: %v %v", m, entries, err)
		}
	}
}

// An idle normal session expires at the transport timeout (no PING on 3.0);
// the dial loop redials it under a new session, which becomes READY again.
func TestReplicationServeReconnectsIdleSession(t *testing.T) {
	s := newServeCluster(t)
	s.start(serveOptions{timeout: 1500 * time.Millisecond, tick: 50 * time.Millisecond, maxBackoff: 200 * time.Millisecond})
	s.install(2, 0)
	s.await("three daemons READY", s.allReady)
	c := s.serves[1].node.Replication()
	a := s.serves[2].node.Identity().Node
	first, ok := c.SessionWith(a)
	if !ok {
		t.Fatal("C has no session with A")
	}
	s.await("C's session with A replaced and READY", func() bool {
		id, ok := c.SessionWith(a)
		return ok && id != first && c.Ready() == nil
	})
}

// Without all_origin the serve path constructs nothing: no lifetime, no
// journal root, no Endpoint; and the command refuses before reading any
// all-origin key.
func TestReplicationServeOffByDefault(t *testing.T) {
	c, name := fixtureConfig(t)
	// A complete serve configuration but for all_origin (loadConfig refuses
	// it; startReplicationServe must too).
	keys := newServeCluster(t).configs[0]
	keys.AllOrigin = false
	for _, cfg := range []Config{c, keys} {
		if s, err := startReplicationServe(t.Context(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), defaultServeOptions); err == nil || s != nil {
			t.Fatal("serve path started without all_origin")
		}
	}
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"replication-serve", "--config", name}, &out, &out); err == nil || !strings.Contains(err.Error(), "off by default") {
		t.Fatalf("replication-serve without all_origin: %v", err)
	}
	for _, dir := range []string{c.ControlDir, keys.ControlDir} {
		for _, entry := range []string{"normal-journal", "incarnations", "cluster.json"} {
			if _, err := os.Lstat(filepath.Join(dir, entry)); !os.IsNotExist(err) {
				t.Fatalf("default path created %s: %v", entry, err)
			}
		}
	}
}

// all_origin without the cluster file or port starts nothing either, and
// the serve keys need all_origin.
func TestReplicationServeConfigNegatives(t *testing.T) {
	c, name := fixtureConfig(t)
	c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
	writeAllOrigin(t, name, c)
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"replication-serve", "--config", name}, &out, &out); err == nil {
		t.Fatal("served without a cluster file and port")
	}
	if _, err := os.Lstat(filepath.Join(c.ControlDir, "incarnations")); !os.IsNotExist(err) {
		t.Fatalf("a refused serve started a lifetime: %v", err)
	}
	for field, set := range map[string]func(*Config){
		"port without all_origin":    func(c *Config) { c.AllOrigin, c.AllOriginAuthority, c.AllOriginPort = false, "", 1 },
		"cluster without all_origin": func(c *Config) { c.AllOrigin, c.AllOriginAuthority, c.AllOriginCluster = false, "", "/x" },
		"port out of range":          func(c *Config) { c.AllOriginPort = 70000 },
		"relative cluster":           func(c *Config) { c.AllOriginCluster = "cluster.json" },
		"cluster in the volume":      func(c *Config) { c.AllOriginCluster = filepath.Join(c.VolumeDir, "cluster.json") },
	} {
		bad := c
		set(&bad)
		writeAllOrigin(t, name, bad)
		if _, err := loadConfig(t.Context(), name); err == nil {
			t.Fatalf("%s: accepted", field)
		}
	}
}

// The serve path's trust delegate accepts only the Baseline phase: every
// other logicalview phase is refused (the recorded fail-closed default).
func TestBaselineOnlyTrustRefusesEveryOtherPhase(t *testing.T) {
	if err := (baselineOnlyTrust{}).Check(t.Context(), logicalview.Check{Phase: logicalview.Baseline}); err != nil {
		t.Fatalf("baseline refused: %v", err)
	}
	for phase := logicalview.ReadObservation; phase <= logicalview.Recovery; phase++ {
		if err := (baselineOnlyTrust{}).Check(t.Context(), logicalview.Check{Phase: phase}); err == nil {
			t.Fatalf("phase %d accepted", phase)
		}
	}
	for _, phase := range []logicalview.Phase{0, logicalview.Recovery + 1} {
		if err := (baselineOnlyTrust{}).Check(t.Context(), logicalview.Check{Phase: phase}); err == nil {
			t.Fatalf("unknown phase %d accepted", phase)
		}
	}
}

// End to end on a serve-path A: C's READY read of A's root reaches A's read
// server over the READY gate and is refused by the trust delegate (the
// ReadObservation phase), not served.
func TestReplicationServeRefusesReadOnA(t *testing.T) {
	s := newServeCluster(t)
	s.start(defaultServeOptions)
	auth := s.install(0, 1)
	s.await("three daemons READY", s.allReady)
	a, c := s.serves[0], s.serves[2]
	hash, err := record.NormalAuthorityHash(auth)
	if err != nil {
		t.Fatal(err)
	}
	cl, al := c.node.Identity(), a.node.Identity()
	name := "x"
	read := record.ReadRequest{Kind: 1, Read: uuidN(90), Volume: uuidN(7), View: a.roles.PermissionView, Object: record.ObjectID{Home: uuidN(7), Allocation: uuidN(91)}, Name: &name}
	request := record.NormalControl{Header: record.ControlHeader{Authority: hash, Closure: auth.Closure, Sender: record.Launch{Node: cl.Node, Incarnation: cl.Incarnation},
		Receiver: record.Launch{Node: al.Node, Incarnation: al.Incarnation}}, Payload: read}
	// On a busy machine a session can leave READY for a moment. That refusal
	// comes before the one this test is about, so it asks again.
	var reply record.NormalControl
	s.await("a READY session of C at A", func() bool {
		session, ok := a.node.Replication().SessionWith(cl.Node)
		if !ok {
			return false
		}
		request.Header.Session = session
		reply, err = a.node.Replication().Reads().Serve(t.Context(), request)
		return err == nil || !strings.Contains(err.Error(), "session not READY")
	})
	if err == nil || !strings.Contains(err.Error(), "no trust delegate for phase 2") {
		t.Fatalf("A served a read: %+v %v", reply, err)
	}
}

// A dependency that is down is redialled with the capped backoff, not on
// every tick: with A stopped, C's failed dials over 300 ms or more at a 10 ms
// tick stay near log2 of the ticks (10, 20, 40, 80, 160 ms waits). The bound
// follows from the time that passed: on a loaded machine that is more, and the
// first dial can come later than 300 ms.
func TestReplicationServeBacksOffADownPeer(t *testing.T) {
	s := newServeCluster(t)
	s.start(serveOptions{timeout: 1500 * time.Millisecond, tick: 10 * time.Millisecond, maxBackoff: time.Second})
	auth := s.install(0, 1)
	s.await("three daemons READY", s.allReady)
	said := func() int { return strings.Count(s.logs[2].String(), `"error":"dial: `) }
	before, began := said(), time.Now()
	s.stopOne(0)
	time.Sleep(300 * time.Millisecond)
	s.await("a failed dial of C", func() bool { return said() > before })
	s.stopOne(2) // the dial loop has returned: its backoff is safe to read
	failures := s.serves[2].backoff.failures[auth.Sequencer.Node]
	took, most := time.Since(began), 3 // 8 for 300 ms
	// The waits are written out here: a bound out of backoffDelay would follow its faults.
	for next, wait := time.Duration(0), 10*time.Millisecond; next <= max(took, 300*time.Millisecond); most++ {
		next, wait = next+wait, min(2*wait, time.Second)
	}
	if failures < 1 || failures > most {
		t.Fatalf("C failed %d dials of a down A in %v, want 1 to %d", failures, took, most)
	}
}
