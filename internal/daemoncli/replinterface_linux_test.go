package daemoncli

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/transport"
)

// SEC03: three daemons whose replication has to go by the loopback interface, where it goes,
// become READY; one that names an interface without its address does not start.
func TestReplicationInterfaceKey(t *testing.T) {
	s := newServeCluster(t)
	for m := range s.configs {
		s.configs[m].AllOriginReplicationInterface = "lo"
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	s.start(serveOptions{timeout: 3 * time.Second, tick: 50 * time.Millisecond, maxBackoff: 200 * time.Millisecond})
	s.install(0, 1)
	s.await("three daemons READY", s.allReady)
	time.Sleep(500 * time.Millisecond)
	s.await("still READY", s.allReady)
	s.stop()
	for m := range s.logs {
		if said := s.logs[m].String(); strings.Contains(said, "does not leave its interface") {
			t.Errorf("daemon %d: %s", m, said)
		}
	}

	c := s.configs[0]
	c.AllOriginReplicationInterface = "nosuch0"
	writeAllOrigin(t, configName(c), c)
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		t.Fatal(err)
	}
	if serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.DiscardHandler), serveOptions{timeout: time.Second}); err == nil || !strings.Contains(err.Error(), "nosuch0") {
		t.Errorf("started %v without its interface: %v", serve != nil, err)
	}
	for _, name := range []string{"wg 0", "a/b", "sixteen-letters-", "wg0\n", "ü"} {
		c.AllOriginReplicationInterface = name
		if err := checkAllOrigin(c, true); err == nil || !strings.Contains(err.Error(), "all_origin_replication_interface") {
			t.Errorf("%q: %v", name, err)
		}
	}
}

type noNetwork struct{}

var errNoNetwork = errors.New("the network of the test")

func (noNetwork) Listen(context.Context, netip.AddrPort) (net.Listener, error) {
	return nil, errNoNetwork
}
func (noNetwork) Dial(context.Context, netip.AddrPort, netip.AddrPort) (net.Conn, error) {
	return nil, errNoNetwork
}

// The endpoint of --ordered-restart goes by the interface too.
func TestReplicationInterfaceOfTheRestart(t *testing.T) {
	s := newServeCluster(t)
	serve, stop := runSolo(t, s, 0, serveOptions{timeout: time.Second, tick: 50 * time.Millisecond, maxBackoff: 200 * time.Millisecond}, func(c *Config) { c.AllOriginReplicationInterface = "lo" })
	if p, ok := serve.network.(*transport.Pinned); !ok || p.Interface != "lo" {
		t.Fatalf("the network of the daemon is %T", serve.network)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	serve.network, serve.opts.restartPort = noNetwork{}, 1
	if err := serve.startRestartEndpoint(t.Context()); !errors.Is(err, errNoNetwork) {
		t.Fatalf("the restart listens by another network: %v", err)
	}
}
