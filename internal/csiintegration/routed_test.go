//go:build linux

package csiintegration

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/netip"
	"os"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// The routed driver stands in for what homelabfs-csi cannot do yet: one node
// service for several volumes of one host, each with a host API of its own. All
// but the choice of the API is the real driver, mount library and client. Two
// limits: it has no guest filter check, which the other cases run, and a kill is
// its only unclean end.
type routedConfig struct {
	Socket, Worker, Cert, Key, CA, Mounts, Intents, Kubelet string
	Cluster                                                 csirecord.ID
	Host                                                    netip.Addr
	APIs                                                    map[string]uint16 // by volume
}

func (w *worker) startRoutedDriver() {
	l := w.l
	l.t.Helper()
	c := routedConfig{Socket: w.socket(), Worker: w.name, Cert: w.path("credentials/node.crt"), Key: w.path("credentials/node.key"), CA: l.pki.ca,
		Mounts: w.path("state/mounts"), Intents: w.path("state/intents"), Kubelet: w.path("kubelet"), Cluster: l.cluster, Host: w.host, APIs: map[string]uint16{}}
	for _, e := range w.exports {
		c.APIs[e.volume.String()] = uint16(e.api)
	}
	for _, dir := range []string{c.Mounts, c.Intents} {
		must(l.t, os.MkdirAll(dir, 0o700))
	}
	raw, err := json.Marshal(c)
	must(l.t, err)
	w.run("routed-driver", string(raw))
}

// router asks the API that serves the volume.
type router map[string]*csihostapi.Client

func (r router) of(v csirecord.ID) (*csihostapi.Client, error) {
	if c := r[v.String()]; c != nil {
		return c, nil
	}
	return nil, &csihostapi.Error{Code: csihostapi.CodeDenied, Reason: csihostapi.ReasonViewNotAllowed}
}

func (r router) Status(ctx context.Context, v csirecord.ID, view string) (st csihostapi.StatusResult, err error) {
	c, err := r.of(v)
	if err != nil {
		return st, err
	}
	return c.Status(ctx, v, view)
}

func (r router) Stage(ctx context.Context, q csirecord.StageRequest) (s csihostapi.StageResult, err error) {
	c, err := r.of(q.Volume)
	if err != nil {
		return s, err
	}
	return c.Stage(ctx, q)
}

func (r router) Unstage(ctx context.Context, q csihostapi.UnstageRequest) error {
	c, err := r.of(q.Volume)
	if err != nil {
		return err
	}
	return c.Unstage(ctx, q)
}

func (r router) Publish(ctx context.Context, q csirecord.PublishRequest) (uint64, error) {
	c, err := r.of(q.Volume)
	if err != nil {
		return 0, err
	}
	return c.Publish(ctx, q)
}

func (r router) Unpublish(ctx context.Context, q csihostapi.UnpublishRequest) error {
	c, err := r.of(q.Volume)
	if err != nil {
		return err
	}
	return c.Unpublish(ctx, q)
}

func (c routedConfig) router() (router, error) {
	cert, err := tls.LoadX509KeyPair(c.Cert, c.Key)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(c.CA)
	if err != nil {
		return nil, err
	}
	ca, err := parseCertificate(raw)
	if err != nil {
		return nil, err
	}
	r := router{}
	for volume, port := range c.APIs {
		if r[volume], err = csihostapi.NewClient(csihostapi.ClientConfig{Cluster: c.Cluster, Worker: c.Worker, Host: netip.AddrPortFrom(c.Host, port), Certificate: cert, ServerCA: ca}); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// runRoutedDriver is the role; its one argument is the configuration.
func runRoutedDriver(ctx context.Context, args []string) error {
	var c routedConfig
	if len(args) != 1 {
		return errors.New("one argument")
	}
	if err := json.Unmarshal([]byte(args[0]), &c); err != nil {
		return err
	}
	host, err := c.router()
	if err != nil {
		return err
	}
	m, err := nodemount.Open(nodemount.Config{StateDir: c.Mounts, Server: c.Host, Export: csidriver.Export{Host: host}})
	if err != nil {
		return err
	}
	defer func() { _ = m.Close() }()
	boot, err := csidriver.BootID()
	if err != nil {
		return err
	}
	node, err := csidriver.NewNode(csidriver.NodeConfig{Worker: c.Worker, Boot: boot, Host: host, Mounts: m, StateDir: c.Intents, KubeletDir: c.Kubelet,
		GuestFilter: func(context.Context) error { return nil }})
	if err != nil {
		return err
	}
	if err := os.Remove(c.Socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.Listen("unix", c.Socket)
	if err != nil {
		return err
	}
	s := grpc.NewServer(grpc.WaitForHandlers(true))
	csi.RegisterNodeServer(s, node)
	defer context.AfterFunc(ctx, s.GracefulStop)()
	return s.Serve(listener)
}

func parseCertificate(raw []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("no PEM block")
	}
	return x509.ParseCertificate(block.Bytes)
}
