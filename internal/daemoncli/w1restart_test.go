package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/vfs"
)

// restartSolo is startSolo with its log kept and --restart as given.
func restartSolo(t *testing.T, s *serveCluster, m int, restart bool, set func(*Config)) (*replicationServe, *syncBuffer) {
	t.Helper()
	c := s.configs[m]
	set(&c)
	writeAllOrigin(t, configName(c), c)
	s.configs[m] = c
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		t.Fatal(err)
	}
	log := &syncBuffer{}
	opts := defaultServeOptions
	opts.restart = restart
	serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewJSONHandler(log, nil)), opts)
	if err != nil {
		t.Fatal(err)
	}
	s.serves[m] = serve
	t.Cleanup(func() { closeSolo(t, serve) })
	return serve, log
}

// earlierLifetime starts daemon m once with set, installs soloAuthority
// (naming this lifetime as A) and closes it: the next start of m is a
// restart of that A. It returns the closed lifetime's launch and journal.
func earlierLifetime(t *testing.T, s *serveCluster, m int, restart bool, set func(*Config)) (record.Launch, fsapi.UUID) {
	t.Helper()
	serve, _ := restartSolo(t, s, m, restart, set)
	soloAuthority(t, s, m)
	if installed, err := serve.node.InstallAuthority(); !installed || err != nil {
		t.Fatalf("install: %v %v", installed, err)
	}
	id := serve.node.Identity()
	journal := serve.roles.Journal
	closeSolo(t, serve)
	return record.Launch{Node: id.Node, Incarnation: id.Incarnation}, journal
}

func restartKeys(c *Config) { c.AllOriginReadiness, c.AllOriginAdmin = true, true }

// --restart needs all_origin_readiness: without it the start is refused
// before anything is built, and so is a configuration without all_origin
// (as without the flag).
func TestServeRestartFlagRefusals(t *testing.T) {
	s := newServeCluster(t)
	loaded, err := loadConfig(t.Context(), configName(s.configs[0]))
	if err != nil {
		t.Fatal(err)
	}
	opts := defaultServeOptions
	opts.restart = true
	if serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewJSONHandler(io.Discard, nil)), opts); err == nil || !strings.Contains(err.Error(), "--restart requires all_origin_readiness") {
		if serve != nil {
			closeSolo(t, serve)
		}
		t.Fatalf("--restart without readiness: %v", err)
	}
	if entries, err := os.ReadDir(s.configs[0].ControlDir); err != nil || len(entries) != 1 || entries[0].Name() != "node.json" {
		t.Fatalf("a refused start built something: %v %v", entries, err)
	}
	loaded.AllOrigin = false
	if _, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewJSONHandler(io.Discard, nil)), opts); err == nil {
		t.Fatal("--restart without all_origin")
	}
	var stderr strings.Builder
	if err := runReplicationServe(t.Context(), []string{"--config", configName(s.configs[0]), "--restart"}, &stderr); err == nil || !strings.Contains(err.Error(), "--restart requires all_origin_readiness") {
		t.Fatalf("the flag is not parsed into the start: %v", err)
	}
}

