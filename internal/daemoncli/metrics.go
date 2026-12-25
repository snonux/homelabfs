package daemoncli

// The metrics key (task p15; docs/spec/Observability-daemon-wiring.md), off
// by default. With it the daemon's admin socket answers the read-only
// "metrics" operation from a snapshot that one sampler goroutine publishes,
// so a scrape takes no journal, closure or view lock and waits for no
// filesystem work. Two ages say whether that snapshot means anything. If
// the sampler itself is stuck, homelabfs_snapshot_age_seconds grows. The
// single-node service's state never blocks the sampler: a worker hung on
// storage leaves a fresh snapshot that still says SERVING, and only
// homelabfs_operation_age_seconds, read at the scrape from one atomic,
// grows. Without the key there is no sampler and "metrics" stays an
// unrecognized operation, denied and audited. There is no network listener
// in either case.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal"
	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/metrics"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// metricsSamplePeriod spaces the samples; tests shorten it.
var metricsSamplePeriod = metrics.SnapshotMaxAge / 3

// errMetricsOff refuses the client commands without the key.
var errMetricsOff = errors.New("metrics is not set in the configuration (the metrics operation is off by default)")

// checkMetricsKey refuses the key where no admin socket could answer it.
func checkMetricsKey(c Config) error {
	if c.Metrics && c.AllOrigin && !c.AllOriginAdmin {
		return fmt.Errorf("metrics with all_origin requires all_origin_admin")
	}
	return nil
}

// metricsSample is one immutable published snapshot. at precedes the
// collection, so its age is never understated.
type metricsSample struct {
	at    time.Time
	input metrics.VolumeInput
}

type metricsSampler struct {
	collect func(context.Context) (metrics.VolumeInput, error)
	now     func() time.Time
	// operation is the volume worker's OperationAge, or nil without one.
	operation func() time.Duration
	latest    atomic.Pointer[metricsSample]

	mu    sync.Mutex // guards drops: concurrent scrapes, never the sampler
	drops metrics.Drops

	cancel context.CancelFunc
	done   chan struct{}
}

// serveMetrics starts the sampler and sets config.Metrics when the key is
// set; otherwise it returns nil and changes nothing. config.Status must be
// set; exactly one of node (replication-serve) and local (the single-node
// daemon) is set. The caller closes the sampler after the admin server and
// before the observed service.
func serveMetrics(c Config, config *admin.Config, node *normalnode.Node, local *localService) *metricsSampler {
	if !c.Metrics {
		return nil
	}
	volume, _ := fsapi.ParseUUID(c.VolumeID) // checked by loadConfig
	status := config.Status
	m := &metricsSampler{now: time.Now, done: make(chan struct{}), collect: func(ctx context.Context) (metrics.VolumeInput, error) {
		in := metrics.VolumeInput{Volume: volume, Build: metrics.BuildInfo{Version: internal.Version, GoVersion: runtime.Version()}}
		st, err := status(ctx)
		if err != nil {
			return in, err
		}
		in.Admin = &st
		if node != nil {
			o := node.MetricsObservation(volume)
			in.Origins, in.Recovery, in.ServingAdmitted = o.Origins, o.Recovery, o.ServingAdmitted
			if l := o.JournalsLeft; l != nil {
				in.JournalsLeft = &metrics.JournalsLeft{Streams: l.Streams, CheckpointRoom: l.CheckpointRoom}
			}
		}
		if local != nil && local.frontend != nil {
			serving := local.frontend()
			in.FrontendServing = &serving
		}
		if local != nil && local.guestRefused != nil {
			refused := local.guestRefused()
			in.GuestRefused = &refused
		}
		if local != nil {
			in.Usage = local.self.usage()
		}
		return in, nil
	}}
	if local != nil {
		m.operation = local.service.OperationAge
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.sample(ctx)
	config.Metrics = m.reply
	go m.run(ctx, metricsSamplePeriod)
	return m
}

func (m *metricsSampler) run(ctx context.Context, period time.Duration) {
	defer close(m.done)
	t := time.NewTicker(period)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.sample(ctx)
		}
	}
}

// sample publishes a new snapshot; a failed collection keeps the last one,
// which then ages.
func (m *metricsSampler) sample(ctx context.Context) {
	at := m.now()
	if in, err := m.collect(ctx); err == nil {
		m.latest.Store(&metricsSample{at: at, input: in})
	}
}

