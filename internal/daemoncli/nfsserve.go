package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// errNFSKeysServe refuses serve and mount with an NFS key set: the keys are
// read only by nfs-serve, which opens the volume with their budget.
var errNFSKeysServe = errors.New("the nfs keys are set: they are read only by nfs-serve (task 855, off by default); serve and mount refuse them")

// errNFSKeysAbsent refuses nfs-serve without the keys: the front end is off
// by default and has no implicit address, client or budget.
var errNFSKeysAbsent = errors.New("nfs-serve requires nfs_listen, nfs_client and nfs_logical_bytes (the NFS front end is off by default)")

// nfsLifetime is one nfs-serve lifetime. It closes in the owner order of
// tasks 655 and 755: the server first (in-flight calls answered, every
// connection closed by its owner with a FIN, listener closed), then Revoke,
// whose nil result is the one "domain closed" condition (Quiesced), and
// only then the admin socket and the volume. If the domain does not close,
// the volume and the admin socket stay open until process exit (fail
// closed, resources preserved).
type nfsLifetime struct {
	local  *localService
	admin  *adminService
	server *nfsfront.Server
	auth   *nfsfront.Authority
	done   chan error // Serve's result; nil once read or never started
	logger *slog.Logger
	// listening is true from the opened listener until Serve returns or the
	// lifetime closes.
	listening atomic.Bool
}

// serving reports whether a volume call can be admitted now: the listener is
// open and the authority serves, which a held or closed domain does not.
func (l *nfsLifetime) serving() bool {
	_, serving := l.auth.Serving()
	return serving && l.listening.Load() && !l.auth.ListenerLost()
}

func (l *nfsLifetime) close() error {
	l.listening.Store(false)
	var err error
	if l.server != nil {
		err = l.server.Close()
		if l.done != nil {
			err = errors.Join(err, <-l.done)
		}
		l.logLeaked()
	}
	if l.auth != nil {
		if rerr := l.auth.Revoke(context.Background()); rerr != nil {
			l.local.service.BlockAdmission("nfs-domain-not-closed")
			return errors.Join(err, fmt.Errorf("NFS cache domain not closed; volume and admin socket retained at %s until process exit: %w", l.local.paths, rerr))
		}
	}
	if l.admin != nil {
		err = errors.Join(err, l.admin.close())
	}
	return errors.Join(err, l.local.close())
}

// logLeaked logs, once the server is closed, the service references it
// failed to drop (task q55): a warning when there are any, since they count
// against the service's lookup and handle limits until the volume closes.
func (l *nfsLifetime) logLeaked() {
	if l.logger == nil {
		return
	}
	n := l.server.LeakedReferences()
	level := slog.LevelInfo
	if n > 0 {
		level = slog.LevelWarn
	}
	l.logger.Log(context.Background(), level, "NFS front end closed", "leaked_references", n)
}

// nfsReady is the line nfs-serve prints once it listens.
type nfsReady struct {
	Profile      string `json:"profile"`
	Listen       string `json:"listen"`
	Client       string `json:"client"`
	VolumeID     string `json:"volume_id"`
	Generation   string `json:"generation"`
	LogicalBytes int64  `json:"logical_bytes"`
	// FailForGood, DrillHold and RefuseAll declare the hard-mount controls
	// of task 865: SIGUSR1 fails the volume for good, SIGUSR2 holds the
	// authority (drill only), and a refuse-all lifetime opens no volume.
	// nfs7-serve.sh refuses to signal a lifetime that did not declare them.
	FailForGood bool `json:"fail_for_good"`
	DrillHold   bool `json:"drill_hold"`
	RefuseAll   bool `json:"refuse_all"`
	// UnpinnedReads says that LOOKUP and READ take no durable pin
	// (nfs_unpinned_reads, task 3d5); absent when they do.
	UnpinnedReads bool `json:"unpinned_reads,omitempty"`
	// Trim says that the journal drops what a checkpoint covers (trim, task
	// rc5); absent when it does not.
	Trim bool `json:"trim,omitempty"`
}

