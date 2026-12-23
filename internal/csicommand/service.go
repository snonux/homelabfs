//go:build linux

package csicommand

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/metrics"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// Running calls get stopGrace to end. Then they are cancelled and get stopAbort.
// Both together are shorter than the unit's TimeoutStopSec.
var stopGrace, stopAbort = 40 * time.Second, 15 * time.Second

// mounts is the mount library: a *nodemount.Manager.
type mounts interface {
	csidriver.Mounts
	Close() error
}

// nodeParts are what the node service takes from outside; tests replace them.
type nodeParts struct {
	host   csidriver.Host
	boot   csirecord.ID
	filter func(host netip.Addr) func(context.Context) error
	open   func(nodemount.Config) (mounts, error)
	every  time.Duration // between two metrics files
	// ends of the credentials, by volume; "" is the one API's.
	ends map[string]time.Time
}

func openMounts(c nodemount.Config) (mounts, error) { return nodemount.Open(c) }

// serveNode is the node service. The mount library's lock on its directory comes
// first: a second driver stops there, before it touches the socket.
func serveNode(ctx context.Context, c nodeConfig, p nodeParts, log *slog.Logger) (err error) {
	kubelet, err := openDir(c.kubelet, false)
	if err != nil {
		return fmt.Errorf("kubelet's directory: %w", err)
	}
	if err := kubelet.Close(); err != nil {
		return err
	}
	records, intents, err := prepareState(c.state)
	if err != nil {
		return err
	}
	var waits csidriver.WaitMetrics
	m, err := p.open(nodemount.Config{StateDir: records, Server: c.address(), Export: csidriver.Export{Host: p.host}, Log: log, Observe: waits.Observe})
	if err != nil {
		return err
	}
	stuck := false
	defer func() {
		if !stuck { // otherwise a call still uses it, and the end of the process closes it
			err = errors.Join(err, m.Close())
		}
	}()
	node, err := csidriver.NewNode(csidriver.NodeConfig{Worker: c.worker, Boot: p.boot, Host: p.host, Mounts: m, StateDir: intents, KubeletDir: c.kubelet, GuestFilter: p.filter(c.address()), Log: log})
	if err != nil {
		return err
	}
	dir, err := openDir(filepath.Dir(c.socket), false)
	if err != nil {
		return err
	}
	if err := dir.Close(); err != nil {
		return err
	}
	var metricsDir *os.File
	if c.metrics != "" {
		// Root writes there, so nobody else may.
		if metricsDir, err = openDir(c.metrics, false); err != nil {
			return fmt.Errorf("metrics: %w", err)
		}
		defer func() { _ = metricsDir.Close() }()
	}
	l, err := listen(c.socket)
	if err != nil {
		return err
	}
	work, cancel := context.WithCancel(context.WithoutCancel(ctx)) // until the last call has ended
	var running sync.WaitGroup
	defer func() { cancel(); running.Wait() }()
	for volume, end := range p.ends {
		log := log
		if volume != "" {
			log = log.With("volume", volume)
		}
		running.Go(func() { watchExpiry(work, end, log) })
	}
	if metricsDir != nil {
		families := func() []metrics.Family { return append(waits.Families(), expiryMetric(firstOf(p.ends))) }
		running.Go(func() { writeMetrics(work, metricsDir, c.worker, families, p.every, log) })
	}
	log.Info("CSI node service", "worker", c.worker, "host", c.hosts(), "boot", p.boot.String(), "socket", c.socket)
	err = serve(ctx, l, log, func(s *grpc.Server) { csi.RegisterNodeServer(s, node) })
	stuck = errors.Is(err, errStuck)
	return err
}

// listen makes the socket, for this user alone, in place of one that a killed
// process left.
func listen(path string) (net.Listener, error) {
	st, err := os.Lstat(path)
	switch {
	case err == nil && st.Mode().Type() != fs.ModeSocket:
		return nil, fmt.Errorf("%s is there and not a socket", path)
	case err == nil:
		err = os.Remove(path)
	case errors.Is(err, fs.ErrNotExist):
		err = nil
	}
	if err != nil {
		return nil, err
	}
	old := unix.Umask(0o177) // the start has no other thread that makes files
	defer unix.Umask(old)
	return net.Listen("unix", path)
}

var errStuck = errors.New("a call still runs")

// serve answers the CSI Identity service and what register adds, until ctx ends.
func serve(ctx context.Context, l net.Listener, log *slog.Logger, register func(*grpc.Server)) error {
	s := grpc.NewServer(grpc.WaitForHandlers(true), grpc.UnaryInterceptor(logFailures(log)))
	csi.RegisterIdentityServer(s, csidriver.Identity{})
	register(s)
	failed := make(chan error, 1)
	go func() { failed <- s.Serve(l) }()
	select {
	case err := <-failed:
		return fmt.Errorf("CSI socket: %w", err)
	case <-ctx.Done():
	}
	log.Info("stopping")
	if within(stopGrace, s.GracefulStop) || within(stopAbort, s.Stop) {
		return nil
	}
	return errStuck
}

// within reports whether f ends in time. It goes on otherwise.
func within(d time.Duration, f func()) bool {
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// logFailures logs a failed call's status. It never logs a request, which can
// have secrets in it.
func logFailures(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, q any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		r, err := next(ctx, q)
		if err != nil {
			s := status.Convert(err)
			log.Warn("CSI call failed", "method", info.FullMethod, "code", s.Code().String(), "message", s.Message())
		}
		return r, err
	}
}
