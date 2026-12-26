package daemoncli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// scriptedGrants is a grant client that answers with err, and fails the test if it is used
// after its Close.
type scriptedGrants struct {
	t      *testing.T
	err    error
	busy   atomic.Int32
	closed atomic.Bool
}

func (g *scriptedGrants) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	g.busy.Add(1)
	defer g.busy.Add(-1)
	time.Sleep(time.Microsecond)
	if g.closed.Load() {
		g.t.Error("a read on a closed client")
	}
	return coord.Allocation{}, g.err
}

func (g *scriptedGrants) Close() error {
	if g.busy.Load() != 0 {
		g.t.Error("closed under a read")
	}
	if g.closed.Swap(true) {
		g.t.Error("closed twice")
	}
	return nil
}

func (s *scriptedGrants) GetAttempt(ctx context.Context, id fsapi.UUID) (coord.AttemptRecord, error) {
	_, err := s.GetGrant(ctx, id)
	return coord.AttemptRecord{}, err
}

func (s *scriptedGrants) GetReservation(ctx context.Context, id fsapi.UUID) (coord.ReservationRecord, error) {
	_, err := s.GetGrant(ctx, id)
	return coord.ReservationRecord{}, err
}

// Only a read that etcd did not answer brings a new client, and one that cannot be opened
// leaves the old one in use.
func TestReopeningGrants(t *testing.T) {
	var all []*scriptedGrants
	next := error(nil)
	open := func() (grantClient, error) {
		if next != nil {
			return nil, next
		}
		all = append(all, &scriptedGrants{t: t, err: coord.ErrUnavailable})
		return all[len(all)-1], nil
	}
	g := &reopeningGrants{open: open}
	g.client, _ = open()
	read := func(want error, clients int) error {
		t.Helper()
		_, err := g.GetGrant(t.Context(), uuidN(7))
		if !errors.Is(err, want) || len(all) != clients {
			t.Fatalf("%v with %d clients, want %v with %d", err, len(all), want, clients)
		}
		return err
	}
	_ = read(coord.ErrUnavailable, 2)
	if !all[0].closed.Load() || all[1].closed.Load() {
		t.Fatal("not the old client is closed")
	}
	next = errors.New("no certificate")
	if err := read(coord.ErrUnavailable, 2); !errors.Is(err, next) || all[1].closed.Load() {
		t.Fatalf("a client that cannot be opened: %v", err)
	}
	next = nil
	for _, err := range []error{nil, coord.ErrDenied, coord.ErrNotFound, context.Canceled} {
		all[1].err = err
		_ = read(err, 2)
	}
	// The reads of who may ask do the same.
	all[1].err = coord.ErrUnavailable
	if _, err := g.GetAttempt(t.Context(), uuidN(8)); !errors.Is(err, coord.ErrUnavailable) || len(all) != 3 {
		t.Fatalf("%v with %d clients", err, len(all))
	}
	if _, err := g.GetReservation(t.Context(), uuidN(8)); !errors.Is(err, coord.ErrUnavailable) || len(all) != 4 {
		t.Fatalf("%v with %d clients", err, len(all))
	}
	if err := errors.Join(g.Close(), (*reopeningGrants)(nil).Close()); err != nil || !all[3].closed.Load() {
		t.Fatal(err)
	}
}