// logUnpinnedReads says in the log that nfs_unpinned_reads is on, and nothing
// when it is off. nfs-supervise keeps the ready line to itself, so the log is
// what shows which way a supervised run was measured.
func (n *nfsSettings) logUnpinnedReads(logger *slog.Logger) {
	if n.unpinnedReads {
		logger.Info("NFS reads take no durable pin", "nfs_unpinned_reads", true)
	}
}

// nfsServeSignals catches nfs-serve's hard-mount signals (task 865):
// SIGUSR1 (fail for good) and SIGUSR2 (drill hold). Without the handler Go's
// default action would end the process, and a hard mount would retry the
// stopped server without end. Tests replace it.
var nfsServeSignals = func() (<-chan os.Signal, func()) {
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGUSR1, syscall.SIGUSR2)
	return sigs, func() { signal.Stop(sigs) }
}

// runNFSServe serves the disposable volume over NFSv3 on the configured
// private address to the one allowed client until ctx ends. The volume
// is opened with the explicit nfsbudget budget; the serving authority is
// granted epoch 1 (single node) and revoked on the way out.
func runNFSServe(ctx context.Context, c Config, output io.Writer, logger *slog.Logger) (retErr error) {
	n, err := nfsSettingsOf(c)
	if err != nil {
		return err
	}
	if n == nil {
		return errNFSKeysAbsent
	}
	if c.NFSCSI != "" {
		return runNFSCSIServe(ctx, c, n, output, logger) // task sa5
	}
	if os.Getenv(checkedEnv) != "" {
		return errNotChecked // the supervisor checked a file with nfs_csi
	}
	// Caught for the whole lifetime, close included: a signal must never end
	// the process while a hard mount may depend on its answers.
	sigs, stopSignals := nfsServeSignals()
	defer stopSignals()
	var policy *fsservice.LocalReclamation
	local, err := openLocalWith(ctx, c, func(v volumeIdentity) (fsservice.Config, error) {
		fc, err := nfsServiceConfig(v, n.budget)
		policy, _ = fc.Reclamation.(*fsservice.LocalReclamation)
		return fc, err
	})
	if err != nil {
		return err
	}
	l := &nfsLifetime{local: local, logger: logger}
	defer func() { retErr = errors.Join(retErr, l.close()) }()
	auth := nfsfront.NewAuthority()
	if err := auth.Grant(1); err != nil {
		return err
	}
	l.auth = auth
	server, err := newNFSFront(nfsFrontConfig(local, n, auth))
	if err != nil {
		return err
	}
	if policy != nil {
		policy.SetReferences(server.Holds) // task 265
	}
	l.server = server
	local.frontend = l.serving
	if l.admin, err = startAdmin(ctx, c, local, nfsObservation(n, server, auth, local)); err != nil {
		return err
	}
	return l.serve(ctx, c, n, sigs, output, logger)
}

// serve opens the address, prints the ready line and answers signals until ctx ends or
// the listener fails.
func (l *nfsLifetime) serve(ctx context.Context, c Config, n *nfsSettings, sigs <-chan os.Signal, output io.Writer, logger *slog.Logger) error {
	local, server, info := l.local, l.server, l.local.service.FrontendInfo()
	listener, err := net.Listen("tcp", n.listen.String())
	if err != nil {
		return err
	}
	l.done = make(chan error, 1)
	l.listening.Store(true)
	go func() {
		err := server.Serve(listener)
		l.listening.Store(false)
		l.done <- err
	}()
	n.logUnpinnedReads(logger)
	local.logTrim(logger)
	logger.Info("disposable NFS front end ready", "listen", listener.Addr().String(), "client", n.client.String(), "volume", c.VolumeID, "logical_bytes", n.budget.LogicalBytes)
	if err := json.NewEncoder(output).Encode(nfsReady{Profile: validationName, Listen: listener.Addr().String(), Client: n.client.String(), VolumeID: info.Volume.String(),
		Generation: info.Generation.String(), LogicalBytes: n.budget.LogicalBytes, FailForGood: true, DrillHold: true, UnpinnedReads: n.unpinnedReads, Trim: c.Trim}); err != nil {
		return err
	}
	defer n.binary.start(ctx, takeOwnBinary, logger)()
	for {
		select {
		case <-ctx.Done():
			logger.Info("stopping NFS front end", "reason", ctx.Err())
			return nil
		case err := <-l.done:
			l.done = nil
			return fmt.Errorf("NFS listener: %w", err)
		case sig := <-sigs:
			l.signal(ctx, sig, logger)
		}
	}
}

