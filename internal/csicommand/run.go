//go:build linux

package csicommand

import (
	"context"
	"crypto"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// Run runs one mode of the command until ctx ends. The log goes to stderr.
func Run(ctx context.Context, args []string, stderr io.Writer) error {
	log := slog.New(slog.NewJSONHandler(stderr, nil))
	mode := ""
	if len(args) != 0 {
		mode = args[0]
	}
	switch mode {
	case "controller":
		return runController(ctx, args[1:], log)
	case "node-launch":
		return runLaunch(ctx, args[1:], log)
	case "node":
		return runNode(ctx, args[1:], log)
	}
	return errors.New("usage: homelabfs-csi controller|node-launch|node ARGUMENTS (docs/spec/CSI-deployment.md)")
}

func runController(ctx context.Context, args []string, log *slog.Logger) error {
	c, err := parseController(args)
	if err != nil {
		return err
	}
	views, err := loadViews(c.views)
	if err != nil {
		return err
	}
	controller, err := csidriver.NewController(views)
	if err != nil {
		return err
	}
	l, err := listen(c.socket)
	if err != nil {
		return err
	}
	log.Info("CSI controller service", "views", len(views), "socket", c.socket)
	return serve(ctx, l, log, func(s *grpc.Server) { csi.RegisterControllerServer(s, controller) })
}

func runLaunch(ctx context.Context, args []string, log *slog.Logger) (err error) {
	c, err := parseLaunch(args)
	if err != nil {
		return err
	}
	nodes, err := loadNodes(c.nodes)
	if err != nil {
		return err
	}
	node, err := nodes.find(c.node)
	if err != nil {
		return err
	}
	dir, err := lockDir(c.install)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	b, err := dialBus(ctx, busSocket)
	if err != nil {
		return err
	}
	defer func() { _ = b.Close() }()
	self, err := os.Open("/proc/self/exe")
	if err != nil {
		return err
	}
	name, err := install(dir, self)
	if err := errors.Join(err, self.Close()); err != nil {
		return err
	}
	return launch(ctx, b, nodeArgv(name, nodes.Cluster, node, c.metrics, c.kubelet), log)
}

func runNode(ctx context.Context, args []string, log *slog.Logger) error {
	c, err := parseNode(args)
	if err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("the node service must be root")
	}
	host, ends, err := openHosts(c, csihostapi.NewClient)
	if err != nil {
		return err
	}
	boot, err := csidriver.BootID()
	if err != nil {
		return err
	}
	return serveNode(ctx, c, nodeParts{host: host, boot: boot, filter: guestFilter, open: openMounts, every: metricsEvery, ends: ends}, log)
}

type newClient func(csihostapi.ClientConfig) (*csihostapi.Client, error)

// Only compare the public identities already parsed for the client's trust
// roots. A new certificate or subject for the same CA must still collide.
// The wrapper is local to one sequential pass over the configured volumes.
func (c nodeConfig) checkedClient(next newClient) newClient {
	if !c.distinctServerCAs {
		return next
	}
	type identity interface{ Equal(crypto.PublicKey) bool }
	var previous []identity
	return func(cfg csihostapi.ClientConfig) (*csihostapi.Client, error) {
		if cfg.ServerCA == nil || !cfg.ServerCA.IsCA {
			return nil, errors.New("missing server CA")
		}
		id, ok := cfg.ServerCA.PublicKey.(identity)
		if !ok {
			return nil, errors.New("unsupported server CA identity")
		}
		for _, prior := range previous {
			if prior.Equal(cfg.ServerCA.PublicKey) {
				return nil, errors.New("server CA already used by another volume")
			}
		}
		previous = append(previous, id)
		return next(cfg)
	}
}

// openHosts makes the client of each API with that one's own credentials, and says
// when those end, by volume. A single API has no volume's name.
func openHosts(c nodeConfig, client newClient) (csidriver.Host, map[string]time.Time, error) {
	if len(c.apis) == 0 {
		host, end, err := openHost(c, client, c.host, c.credentials)
		return host, map[string]time.Time{"": end}, err
	}
	client = c.checkedClient(client)
	by, ends := map[csirecord.ID]csidriver.Host{}, map[string]time.Time{}
	for _, x := range c.apis {
		name := x.volume.String()
		host, end, err := openHost(c, client, x.addr, filepath.Join(c.credentials, name))
		if err != nil {
			return nil, nil, fmt.Errorf("the host API of volume %s: %w", name, err)
		}
		by[x.volume], ends[name] = host, end
	}
	hosts, err := csidriver.NewHosts(by)
	return hosts, ends, err
}

// openHost checks that the certificate is this worker's, and connects to nothing.
func openHost(c nodeConfig, client newClient, addr netip.AddrPort, credentials string) (*csihostapi.Client, time.Time, error) {
	cert, ca, err := loadCredentials(credentials)
	if err != nil {
		return nil, time.Time{}, err
	}
	host, err := client(csihostapi.ClientConfig{Cluster: c.cluster, Worker: c.worker, Host: addr, Certificate: cert, ServerCA: ca})
	return host, firstEnd(cert.Leaf, ca), err
}