// Reads at the same time share one new client, and none is closed under a read.
func TestReopeningGrantsTogether(t *testing.T) {
	var clients atomic.Int32
	g := &reopeningGrants{open: func() (grantClient, error) {
		clients.Add(1)
		return &scriptedGrants{t: t, err: coord.ErrUnavailable}, nil
	}}
	g.client, _ = g.open()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				if _, err := g.GetGrant(t.Context(), uuidN(7)); !errors.Is(err, coord.ErrUnavailable) {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if n := clients.Load(); n < 2 || n > 801 {
		t.Fatalf("%d clients", n)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
}

// takeoverOptions are the serve options of a daemon with the key and without an etcd.
func takeoverOptions() serveOptions {
	opts := retentionServeOptions
	opts.timeout, opts.etcdTimeout = 2*time.Second, 300*time.Millisecond
	return opts
}

// takeoverKeys sets the key and what it needs, with a client identity that can be loaded.
func takeoverKeys(t *testing.T, pki *etcdPKI, endpoints ...string) func(*Config) {
	ca, cert, key := pki.client(t)
	return func(c *Config) {
		withTakeover(t, c)
		c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = endpoints, ca, cert, key
	}
}

func notInstalled(t *testing.T, c Config) *admin.NotInstalled {
	t.Helper()
	r, err := admin.Call(t.Context(), filepath.Join(c.ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
	if err != nil {
		t.Fatal(err)
	}
	return r.ReplicationLag.NotInstalled
}

func awaitHeld(t *testing.T, c Config, what string, good func(*admin.NotInstalled) bool) {
	t.Helper()
	var last *admin.NotInstalled
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if last = notInstalled(t, c); good(last) {
			return
		}
	}
	t.Fatalf("%s: the status still says %+v", what, last)
}

const promisedHelper = "HOMELABFS_TAKEOVER_CONFIG"

// TestTakeoverPromisedHelper is the daemon that TestKilledAfterPromiseStartsHeld kills.
func TestTakeoverPromisedHelper(t *testing.T) {
	file := os.Getenv(promisedHelper)
	if file == "" {
		t.Skip("only a helper")
	}
	loaded, err := loadConfig(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewTextHandler(io.Discard, nil)), takeoverOptions())
	if err != nil {
		t.Fatal(err)
	}
	s := &serveCluster{t: t}
	for m, node := range strings.Split(os.Getenv(promisedHelper+"_NODES"), ",") {
		s.configs[m].NodeID, s.configs[m].AllOriginAuthority = node, loaded.AllOriginAuthority
	}
	s.serves[0] = serve
	soloAuthority(t, s, 0)
	if ok, err := serve.node.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	auth, _, err := normalnode.LoadAuthorityFile(loaded.AllOriginAuthority)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(auth)
	if err != nil {
		t.Fatal(err)
	}
	v := auth.Volumes[0]
	p := record.TransitionPromise{Transition: uuidN(90), PredecessorAuthority: hash, RegistryRevision: 1, Epoch: 5, Term: 5, Exclusions: []record.NormalRef{{
		Stream:   record.OriginStream{Cluster: auth.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: auth.Admitted[0], Journal: uuidN(6)},
		Sequence: 1, Creator: record.Launch{Node: auth.Admitted[0], Incarnation: uuidN(30)}, Kind: record.NormalCloseKind, SHA256: record.Hash{2}}}}
	if r, err := serve.node.Promises().Promise(t.Context(), auth, p, noGrants{}); err != nil || r.Outcome != promise.Accepted {
		t.Fatal(r, err)
	}
	if _, err := fmt.Fprintln(os.Stdout, "promised"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Minute) // the parent kills this process
}

// A daemon that is killed after it took a promise (C1) starts again: under no authority,
// without a right, and it says why. Without the key the start fails, as before.
func TestKilledAfterPromiseStartsHeld(t *testing.T) {
	s := newServeCluster(t)
	c := s.configs[0]
	takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t))(&c)
	writeAllOrigin(t, configName(c), c)
	s.configs[0] = c
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bin, "-test.run=^TestTakeoverPromisedHelper$")
	cmd.Env = append(os.Environ(), promisedHelper+"="+configName(c), promisedHelper+"_NODES="+strings.Join([]string{c.NodeID, s.configs[1].NodeID, s.configs[2].NodeID}, ","))
	cmd.Stderr = os.Stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, readErr := bufio.NewReader(pipe).ReadString('\n')
	killed := cmd.Process.Kill()
	_ = cmd.Wait()
	if killed != nil || line != "promised\n" {
		t.Fatalf("the daemon said %q: %v, %v", line, readErr, killed)
	}

	// Its socket stays until a person removes it, as ever.
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	if serve, err := startReplicationServe(t.Context(), loaded, quiet, takeoverOptions()); err == nil || serve != nil || !strings.Contains(err.Error(), "existing admin socket path preserved") {
		t.Fatalf("over the socket of a killed daemon: %v", err)
	}
	if err := os.Remove(filepath.Join(c.ControlDir, serveAdminSocket)); err != nil {
		t.Fatal(err)
	}

	off := c
	off.AllOriginTakeover = false
	writeAllOrigin(t, configName(c), off)
	if loaded, err = loadConfig(t.Context(), configName(c)); err != nil {
		t.Fatal(err)
	}
	if serve, err := startReplicationServe(t.Context(), loaded, quiet, takeoverOptions()); !errors.Is(err, promise.ErrClosed) || serve != nil {
		t.Fatalf("without the key: %v", err)
	}

	opts := takeoverOptions()
	opts.grants = nil // now the real client, and nobody listens
	serve, stop := runSolo(t, s, 0, opts, func(*Config) {})
	awaitHeld(t, c, "etcd away", func(h *admin.NotInstalled) bool {
		return h != nil && h.Reason == normalnode.HeldClosed && h.Floor == normalnode.FloorWaiting && h.WaitingSince != "" && h.LastError != "" && strings.Contains(h.Error, "below floor 5")
	})
	id := serve.node.Identity()
	r := serve.node.Replication()
	if r.Installed() || r.Ready() == nil || r.Authorizer().Permitted(record.Launch{Node: id.Node, Incarnation: id.Incarnation}) != 0 || len(r.DialPeers()) != 0 {
		t.Fatal("a held daemon has rights")
	}
	if _, err := r.Authorizer().Advertise(); err == nil {
		t.Fatal("a held daemon offers something")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	_, stop = runSolo(t, s, 0, takeoverOptions(), func(*Config) {}) // etcd answers
	awaitHeld(t, c, "etcd back", func(h *admin.NotInstalled) bool {
		return h != nil && h.Reason == normalnode.HeldClosed && h.Floor == normalnode.FloorComplete && h.WaitingSince == "" && h.LastError == ""
	})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// Without the key a start leaves exactly what a start with it leaves, but for the directory
// of the answers, and its status has no word of all this.
func TestTakeoverStartWritesOnlyItsDirectory(t *testing.T) {
	left := map[bool][]string{}
	for _, on := range []bool{false, true} {
		s := newServeCluster(t)
		set := takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t))
		serve, stop := runSolo(t, s, 0, takeoverOptions(), func(c *Config) { set(c); c.AllOriginTakeover = on })
		if got := serve.reopening != nil; got != on || (serve.grants != nil) == on {
			t.Fatalf("key %v: reopening %v, grants %v", on, serve.reopening, serve.grants)
		}
		reply, err := admin.Call(t.Context(), filepath.Join(s.configs[0].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
		if on != (err == nil && reply.ReplicationLag.NotInstalled != nil && reply.ReplicationLag.Takeover != nil && reply.ReplicationLag.NotInstalled.Needs != "") {
			t.Fatalf("key %v: %+v, %v", on, reply, err)
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		for _, name := range listing(t, s.configs[0].ControlDir) {
			for part := range strings.SplitSeq(name, "/") { // each start has an ID of its own
				// also the start's file in the birth record of the journal (birth.go)
				if id, err := fsapi.ParseUUID(strings.TrimPrefix(strings.TrimSuffix(part, filepath.Ext(part)), tornwitness.BirthLaunch)); err == nil {
					name = strings.ReplaceAll(name, id.String(), "ID")
				}
				if strings.HasPrefix(part, tornwitness.BirthSince) { // and the time of each record's file
					name = strings.ReplaceAll(name, part, tornwitness.BirthSince+"TIME")
				}
			}
			left[on] = append(left[on], name)
		}
	}
	if slices.Contains(left[false], participant.Directory) {
		t.Fatalf("without the key: %v", left[false])
	}
	with := slices.DeleteFunc(slices.Clone(left[true]), func(name string) bool { return name == participant.Directory })
	if len(with) == len(left[true]) || !slices.Equal(with, left[false]) {
		t.Fatalf("with the key\n%v\nwithout\n%v", left[true], left[false])
	}
}