// signal applies one hard-mount signal (task 865). SIGUSR1 fails the volume
// for good: BlockAdmission makes the service's final refusal (task 565)
// answer every volume call NFS3ERR_IO, also while the authority is held
// (the front end lets the final refusal win over JUKEBOX), and the listener
// stays up so a hard mount gets that answer. SIGUSR2 is the drill hold: the
// authority is revoked without stopping, so volume calls answer JUKEBOX
// until SIGUSR1 or the end of the lifetime. Neither is ever undone.
func (l *nfsLifetime) signal(ctx context.Context, sig os.Signal, logger *slog.Logger) {
	switch sig {
	case syscall.SIGUSR1:
		l.local.service.BlockAdmission("watchdog")
		logger.Warn("NFS volume failed for good: every volume call answers NFS3ERR_IO", "signal", "SIGUSR1")
	case syscall.SIGUSR2:
		err := l.auth.Revoke(ctx)
		logger.Warn("NFS authority held (drill): volume calls answer JUKEBOX", "signal", "SIGUSR2", "domain_closed", err == nil)
	}
}

// refusedVolume is the service of a refuse-all lifetime: no volume behind
// it, a final refusal (IO) for good. Its authority is never granted, so the
// front end answers every volume call from the final refusal before any
// reaches Dispatch; Dispatch refuses as well.
type refusedVolume struct{}

func (refusedVolume) Dispatch(context.Context, *fsapi.Request, fsapi.Command) error {
	return fsapi.Unavailable
}

func (refusedVolume) FinalRefusal() (fsapi.Errno, bool) { return fsapi.IO, true }

// runNFSRefuseAll serves nfs-serve --refuse-all (task 865): for a daemon
// that hung, died or cannot reopen its volume. It opens no volume, takes no
// lock and makes no admin socket; on the configured address it answers NULL
// and MOUNT, and every volume procedure NFS3ERR_IO, so a hard mount gets an
// error reply and can be unmounted normally. The root handle it mounts
// names the configured volume but no object of it. refusedVolume is also
// its final refusal reporter (task 765), so every volume call is final.
func runNFSRefuseAll(ctx context.Context, c Config, output io.Writer, logger *slog.Logger) (retErr error) {
	n, err := nfsSettingsOf(c)
	if err != nil {
		return err
	}
	if n == nil {
		return errNFSKeysAbsent
	}
	sigs, stopSignals := nfsServeSignals()
	defer stopSignals()
	volume, err := fsapi.ParseUUID(c.VolumeID)
	if err != nil {
		return err
	}
	auth := nfsfront.NewAuthority() // never granted
	server, err := newNFSFront(nfsfront.Config{Enabled: true, Service: refusedVolume{}, FinalRefusal: refusedVolume{}, Volume: volume, Root: fsapi.ObjectID{Home: volume, Allocation: volume}, IOBytes: 1 << 20,
		Clients: []netip.Addr{n.client}, AllowUnreservedPorts: n.unreservedPorts, MaxConnections: n.maxConnections, Authority: auth})
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", n.listen.String())
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	extra, extraErr := refuseExtraViews(c, n, volume)
	if extraErr != nil {
		_ = server.Close()
		_ = listener.Close()
		return extraErr
	}
	defer func() {
		if done != nil {
			retErr = errors.Join(retErr, server.Close(), <-done)
		}
		retErr = errors.Join(retErr, auth.Revoke(context.Background()), extra.close())
	}()
	logger.Warn("NFS refuse-all front end ready: no volume opened, every volume call answers NFS3ERR_IO", "listen", listener.Addr().String(), "client", n.client.String(), "volume", c.VolumeID)
	if err := json.NewEncoder(output).Encode(nfsReady{Profile: validationName, Listen: listener.Addr().String(), Client: n.client.String(), VolumeID: c.VolumeID,
		LogicalBytes: n.budget.LogicalBytes, FailForGood: true, RefuseAll: true}); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			logger.Info("stopping NFS refuse-all front end", "reason", ctx.Err())
			return nil
		case err := <-done:
			done = nil
			return fmt.Errorf("NFS listener: %w", err)
		case err := <-extra.fail:
			return err
		case sig := <-sigs:
			logger.Info("refuse-all already answers every volume call NFS3ERR_IO; signal ignored", "signal", sig.String())
		}
	}
}

