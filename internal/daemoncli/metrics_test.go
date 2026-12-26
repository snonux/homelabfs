package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/metrics"
	"git.buetow.org/homelabfs/internal/recovery"
)

// withRawKey rewrites the configuration file with one more key, as an
// operator would.
func withRawKey(t *testing.T, file, key string, value any) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m[key] = value
	if raw, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// textfileDir is an empty directory outside the daemon's own trees.
func textfileDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(shortBase(t), "textfile")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readTextfile(t *testing.T, dir string, c Config) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "homelabfs-"+c.NodeID+".prom"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func wantSample(t *testing.T, text, line string) {
	t.Helper()
	if !slices.Contains(strings.Split(text, "\n"), line) {
		t.Fatalf("missing %q in\n%s", line, text)
	}
}

func runCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := Run(t.Context(), args, &out, io.Discard)
	return out.String(), err
}

// fastSampler shortens the sampling period of one test.
func fastSampler(t *testing.T) {
	t.Helper()
	old := metricsSamplePeriod
	metricsSamplePeriod = 10 * time.Millisecond
	t.Cleanup(func() { metricsSamplePeriod = old })
}

// awaitCLI polls cond; the deadline only bounds a failure.
func awaitCLI(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out:", what)
		}
	}
}

// With the metrics key a real nfs-serve daemon answers the metrics
// operation: the bridge writes one node file and the health probes answer
// live and ready. A volume that fails for good turns BLOCKED and not ready
// while the daemon stays live. A stopped daemon fails both probes, and the
// bridge replaces the file with scrape_success 0 and none of its old samples.
func TestMetricsEndToEnd(t *testing.T) {
	withTestLoopback(t)
	fastSampler(t)
	sigs := withNFSSignals(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	withRawKey(t, file, "metrics", true)
	_, stop := startNFSServe(t, file)
	dir := textfileDir(t)
	if out, err := runCLI(t, "metrics", "--config", file, "--textfile", dir); err != nil {
		t.Fatalf("metrics: %v %s", err, out)
	}
	text := readTextfile(t, dir, c)
	labels := `node="` + c.NodeID + `",volume="` + c.VolumeID + `"`
	wantSample(t, text, `homelabfs_up{`+labels+`} 1`)
	wantSample(t, text, `homelabfs_scrape_success{`+labels+`} 1`)
	wantSample(t, text, `homelabfs_admin_state{admin_state="SERVING",`+labels+`} 1`)
	for _, absent := range []string{"homelabfs_readiness", "homelabfs_frontier", "homelabfs_retention", "homelabfs_placement", "homelabfs_operator_needed"} {
		if strings.Contains(text, "\n"+absent) {
			t.Fatalf("%s emitted without a source:\n%s", absent, text)
		}
	}
	if out, err := runCLI(t, "health", "--config", file, "--probe", "live"); err != nil || !strings.Contains(out, `"live":true`) {
		t.Fatalf("live: %v %s", err, out)
	}
	awaitCLI(t, "ready once a sample saw the open listener", func() bool {
		out, err := runCLI(t, "health", "--config", file, "--probe", "ready")
		return err == nil && strings.Contains(out, `"ready":true`)
	})

	sigs <- syscall.SIGUSR1
	awaitCLI(t, "a blocked volume is not ready", func() bool {
		out, err := runCLI(t, "health", "--config", file, "--probe", "ready")
		return err != nil && strings.Contains(out, `"ready":false`) && strings.Contains(out, "BLOCKED")
	})
	if _, err := runCLI(t, "health", "--config", file); err != nil {
		t.Fatalf("a blocked volume must stay live: %v", err)
	}

	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if out, err := runCLI(t, "health", "--config", file); err == nil || !strings.Contains(out, `"live":false`) {
		t.Fatalf("a stopped daemon is live: %v %s", err, out)
	}
	if _, err := runCLI(t, "metrics", "--config", file, "--textfile", dir); err == nil {
		t.Fatal("a failed scrape reported success")
	}
	text = readTextfile(t, dir, c)
	wantSample(t, text, `homelabfs_scrape_success{`+labels+`} 0`)
	if strings.Contains(text, "homelabfs_up{") || strings.Contains(text, "homelabfs_admin_state{") {
		t.Fatalf("samples of a stopped daemon survived:\n%s", text)
	}
}

// The key needs a socket to answer on: with all_origin it is refused
// without all_origin_admin.
func TestMetricsKeyNeedsAdminSocket(t *testing.T) {
	refusedConfigs(t, map[string]func(*Config){"without all_origin_admin": func(c *Config) { c.Metrics = true }})
}

// The client commands refuse a configuration without the key before they
// contact a daemon or write a file, and the bridge refuses a textfile
// directory that is relative, missing or overlaps the daemon's own trees.
func TestMetricsCommandsRefuse(t *testing.T) {
	c, file := nfsFixture(t, func(*Config) {})
	dir := textfileDir(t)
	for _, args := range [][]string{{"metrics", "--config", file, "--textfile", dir}, {"health", "--config", file}} {
		if _, err := runCLI(t, args...); !errors.Is(err, errMetricsOff) {
			t.Fatalf("%v without the key: %v", args, err)
		}
	}
	withRawKey(t, file, "metrics", true)
	for name, bad := range map[string]string{"relative": "textfile", "missing": filepath.Join(dir, "absent"), "control": c.ControlDir,
		"volume": filepath.Join(c.VolumeDir, "x"), "mount": c.Mountpoint, "ancestor": filepath.Dir(c.ControlDir)} {
		if _, err := runCLI(t, "metrics", "--config", file, "--textfile", bad); err == nil {
			t.Fatalf("%s textfile directory accepted", name)
		}
	}
	for _, args := range [][]string{{"metrics", "--config", file}, {"metrics", "--textfile", dir}, {"metrics", "--config", file, "--textfile", dir, "x"},
		{"health"}, {"health", "--config", file, "--probe", "other"}, {"health", "--config", file, "x"}} {
		if _, err := runCLI(t, args...); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}
	if got := listing(t, dir); len(got) != 0 {
		t.Fatalf("refused commands wrote %v", got)
	}
}

// The jail of the lab's NFS server has its run directory as root, and in it a
// link from the directory's path on the host back to that root. The
// configuration is found through the link; the textfile directory is refused
// there, with the component named, and taken by its own path. The lab's
// scripts rest on both (tools/lab/canary-watch.sh, canary-loadsteps.sh).
func TestMetricsTextfileThroughALink(t *testing.T) {
	withTestLoopback(t)
	fastSampler(t)
	withNFSSignals(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	withRawKey(t, file, "metrics", true)
	_, stop := startNFSServe(t, file)
	dir := textfileDir(t)
	link := filepath.Join(shortBase(t), "link")
	if err := os.Symlink(filepath.Dir(dir), link); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(shortBase(t), "link")
	if err := os.Symlink(filepath.Dir(file), config); err != nil {
		t.Fatal(err)
	}
	config = filepath.Join(config, filepath.Base(file))
	_, err := runCLI(t, "metrics", "--config", config, "--textfile", filepath.Join(link, "textfile"))
	if err == nil || !strings.Contains(err.Error(), "path component is not a real directory: "+link) {
		t.Fatalf("a textfile directory through a link: %v", err)
	}
	if got := listing(t, dir); len(got) != 0 {
		t.Fatalf("the refused command wrote %v", got)
	}
	if out, err := runCLI(t, "metrics", "--config", config, "--textfile", dir); err != nil {
		t.Fatalf("the directory's own path: %v %s", err, out)
	}
	if text := readTextfile(t, dir, c); !strings.Contains(text, "homelabfs_history_use{limit=\"operations\",") {
		t.Fatalf("no use of the history in the form that the lab's scripts read:\n%s", text)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// adminLifetime opens the volume and admin socket of file and returns the
// goroutines and files they hold, the control directory and the answer to
// the metrics operation, then closes both.
func adminLifetime(t *testing.T, file string) (goroutines, files int, listed []string, answer error) {
	t.Helper()
	c, err := loadConfig(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	g0, f0 := stableGoroutines(), stableFDs(t)
	local, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	a, err := startAdmin(t.Context(), c, local, nil)
	if err != nil {
		t.Fatal(err)
	}
	goroutines, files = stableGoroutines()-g0, len(stableFDs(t))-len(f0)
	_, answer = admin.CallMetrics(t.Context(), socketPath(c))
	listed = listing(t, c.ControlDir)
	if err := errors.Join(a.close(), local.close()); err != nil {
		t.Fatal(err)
	}
	if g := settledGoroutines(g0); g != g0 {
		t.Fatalf("goroutines %d -> %d after close", g0, g)
	}
	return goroutines, files, listed, answer
}

// Default-path proof (task p15): without the key the daemon builds no
// sampler and "metrics" stays an unrecognized operation, denied and
// audited. The key adds exactly three goroutines, the sampler and the two that
// ask the disk (selfreport.go), and no file, socket or listener. (TestNFSKeysAbsentChangeNothing and TestW1KeysAbsentChangeNothing
// pin the rest of the default path.)
func TestMetricsKeyAbsentChangesNothing(t *testing.T) {
	if !ownProcess(t) {
		return
	}
	c, file := nfsFixture(t, func(*Config) {})
	raw, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(raw), "metrics") {
		t.Fatalf("default configuration names metrics: %v %s", err, raw)
	}
	config := admin.Config{}
	if s := serveMetrics(c, &config, nil, nil); s != nil || config.Metrics != nil {
		t.Fatal("sampler or hook built without the key")
	}
	gOff, fOff, listOff, answer := adminLifetime(t, file)
	if answer == nil || !strings.Contains(answer.Error(), "control denied or unsupported") {
		t.Fatalf("metrics answered without the key: %v", answer)
	}
	audit, err := os.ReadFile(filepath.Join(c.ControlDir, "admin-"+c.VolumeID+".audit.jsonl"))
	if err != nil || !strings.Contains(string(audit), `"operation":"metrics","enabled":false,"outcome":"denied"`) {
		t.Fatalf("audit: %v %s", err, audit)
	}
	withRawKey(t, file, "metrics", true)
	gOn, fOn, listOn, answer := adminLifetime(t, file)
	if answer != nil {
		t.Fatalf("metrics with the key: %v", answer)
	}
	if gOn != gOff+3 || fOn != fOff || !slices.Equal(listOn, listOff) {
		t.Fatalf("goroutines %d -> %d (want +3), files %d -> %d, control directory %v -> %v", gOff, gOn, fOff, fOn, listOff, listOn)
	}
}

// replication-serve answers on its own admin socket. Without the readiness
// gate readiness is absent (unknown, never 0 or 1). With it, a node without
// an authority, and one whose closure reported nothing, reads serving_ready
// 0 and names no phase or hold. Neither is ready; both are live. A closure
// that reports SERVING under the installed authority is ready, and a
// replaced authority withdraws it.
func TestMetricsReplicationServe(t *testing.T) {
	for _, gated := range []bool{false, true} {
		s := newServeCluster(t)
		serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) { c.AllOriginAdmin, c.AllOriginReadiness, c.Metrics = true, gated, true })
		c, file, dir := s.configs[0], configName(s.configs[0]), textfileDir(t)
		check := func(when string, ready bool) {
			t.Helper()
			serve.admin.metrics.sample(t.Context())
			if _, err := runCLI(t, "metrics", "--config", file, "--textfile", dir); err != nil {
				t.Fatal(when, err)
			}
			text, value := readTextfile(t, dir, c), "0"
			if ready {
				value = "1"
			}
			if got := strings.Contains(text, "homelabfs_readiness{"); got != gated {
				t.Fatalf("%s: gated %v, readiness emitted %v:\n%s", when, gated, got, text)
			}
			if gated {
				for _, condition := range []string{"serving_ready", "serving_admitted"} {
					wantSample(t, text, `homelabfs_readiness{condition="`+condition+`",node="`+c.NodeID+`",volume="`+c.VolumeID+`"} `+value)
				}
			}
			for _, claim := range []string{"homelabfs_restart_phase{", "homelabfs_restart_hold{", "homelabfs_operator_needed{"} {
				if strings.Contains(text, claim) != ready {
					t.Fatalf("%s: %s with ready %v:\n%s", when, claim, ready, text)
				}
			}
			if out, err := runCLI(t, "health", "--config", file, "--probe", "ready"); (err == nil) != ready {
				t.Fatalf("%s: ready: %v %s", when, err, out)
			}
			if out, err := runCLI(t, "health", "--config", file); err != nil {
				t.Fatalf("%s: not live: %v %s", when, err, out)
			}
		}
		check("no authority", false)
		soloAuthority(t, s, 0)
		if installed, err := serve.node.InstallAuthority(); !installed || err != nil {
			t.Fatal(installed, err)
		}
		check("installed, nothing reported", false)
		if gated {
			r := serve.node.Replication()
			closure, hash, _ := r.InstalledAuthority()
			if err := r.ReportReadiness(hash, recovery.Status{Closure: closure, Phase: recovery.Serving}); err != nil {
				t.Fatal(err)
			}
			check("serving", true)
			serve.node.Readiness().Forget(closure)
			check("status forgotten, as an install does", false)
			id, err := fsapi.ParseUUID(c.VolumeID)
			if err != nil {
				t.Fatal(err)
			}
			if o := serve.node.MetricsObservation(id); len(o.Origins) != 3 || o.Recovery == nil {
				t.Fatalf("observation %+v", o)
			}
			if o := serve.node.MetricsObservation(uuidN(99)); o.Origins != nil || o.Recovery == nil || o.Recovery.Readiness().ServingReady {
				t.Fatalf("observation of a volume outside the authority: %+v", o)
			}
		}
		closeSolo(t, serve)
	}
}

// A socket nobody answers on fails the scrape within its deadline and is
// reported in the file, never waited for: a hung daemon, then a crashed one
// that left its socket behind.
func TestMetricsHungDaemon(t *testing.T) {
	c, file := nfsFixture(t, func(*Config) {})
	withRawKey(t, file, "metrics", true)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath(c), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	if err := os.Chmod(socketPath(c), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := textfileDir(t)
	check := func(when string) {
		t.Helper()
		if _, err := runCLI(t, "metrics", "--config", file, "--textfile", dir); err == nil {
			t.Fatal(when, "scraped")
		}
		wantSample(t, readTextfile(t, dir, c), `homelabfs_scrape_success{node="`+c.NodeID+`",volume="`+c.VolumeID+`"} 0`)
	}
	check("hung daemon")
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	check("crashed daemon")
}

// A bridge interrupted during the scrape writes nothing: it learnt nothing
// about the daemon, so the last file stays and ages.
func TestMetricsInterruptedBridge(t *testing.T) {
	c, file := nfsFixture(t, func(*Config) {})
	withRawKey(t, file, "metrics", true)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath(c), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socketPath(c), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	accepted := make(chan error, 1)
	go func() {
		conn, err := l.Accept()
		cancel() // the scrape is in progress
		if err == nil {
			_, _ = io.Copy(io.Discard, conn) // until the bridge hangs up
			err = conn.Close()
		}
		accepted <- err
	}()
	dir := textfileDir(t)
	if err := Run(ctx, []string{"metrics", "--config", file, "--textfile", dir}, io.Discard, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := errors.Join(<-accepted, l.Close()); err != nil {
		t.Fatal(err)
	}
	if got := listing(t, dir); len(got) != 0 {
		t.Fatalf("wrote %v", got)
	}
}

// A stuck state reader (injected here: replication-serve's could wait for its
// lock, the single-node service's cannot, see TestMetricsHungWorker) never
// delays a scrape:concurrent scrapes are answered from the last snapshot, whose
// age grows until the ready probe refuses it. A failed collection keeps the
// last snapshot too, and before the first one a scrape fails.
func TestMetricsSamplerStuckReader(t *testing.T) {
	volume := uuidN(7)
	clock := time.Unix(1000, 0)
	entered, release := make(chan struct{}), make(chan struct{})
	fail, block := true, false
	m := &metricsSampler{now: func() time.Time { return clock }, collect: func(context.Context) (metrics.VolumeInput, error) {
		if block {
			close(entered)
			<-release
		}
		if fail {
			return metrics.VolumeInput{}, context.DeadlineExceeded
		}
		return metrics.VolumeInput{Volume: volume, ServingAdmitted: true, Recovery: &recovery.Status{Phase: recovery.Serving}}, nil
	}}
	m.sample(t.Context())
	if raw, err := m.reply(t.Context()); err == nil {
		t.Fatalf("answered without a snapshot: %s", raw)
	}
	fail = false
	m.sample(t.Context())
	fail = true
	clock = clock.Add(metrics.SnapshotMaxAge)
	m.sample(t.Context()) // fails: the first snapshot stays
	probe := func() metrics.Health {
		raw, err := m.reply(t.Context())
		if err != nil {
			t.Error(err)
			return metrics.Health{}
		}
		text, err := metrics.DecodeAdminReply(raw)
		if err != nil {
			t.Error(err)
		}
		h, err := metrics.Probe([]byte(text), volume)
		if err != nil {
			t.Error(err)
		}
		return h
	}
	if h := probe(); !h.Ready {
		t.Fatalf("at the age limit: %+v", h)
	}
	block = true
	stuck := make(chan struct{})
	go func() { defer close(stuck); m.sample(t.Context()) }()
	<-entered
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if h := probe(); !h.Live {
				t.Errorf("stuck reader: %+v", h)
			}
		})
	}
	wg.Wait()
	clock = clock.Add(time.Second)
	if h := probe(); !h.Live || h.Ready || h.Reason != "stale snapshot" {
		t.Fatalf("past the age limit: %+v", h)
	}
	close(release)
	<-stuck
}
