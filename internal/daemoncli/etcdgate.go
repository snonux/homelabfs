package daemoncli

// The etcd gate (task ad5, T13; docs/spec/Takeover/08-rc01-close-and-notes.md, "Detected versus fence-completed
// records"), off by default: all_origin_etcd_gate turns it on. It has a key of its own beside
// all_origin_takeover, as a node without a controller's certificate, or whose authority is not in etcd, would stop
// serving with it, and a node that has all_origin_takeover today serves without either.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/vfs"
)

// checkEtcdGate: without a certificate that may record the withdrawal, the first outage would close the gate for good.
func checkEtcdGate(c Config) error {
	if c.AllOriginEtcdGate && (!c.AllOriginTakeover || c.AllOriginTakeoverEtcdCert == "") {
		return fmt.Errorf("all_origin_etcd_gate requires all_origin_takeover, %s and %s", takeoverCertField, takeoverKeyField)
	}
	if c.AllOriginRestored && (!c.AllOriginEtcdGate || !c.AllOriginRetirement && !c.AllOriginTransactions || c.AllOriginNFSLabRestart) {
		return errors.New("all_origin_restored requires all_origin_etcd_gate and all_origin_retirement or all_origin_transactions, and excludes all_origin_nfs_lab_restart")
	}
	return nil
}

// etcdGate is the gate's part of a daemon.
type etcdGate struct {
	node     *normalnode.EtcdGate
	keeper   *etcdgate.Keeper
	reader   *gateReader
	root     *vfs.OS
	log      *participant.GateLog
	patience time.Duration

	end   context.CancelFunc // nil before start
	ended chan struct{}
}

// openEtcdGate returns nil without the key. The gate is closed until start's first round.
func (s *replicationServe) openEtcdGate(ctx context.Context, c Config) (_ *etcdGate, err error) {
	if !c.AllOriginEtcdGate {
		return nil, nil
	}
	cluster := s.registry.Cluster()
	config := etcdConfig(c, cluster, s.opts.etcdTimeout)
	config.Quiet = true
	// Not ctx, which is the start's or ends before the last call does.
	g := &etcdGate{node: s.node.EtcdGate(), patience: s.opts.timeout / 3, reader: &gateReader{open: func() ([]*coord.Client, error) { return coord.NewEtcdMembers(context.WithoutCancel(ctx), config) }}}
	if g.root, err = vfs.NewOS(ctx, c.ControlDir); err != nil {
		return nil, err
	}
	if g.log, err = participant.OpenGateLog(ctx, g.root, cluster); err != nil {
		return nil, errors.Join(fmt.Errorf("all_origin_etcd_gate: %w", err), g.root.Close())
	}
	for _, damage := range g.log.Aside() {
		s.log.Warn("etcd gate: a record of an earlier launch could not be read and was set aside; it decides nothing, and may be moved out of control_dir", "file", cutError(damage))
	}
	g.keeper = etcdgate.New(etcdgate.Config{Node: g.node, Reader: g.reader, Recorder: gateRecorder{c, cluster, s.opts.etcdTimeout}, Log: g.log,
		Pause: s.opts.tick, Changed: func(now etcdgate.Status) { logEtcdGate(s.log, now) }})
	return g, nil
}

// startEtcdLooks starts the watch, which only reports, and the gate. The gate
// is not in wg: it ends after the node, by its own stop.
func (s *replicationServe) startEtcdLooks(ctx context.Context, wg *sync.WaitGroup) {
	wg.Go(func() { s.watch.run(ctx) })
	s.etcdGate.start(ctx)
}

// start begins the rounds. They outlive the signal that ends this daemon, as calls are still ended then.
func (g *etcdGate) start(ctx context.Context) {
	if g == nil {
		return
	}
	ctx, g.end = context.WithCancel(context.WithoutCancel(ctx))
	g.ended = make(chan struct{})
	go func() { defer close(g.ended); g.keeper.Run(ctx) }()
}

