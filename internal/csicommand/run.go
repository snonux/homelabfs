//go:build linux

package csicommand

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csihostapi"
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
	cert, ca, err := loadCredentials(c.credentials)
	if err != nil {
		return err
	}
	// It checks that the certificate is this worker's, and opens nothing.
	host, err := csihostapi.NewClient(csihostapi.ClientConfig{Cluster: c.cluster, Worker: c.worker, Host: c.host, Certificate: cert, ServerCA: ca})
	if err != nil {
		return err
	}
	boot, err := csidriver.BootID()
	if err != nil {
		return err
	}
	return serveNode(ctx, c, nodeParts{host: host, boot: boot, filter: guestFilter(c.host.Addr()), open: openMounts, every: metricsEvery, ends: firstEnd(cert.Leaf, ca)}, log)
}