// errNoFinalRefusal: a front-end configuration without a final refusal
// reporter.
var errNoFinalRefusal = errors.New("nfs-serve: front end without a final refusal reporter (a blocked volume would answer JUKEBOX forever)")

// newNFSFront starts every nfs-serve front end (normal and refuse-all). It
// refuses a configuration without FinalRefusal itself, in tests too:
// nfsfront.New skips that check in a test binary so its own tests can use
// stub services, which hid a refuse-all front end without a reporter from
// this package's tests until the NFS7 rehearsal of 2026-12-18 ran the real
// binary.
func newNFSFront(c nfsfront.Config) (*nfsfront.Server, error) {
	if c.FinalRefusal == nil {
		return nil, errNoFinalRefusal
	}
	return nfsfront.New(c)
}

// nfsFrontConfig is the front end's configuration under nfs-serve.
// FinalRefusal is the volume's *fsservice.Service, passed explicitly (task
// 765), so a blocked volume answers a final error, not NFS3ERR_JUKEBOX
// forever, even if Service is ever wrapped; nfsfront.New refuses to start
// without it.
func nfsFrontConfig(local *localService, n *nfsSettings, auth *nfsfront.Authority) nfsfront.Config {
	info := local.service.FrontendInfo()
	return nfsfront.Config{Enabled: true, Service: local.service, FinalRefusal: local.service, Volume: info.Volume, Root: info.Root, IOBytes: info.IOBytes,
		Clients: []netip.Addr{n.client}, AllowUnreservedPorts: n.unreservedPorts, MaxConnections: n.maxConnections, Authority: auth,
		UnpinnedReads: n.unpinnedReads}
}

// nfsObservation is the read-only "nfs" admin observation. A volume that refuses for good
// (SIGUSR1, or a failure that blocked its service) does not serve, though its authority
// stands: every volume call gets an error, and who asks here must see that.
func nfsObservation(n *nfsSettings, s *nfsfront.Server, a *nfsfront.Authority, l *localService) func(context.Context) (admin.NFS, error) {
	return func(ctx context.Context) (admin.NFS, error) {
		if err := ctx.Err(); err != nil {
			return admin.NFS{}, err
		}
		st := s.Stats()
		epoch, serving := a.Serving()
		_, final := l.service.FinalRefusal()
		var reserve *uint64
		if n, known := l.service.DiskReserve(); known {
			reserve = &n
		}
		removed, kept := l.old.counts()
		return admin.NFS{Enabled: true, Listen: n.listen.String(), Client: n.client.String(), MaxConnections: n.maxConnections, LogicalBytes: n.budget.LogicalBytes,
			Epoch: epoch, Serving: serving && !final, DomainClosed: a.Quiesced(), Open: st.Open, Accepted: st.Accepted, Refused: st.Refused, Limited: st.Limited,
			Calls: st.Calls, Jukebox: st.Jukebox, Dropped: st.Dropped, Leaked: s.LeakedReferences(),
			RootFileID: s.RootFileID(), BinarySHA256: n.binary.SHA256(), Usage: l.self.usage(), ReserveBytes: reserve, OldWorkspacesRemoved: removed, OldWorkspacesKept: kept, Host: l.self.host()}, nil
	}
}

// runNFSStatus reads the running nfs-serve's NFS observation through the
// admin socket.
func runNFSStatus(ctx context.Context, configPath string, output io.Writer) error {
	c, err := withSockets(loadStatusConfig(ctx, configPath))
	if err != nil {
		return err
	}
	if !hasNFSKey(c) {
		return errNFSKeysAbsent
	}
	if err := checkNode(c); err != nil {
		return err
	}
	response, err := admin.Call(ctx, socketPath(c), admin.Request{Version: 1, Operation: "nfs"})
	if err != nil {
		return err
	}
	if response.NFS == nil {
		return fmt.Errorf("admin nfs observation missing")
	}
	return json.NewEncoder(output).Encode(response.NFS)
}