// A restarted A runs one restart pass at start: by Takeover G-12 it
// reports WAITING(sequencer-transition) at STARTING through the gate (read
// over the admin socket), builds no restart machine and never opens the
// gate. The stream lister (for the deferred 7r3 path) sees only the earlier
// lifetime's stream, not this lifetime's journal.
func TestServeRestartFlagReportsTransitionHold(t *testing.T) {
	s := newServeCluster(t)
	first, log := restartSolo(t, s, 0, true, restartKeys)
	if _, known := first.node.Readiness().Status(uuidN(12)); known || !strings.Contains(log.String(), "nothing to restart") {
		t.Fatalf("first start reported a restart status: %s", log.String())
	}
	soloAuthority(t, s, 0)
	if installed, err := first.node.InstallAuthority(); !installed || err != nil {
		t.Fatalf("install: %v %v", installed, err)
	}
	previous, journal := record.Launch{Node: first.node.Identity().Node, Incarnation: first.node.Identity().Incarnation}, first.roles.Journal
	closeSolo(t, first)
	// The earlier lifetime's stream directory, as its origin would leave it.
	auth, ok, err := normalnode.LoadAuthorityFile(s.configs[0].AllOriginAuthority)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	v := auth.Volumes[0]
	stream := record.OriginStream{Cluster: auth.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: previous.Node, Journal: journal}
	if err := os.MkdirAll(filepath.Join(s.configs[0].ControlDir, "normal-journal", segment.OriginDirectory(stream)), 0o700); err != nil {
		t.Fatal(err)
	}

	serve, log := restartSolo(t, s, 0, true, restartKeys)
	want := recovery.Status{Closure: auth.Closure, Phase: recovery.Starting, Hold: recovery.Waiting, Reason: recovery.ReasonSequencer}
	if got, known := serve.node.Readiness().Status(auth.Closure); !known || got != want {
		t.Fatalf("restart status %+v %v, want %+v; log:\n%s", got, known, want, log.String())
	}
	if err := serve.node.Replication().Ready(); !errors.Is(err, normalnode.ErrNotReady) {
		t.Fatalf("restart opened the gate: %v", err)
	}
	r, err := admin.Call(t.Context(), filepath.Join(s.configs[0].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "readiness"})
	if err != nil || r.Readiness == nil || len(r.Readiness.Closures) != 1 {
		t.Fatalf("readiness over the socket: %+v %v", r, err)
	}
	if c := r.Readiness.Closures[0]; c.Phase != "STARTING" || c.Hold != "WAITING" || c.WaitReason != recovery.ReasonSequencer || c.ServingReady || c.State != "RECOVERING" {
		t.Fatalf("readiness row %+v", c)
	}
	// The lister: the earlier stream only, never this lifetime's journal.
	backend, err := vfs.NewOS(t.Context(), filepath.Join(s.configs[0].ControlDir, "normal-journal"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = backend.Close() })
	current := stream
	current.Journal = serve.roles.Journal
	if err := os.MkdirAll(filepath.Join(s.configs[0].ControlDir, "normal-journal", segment.OriginDirectory(current)), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := normalnode.EarlierStreams(t.Context(), backend, auth, previous.Node, serve.roles.Journal)
	if err != nil || len(got) != 1 || got[0] != stream {
		t.Fatalf("earlier streams %v %v, want %v", got, err, stream)
	}
	// A name that is not a journal UUID refuses (fail closed).
	bad := filepath.Join(s.configs[0].ControlDir, "normal-journal", path.Dir(segment.OriginDirectory(stream)), "not-a-journal")
	if err := os.Mkdir(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := normalnode.EarlierStreams(t.Context(), backend, auth, previous.Node, serve.roles.Journal); err == nil {
		t.Fatal("a foreign name was taken as a stream")
	}
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	// A symlink or a plain file under a journal name refuses: only real
	// directories are streams, so the current journal cannot be listed
	// under another name.
	journals := filepath.Join(s.configs[0].ControlDir, "normal-journal", path.Dir(segment.OriginDirectory(stream)))
	alias := filepath.Join(journals, uuidN(77).String())
	if err := os.Symlink(filepath.Join(journals, current.Journal.String()), alias); err != nil {
		t.Fatal(err)
	}
	if _, err := normalnode.EarlierStreams(t.Context(), backend, auth, previous.Node, serve.roles.Journal); err == nil {
		t.Fatal("a symlink was taken as a stream")
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alias, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := normalnode.EarlierStreams(t.Context(), backend, auth, previous.Node, serve.roles.Journal); err == nil {
		t.Fatal("a plain file was taken as a stream")
	}
}

// A plain origin (neither A nor B) would run the 7r3 machine, but the
// daemon does not know its immediate predecessor launch: the pass logs that
// there is nothing to restart, asks no collaborator and reports no status.
func TestServeRestartFlagPlainOriginDeferred(t *testing.T) {
	s := newServeCluster(t)
	first, _ := restartSolo(t, s, 0, true, restartKeys) // an earlier lifetime of daemon 0
	closeSolo(t, first)
	installPlainOrigin(t, s)
	serve, log := restartSolo(t, s, 0, true, restartKeys)
	if _, _, ok := serve.node.Replication().InstalledAuthority(); !ok {
		t.Fatal("authority not installed")
	}
	if st := serve.node.Readiness().Statuses(); len(st) != 0 || !strings.Contains(log.String(), "nothing to restart") ||
		!strings.Contains(log.String(), "predecessor launch is not known") {
		t.Fatalf("statuses %+v; log:\n%s", st, log.String())
	}
}

// Default path (task 355): without --restart no pass runs, even on a gated
// restart of A with an earlier stream (no transition hold is reported); the gate stays empty, as before the
// flag existed, and the default options leave it off.
// TestW1KeysAbsentChangeNothing and TestNFSKeysAbsentChangeNothing cover
// the rest of the default path unchanged (no configuration key is added).
func TestServeRestartFlagAbsentRunsNothing(t *testing.T) {
	if defaultServeOptions.restart {
		t.Fatal("--restart on by default")
	}
	s := newServeCluster(t)
	gated := func(c *Config) { c.AllOriginReadiness = true }
	previous, journal := earlierLifetime(t, s, 0, false, gated)
	auth, _, err := normalnode.LoadAuthorityFile(s.configs[0].AllOriginAuthority)
	if err != nil {
		t.Fatal(err)
	}
	v := auth.Volumes[0]
	stream := record.OriginStream{Cluster: auth.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: previous.Node, Journal: journal}
	if err := os.MkdirAll(filepath.Join(s.configs[0].ControlDir, "normal-journal", segment.OriginDirectory(stream)), 0o700); err != nil {
		t.Fatal(err)
	}
	serve, log := restartSolo(t, s, 0, false, gated)
	if st := serve.node.Readiness().Statuses(); len(st) != 0 || strings.Contains(log.String(), "restart driver") {
		t.Fatalf("a pass ran without the key: %+v; log:\n%s", st, log.String())
	}
	// The same restart with the flag reports (the flag is what runs it).
	closeSolo(t, serve)
	serve, _ = restartSolo(t, s, 0, true, gated)
	if st, known := serve.node.Readiness().Status(auth.Closure); !known || st.Reason != recovery.ReasonSequencer {
		t.Fatalf("the flag ran no pass: %+v", st)
	}
}

// The daemon collaborators fail closed: the predecessor is never known, no
// revocation, no local proof, every later step refused, and only the
// EXCLUDING intent admitted.
func TestDaemonRestartCollaboratorsFailClosed(t *testing.T) {
	ctx := context.Background()
	c := daemonRestart(nil, fsapi.UUID{})
	if l, known, err := c.Previous(ctx); known || err != nil || l != (record.Launch{}) {
		t.Fatalf("predecessor: %v %v %v", l, known, err)
	}
	if l, err := c.Excluder.Revoke(ctx, []record.UUID{uuidN(1)}); l != nil || err != nil {
		t.Fatalf("revoke: %v %v", l, err)
	}
	if _, ok, err := c.Excluder.Local(ctx); ok || err != nil {
		t.Fatalf("local: %v %v", ok, err)
	}
	if _, err := c.Discovery.Discover(ctx); !errors.Is(err, errRestartNotWired) {
		t.Fatal(err)
	}
	if _, err := c.Disk.Scan(ctx, record.OriginStream{}); !errors.Is(err, errRestartNotWired) {
		t.Fatal(err)
	}
	if err := c.Disk.Release(ctx, record.OriginStream{}, record.TornTail{}); !errors.Is(err, errRestartNotWired) {
		t.Fatal(err)
	}
	if _, err := c.Disk.Append(ctx, record.OriginStream{}, nil); !errors.Is(err, errRestartNotWired) {
		t.Fatal(err)
	}
	if _, err := c.Sequencer.Reconcile(ctx, recovery.Submission{}); !errors.Is(err, errRestartNotWired) {
		t.Fatal(err)
	}
	if err := c.Frontend.Register(ctx, record.Launch{}); !errors.Is(err, errRestartNotWired) {
		t.Fatal(err)
	}
	if err := c.Store.Intent(ctx, uuidN(12), recovery.Excluding); err != nil {
		t.Fatal(err)
	}
	for _, p := range []recovery.Phase{recovery.Starting, recovery.LocalVerify, recovery.Discovering, recovery.Reconciling, recovery.Installing, recovery.Serving} {
		if err := c.Store.Intent(ctx, uuidN(12), p); !errors.Is(err, errRestartNotWired) {
			t.Fatalf("intent %v admitted: %v", p, err)
		}
	}
}

func installPlainOrigin(t *testing.T, s *serveCluster) record.NormalAuthority {
	t.Helper()
	var ids []fsapi.UUID
	for _, c := range s.configs {
		id, err := fsapi.ParseUUID(c.NodeID)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	sorted := sortedIDs(slices.Clone(ids)...) // sortedIDs sorts in place
	auth := record.NormalAuthority{Cluster: uuidN(1), Registry: uuidN(10), RegistryRevision: 1, RecoveryGeneration: uuidN(11), Closure: uuidN(12), ManifestVersion: 1, Admitted: sorted,
		Volumes:   []record.NormalVolume{{Volume: uuidN(7), Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Replicas: sorted}},
		Sequencer: record.Launch{Node: ids[1], Incarnation: uuidN(41)}, OwnerPartner: record.Launch{Node: ids[2], Incarnation: uuidN(42)}, FenceLineage: []record.Hash{{1}}}
	if err := normalnode.InstallAuthorityFile(s.configs[0].AllOriginAuthority, auth); err != nil {
		t.Fatal(err)
	}

	return auth
}

func TestServeRestartOrderedExclusion(t *testing.T) {
	s := newServeCluster(t)
	c := s.configs[0]
	restartKeys(&c)
	writeAllOrigin(t, configName(c), c)
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		t.Fatal(err)
	}
	start := func() *replicationServe {
		opts := defaultServeOptions
		opts.restart, opts.orderLaunches = true, true
		serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewJSONHandler(io.Discard, nil)), opts)
		if err != nil {
			t.Fatal(err)
		}
		return serve
	}
	first := start()
	prev := first.node.Identity()
	journal := first.roles.Journal
	closeSolo(t, first)
	a := installPlainOrigin(t, s)
	v := a.Volumes[0]
	stream := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: prev.Node, Journal: journal}
	if err := os.MkdirAll(filepath.Join(c.ControlDir, "normal-journal", segment.OriginDirectory(stream)), 0700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		serve := start()
		if p, known, err := serve.node.PreviousLaunch(t.Context()); err != nil || !known || p != (record.Launch{Node: prev.Node, Incarnation: prev.Incarnation}) {
			t.Errorf("previous %v %v %v", p, known, err)
		}
		st, ok := serve.node.Readiness().Status(a.Closure)
		if !ok || st.Hold != recovery.Waiting || st.Reason != recovery.ReasonExclusion || st.Phase != recovery.Excluding {
			t.Errorf("restart failed to reach exclusion hold: %+v", st)
		}
		if err := serve.node.Replication().Ready(); !errors.Is(err, normalnode.ErrNotReady) {
			t.Errorf("gate opened: %v", err)
		}
		checkExclusionRecord(t, c.ControlDir, a, prev.Incarnation, serve.node.Identity().Incarnation, prev.Node)
		prev = serve.node.Identity()
		closeSolo(t, serve)
	}
}