// stop comes after the node has closed. It waits for a write of the log, but not for ever.
func (g *etcdGate) stop() error {
	if g == nil || g.end == nil {
		return nil
	}
	g.end()
	select {
	case <-g.ended:
		return nil
	case <-time.After(g.patience):
		return fmt.Errorf("%w: a record of the etcd gate", normalnode.ErrOwnWork)
	}
}

func (g *etcdGate) close() error {
	if g == nil {
		return nil
	}
	if err := g.stop(); err != nil {
		return nil // stop told it; closing would wait for the same disk
	}
	return errors.Join(g.reader.close(), g.log.Close(), g.root.Close())
}

// gateReader looks once at one member. After a failure it takes the next one, over new connections: the library
// waits up to two minutes before it connects again, and an etcd that is back would be missed.
type gateReader struct {
	open    func() ([]*coord.Client, error)
	members []*coord.Client
	at      int
}

func (r *gateReader) GateLook(ctx context.Context, volume, node fsapi.UUID) (look coord.GateLook, err error) {
	if r.members == nil {
		if r.members, err = r.open(); err != nil {
			return look, err
		}
	}
	look, err = r.members[r.at%len(r.members)].GateLook(ctx, volume, node)
	if err != nil {
		r.at++
		_ = r.close()
	}
	return look, err
}

func (r *gateReader) close() error {
	var err error
	for _, m := range r.members {
		err = errors.Join(err, m.Close())
	}
	r.members = nil
	return err
}

// gateRecorder opens the certificate of the controller for one call and closes it again. The daemon itself keeps no
// client that may write in etcd.
type gateRecorder struct {
	c       Config
	cluster fsapi.UUID
	timeout time.Duration
}

// CheckController asks for the rights as the command that begins a takeover does.
func (r gateRecorder) CheckController(ctx context.Context, volume fsapi.UUID) error {
	e, err := openController(ctx, r.c, r.cluster, r.timeout)
	if err != nil {
		return err
	}
	return errors.Join(e.CheckController(ctx, volume), e.Close())
}

func (r gateRecorder) RecordWithdrawal(ctx context.Context, look coord.GateLook, w coord.Withdrawal) error {
	if err := checkTakeoverCertificate(r.c); err != nil {
		return err
	}
	e, err := coord.NewEtcd(ctx, controllerConfig(r.c, r.cluster, r.timeout))
	if err != nil {
		return err
	}
	return errors.Join(e.RecordWithdrawal(ctx, look, w), e.Close())
}

func logEtcdGate(log *slog.Logger, s etcdgate.Status) {
	switch s.State {
	case etcdgate.Open:
		log.Info("etcd gate: open", "closings", s.Closings)
	case etcdgate.Closed:
		log.Warn("etcd gate: closed at once; calls wait or are refused until etcd confirms this authority again and has recorded the withdrawal", "cause", s.Cause)
	case etcdgate.Superseded:
		log.Error("etcd gate: closed for good under this authority; only the takeover that began goes on", "cause", s.Cause)
	default:
		log.Info("etcd gate: not open yet", "waits", s.Waits)
	}
}

// lag adds the gate to replication-lag, as etcdWatch.lag does with the watch.
func (g *etcdGate) lag(hook func(context.Context) (admin.ReplicationLag, error)) func(context.Context) (admin.ReplicationLag, error) {
	if g == nil {
		return hook
	}
	return func(ctx context.Context) (admin.ReplicationLag, error) {
		lag, err := orNoAuthority(hook(ctx))
		if err == nil {
			s := g.keeper.Status()
			lag.EtcdGate = &admin.EtcdGate{State: s.State, Since: s.Since.UTC().Format(time.RFC3339), Cause: s.Cause, Waits: s.Waits, Closings: s.Closings}
			if !s.Checked.IsZero() {
				lag.EtcdGate.Checked, lag.EtcdGate.Etcd, lag.EtcdGate.Revision = s.Checked.UTC().Format(time.RFC3339), etcdName(s.Etcd.Store), s.Etcd.Revision
			}
			normalnode.FitLag(&lag)
		}
		return lag, err
	}
}