// reply is the admin.Config.Metrics hook.
func (m *metricsSampler) reply(ctx context.Context) ([]byte, error) {
	s := m.latest.Load()
	if s == nil {
		return nil, errors.New("no metrics snapshot yet")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	in, age := s.input, m.now().Sub(s.at)
	in.SnapshotAge = &age
	if m.operation != nil {
		operation := m.operation()
		in.OperationAge = &operation
	}
	m.mu.Lock()
	text, err := metrics.Exposition(in, &m.drops, metrics.Config{})
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return metrics.EncodeAdminReply(text)
}

// close stops the sampler and waits, without a bound, for a collection in
// progress: giving up would let it read a service that is being closed. A nil
// sampler (no key) closes as a no-op.
func (m *metricsSampler) close() {
	if m != nil {
		m.cancel()
		<-m.done
	}
}

// metricsSocket is the admin socket that answers for c's volume.
func metricsSocket(c Config) string {
	if c.AllOrigin {
		return filepath.Join(c.ControlDir, serveAdminSocket)
	}
	return socketPath(c)
}

// loadMetricsConfig loads the configuration of a client command as status
// does, without touching the volume or the mount.
func loadMetricsConfig(ctx context.Context, name string) (Config, error) {
	c, err := withSockets(loadStatusConfig(ctx, name))
	if err != nil {
		return c, err
	}
	if !c.Metrics {
		return c, errMetricsOff
	}
	return c, checkNode(c)
}

// scrape asks the daemon for its volume's exposition.
func scrape(ctx context.Context, c Config) ([]byte, error) {
	raw, err := admin.CallMetrics(ctx, metricsSocket(c))
	if err != nil {
		return nil, err
	}
	text, err := metrics.DecodeAdminReply(raw)
	return []byte(text), err
}

// runMetrics is "metrics --config FILE --textfile DIR": the textfile bridge.
// It replaces the node's file also when the scrape failed or was rejected
// (scrape_success 0 and no daemon samples) and then reports the failure.
func runMetrics(ctx context.Context, args []string, stderr io.Writer) error {
	f := flag.NewFlagSet("metrics", flag.ContinueOnError)
	f.SetOutput(stderr)
	config := f.String("config", "", "private version 1 JSON configuration file with metrics set")
	dir := f.String("textfile", "", "existing node_exporter textfile collector directory")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || *dir == "" || f.NArg() != 0 {
		return fmt.Errorf("metrics requires --config FILE, --textfile DIR and no positional arguments")
	}
	c, err := loadMetricsConfig(ctx, *config)
	if err != nil {
		return err
	}
	// Compared before any lookup: a path in the mount must not be touched.
	trees := []string{c.ControlDir, c.VolumeDir, c.Mountpoint}
	if c.NFSCSI != "" {
		csi, _, err := loadCSI(c)
		if err != nil {
			return err
		}
		trees = append(trees, csi.Dir)
	}
	for _, own := range trees {
		if clean := filepath.Clean(*dir); containsPath(own, clean) || containsPath(clean, own) {
			return fmt.Errorf("the textfile directory overlaps %s", own)
		}
	}
	if err := checkPath(*dir, false); err != nil {
		return err
	}
	node, _ := fsapi.ParseUUID(c.NodeID)     // checked by loadConfig
	volume, _ := fsapi.ParseUUID(c.VolumeID) // likewise
	text, err := scrape(ctx, c)
	if ctx.Err() != nil {
		return ctx.Err() // interrupted: says nothing about the daemon
	}
	body, rejected, err := metrics.Merge(node, []metrics.Reply{{Volume: volume, Exposition: text, Err: err}}, time.Now())
	if err != nil {
		return err
	}
	if err := metrics.WriteTextfile(*dir, node, body); err != nil {
		return err
	}
	for _, r := range rejected {
		return fmt.Errorf("metrics of volume %s: %s", r.Volume, r.Reason)
	}
	return nil
}

// runHealth is "health --config FILE [--probe live|ready]": it prints both
// conditions and fails when the probed one does not hold. A liveness probe
// must use live: killing a daemon because it is not ready destroys useful
// state (docs/Recovery.md).
func runHealth(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("health", flag.ContinueOnError)
	f.SetOutput(stderr)
	config := f.String("config", "", "private version 1 JSON configuration file with metrics set")
	probe := f.String("probe", "live", "live or ready")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || f.NArg() != 0 || (*probe != "live" && *probe != "ready") {
		return fmt.Errorf("health requires --config FILE, --probe live or ready and no positional arguments")
	}
	c, err := loadMetricsConfig(ctx, *config)
	if err != nil {
		return err
	}
	volume, _ := fsapi.ParseUUID(c.VolumeID) // checked by loadConfig
	health := metrics.Health{Reason: "no answer"}
	text, probeErr := scrape(ctx, c)
	if probeErr == nil {
		health, probeErr = metrics.Probe(text, volume)
	}
	if err := json.NewEncoder(output).Encode(health); err != nil {
		return err
	}
	if probeErr != nil {
		return fmt.Errorf("not live: %w", probeErr)
	}
	if *probe == "ready" && !health.Ready {
		return fmt.Errorf("not ready: %s", health.Reason)
	}
	return nil
}
