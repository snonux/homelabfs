//go:build linux

package csicommand

import (
	"context"
	"errors"
	"io"
	"os"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csihostapi"
)

// errNotBuilt ends every mode after its checks have passed.
var errNotBuilt = errors.New("the configuration is good, but this service is not built yet")

// Run runs one mode of the command until ctx ends. The log goes to stderr.
func Run(ctx context.Context, args []string, stderr io.Writer) error {
	mode := ""
	if len(args) != 0 {
		mode = args[0]
	}
	switch mode {
	case "controller":
		return runController(args[1:])
	case "node-launch":
		return runLaunch(args[1:])
	case "node":
		return runNode(args[1:])
	}
	return errors.New("usage: homelabfs-csi controller|node-launch|node ARGUMENTS (docs/spec/CSI-deployment.md)")
}

func runController(args []string) error {
	c, err := parseController(args)
	if err != nil {
		return err
	}
	views, err := loadViews(c.views)
	if err != nil {
		return err
	}
	if _, err := csidriver.NewController(views); err != nil {
		return err
	}
	return errNotBuilt
}

func runLaunch(args []string) error {
	c, err := parseLaunch(args)
	if err != nil {
		return err
	}
	nodes, err := loadNodes(c.nodes)
	if err != nil {
		return err
	}
	if _, err := nodes.find(c.node); err != nil {
		return err
	}
	dir, err := openDir(c.install, false)
	if err != nil {
		return err
	}
	return errors.Join(errNotBuilt, dir.Close())
}

func runNode(args []string) error {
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
	if _, err := csihostapi.NewClient(csihostapi.ClientConfig{Cluster: c.cluster, Worker: c.worker, Host: c.host, Certificate: cert, ServerCA: ca}); err != nil {
		return err
	}
	if _, _, err := prepareState(c.state); err != nil {
		return err
	}
	return errNotBuilt
}
