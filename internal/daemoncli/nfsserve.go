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

	"git.buetow.org/homelabfs/internal/admin"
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
}

func (l *nfsLifetime) close() error {
	var err error
	if l.server != nil {
		err = l.server.Close()
		if l.done != nil {
			err = errors.Join(err, <-l.done)
		}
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

// nfsReady is the line nfs-serve prints once it listens.
type nfsReady struct {
	Profile      string `json:"profile"`
	Listen       string `json:"listen"`
	Client       string `json:"client"`
	VolumeID     string `json:"volume_id"`
	Generation   string `json:"generation"`
	LogicalBytes int64  `json:"logical_bytes"`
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
	local, err := openLocalWith(ctx, c, func(v volumeIdentity) (fsservice.Config, error) { return nfsServiceConfig(v, n.budget) })
	if err != nil {
		return err
	}
	l := &nfsLifetime{local: local}
	defer func() { retErr = errors.Join(retErr, l.close()) }()
	auth := nfsfront.NewAuthority()
	if err := auth.Grant(1); err != nil {
		return err
	}
	l.auth = auth
	info := local.service.FrontendInfo()
	server, err := nfsfront.New(nfsFrontConfig(local, n, auth))
	if err != nil {
		return err
	}
	l.server = server
	if l.admin, err = startAdmin(ctx, c, local, nfsObservation(n, server, auth)); err != nil {
		return err
	}
	listener, err := net.Listen("tcp", n.listen.String())
	if err != nil {
		return err
	}
	l.done = make(chan error, 1)
	go func() { l.done <- server.Serve(listener) }()
	logger.Info("disposable NFS front end ready", "listen", listener.Addr().String(), "client", n.client.String(), "volume", c.VolumeID, "logical_bytes", n.budget.LogicalBytes)
	if err := json.NewEncoder(output).Encode(nfsReady{Profile: validationName, Listen: listener.Addr().String(), Client: n.client.String(), VolumeID: info.Volume.String(),
		Generation: info.Generation.String(), LogicalBytes: n.budget.LogicalBytes}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		logger.Info("stopping NFS front end", "reason", ctx.Err())
		return nil
	case err := <-l.done:
		l.done = nil
		return fmt.Errorf("NFS listener: %w", err)
	}
}

// nfsFrontConfig is the front end's configuration under nfs-serve.
// FinalRefusal is the volume's *fsservice.Service, passed explicitly (task
// 765), so a blocked volume answers a final error, not NFS3ERR_JUKEBOX
// forever, even if Service is ever wrapped; nfsfront.New refuses to start
// without it.
func nfsFrontConfig(local *localService, n *nfsSettings, auth *nfsfront.Authority) nfsfront.Config {
	info := local.service.FrontendInfo()
	return nfsfront.Config{Enabled: true, Service: local.service, FinalRefusal: local.service, Volume: info.Volume, Root: info.Root, IOBytes: info.IOBytes,
		Clients: []netip.Addr{n.client}, AllowUnreservedPorts: n.unreservedPorts, MaxConnections: n.maxConnections, Authority: auth}
}

// nfsObservation is the read-only "nfs" admin observation.
func nfsObservation(n *nfsSettings, s *nfsfront.Server, a *nfsfront.Authority) func(context.Context) (admin.NFS, error) {
	return func(ctx context.Context) (admin.NFS, error) {
		if err := ctx.Err(); err != nil {
			return admin.NFS{}, err
		}
		st := s.Stats()
		epoch, serving := a.Serving()
		return admin.NFS{Enabled: true, Listen: n.listen.String(), Client: n.client.String(), MaxConnections: n.maxConnections, LogicalBytes: n.budget.LogicalBytes,
			Epoch: epoch, Serving: serving, DomainClosed: a.Quiesced(), Open: st.Open, Accepted: st.Accepted, Refused: st.Refused, Limited: st.Limited,
			Calls: st.Calls, Jukebox: st.Jukebox, Dropped: st.Dropped}, nil
	}
}

// runNFSStatus reads the running nfs-serve's NFS observation through the
// admin socket.
func runNFSStatus(ctx context.Context, configPath string, output io.Writer) error {
	c, err := loadStatusConfig(ctx, configPath)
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