func TestRestartInventoryWaitsForExclusion(t *testing.T) {
	// No journal was ever opened. Even without stream directories, C must
	// ask for exclusion before trying to list the previous lifetime's disk.
	s := newServeCluster(t)
	c := s.configs[0]
	restartKeys(&c)
	writeAllOrigin(t, configName(c), c)
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		t.Fatal(err)
	}
	opts := defaultServeOptions
	opts.restart, opts.orderLaunches = true, true
	start := func() *replicationServe {
		service, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewJSONHandler(io.Discard, nil)), opts)
		if err != nil {
			t.Fatal(err)
		}
		return service
	}
	closeSolo(t, start())
	a := installPlainOrigin(t, s)
	service := start()
	defer closeSolo(t, service)
	if st, known := service.node.Readiness().Status(a.Closure); !known || st.Reason != recovery.ReasonExclusion || st.Hold != recovery.Waiting || st.RecoveryReady {
		t.Fatalf("missing exclusion hold on a fresh journal: %+v", st)
	}
}

func checkExclusionRecord(t *testing.T, dir string, a record.NormalAuthority, prev, current, node fsapi.UUID) {
	t.Helper()
	name := filepath.Join(dir, "restart-excluding-v1-"+current.String()+"-"+a.Closure.String()+".json")
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"cluster": a.Cluster.String(), "node": node.String(), "previous": prev.String(), "successor": current.String(), "closure": a.Closure.String(), "authority": fmt.Sprintf("%x", hash[:]), "phase": "EXCLUDING", "format": "1"}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %q, want %q", key, got[key], value)
		}
	}
	if _, err := fsapi.ParseUUID(got["attempt"]); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want)+1 {
		t.Fatalf("unexpected intent %s", raw)
	}
}
