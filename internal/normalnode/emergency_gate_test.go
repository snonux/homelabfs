package normalnode

// The emergency boot gate hook of Start (EW1b step C3, task e65).

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// gateConfig is formation member A on a fresh control directory and a
// fixed free port, with the all-origin wiring and a Normal endpoint.
func gateConfig(t *testing.T, dir string) (Config, string) {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "node.json"), []byte(fmt.Sprintf(`{"format_version":1,"node_id":%q}`, id(3).String())), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l, err := net.Listen("tcp4", "127.0.0.3:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().(*net.TCPAddr)
	_ = l.Close()
	return Config{ControlDir: dir, Node: id(3), Loader: formationLoader(),
		Transport: transport.Config{Local: netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 3}), uint16(addr.Port)), Network: transport.TCP{}, Normal: true,
			Limits: transport.Limits{Message: 1 << 16, Queue: 4, Bytes: 1 << 20, Operations: 4}, MaxConnections: 8, Timeout: 10 * time.Second},
		Replication: ReplicationConfig{Enabled: true, AuthorityFile: filepath.Join(dir, "authority"), Dependencies: emptyCoverage{}}}, addr.String()
}

func listening(addr string) bool {
	c, err := net.DialTimeout("tcp4", addr, time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// gated stands for the gate's Authorizer: a value distinct from the normal
// Authorizer it wraps, so a test can tell which one the endpoint got.
type gated struct{ transport.Authorizer }

func (g gated) Advertise() ([]byte, error) { return g.Authorizer.(transport.Negotiator).Advertise() }
func (g gated) Negotiate(peer cluster.Identity, session fsapi.UUID, descriptor []byte) error {
	return g.Authorizer.(transport.Negotiator).Negotiate(peer, session, descriptor)
}

// passThrough is a decision whose Authorizer wraps the normal one in gated.
func passThrough(active bool, saw *transport.Authorizer, installed *bool, addr string, t *testing.T) *EmergencyBoot {
	return &EmergencyBoot{Active: active,
		Authorizer: func(normal transport.Authorizer) (transport.Authorizer, error) {
			*saw = normal
			return gated{normal}, nil
		},
		Install: func(s EmergencySessions) error {
			if s == nil || listening(addr) {
				t.Error("Install ran without the endpoint or after it listened")
			}
			*installed = true
			return nil
		}}
}

// Without the hook the endpoint gets exactly this lifetime's normal
// Authorizer, as before C3, and InstallAuthority reports "none yet".
func TestBootGateAbsentKeepsNormalAuthorizer(t *testing.T) {
	cfg, addr := gateConfig(t, "")
	n, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = n.Close() }()
	if got, ok := n.authorizer.(endpointAuthorizer); !ok || got.r != n.repl || n.emergencyActive {
		t.Fatalf("authorizer without the hook: %#v", n.authorizer)
	}
	if installed, err := n.InstallAuthority(); installed || err != nil {
		t.Fatalf("install without an authority file: %v %v", installed, err)
	}
	if !listening(addr) {
		t.Fatal("not listening")
	}
}

// The hook runs once the incarnation is fixed and before the listener; a
// decision that is not active keeps the normal behaviour, the endpoint
// gets the Authorizer the hook returned (not the normal one it was given),
// and Install is called before Listen.
func TestBootGateHookRunsBeforeListener(t *testing.T) {
	cfg, addr := gateConfig(t, "")
	var saw transport.Authorizer
	var installed bool
	var self cluster.Identity
	cfg.Emergency = func(_ context.Context, id cluster.Identity) (*EmergencyBoot, error) {
		if listening(addr) {
			t.Error("the hook ran after the listener opened")
		}
		self = id
		return passThrough(false, &saw, &installed, addr, t), nil
	}
	n, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = n.Close() }()
	if self != n.Identity() || !self.Incarnation.Valid() || self.Node != id(3) {
		t.Fatalf("hook identity %+v, node %+v", self, n.Identity())
	}
	if got, ok := saw.(endpointAuthorizer); !ok || got.r != n.repl || !installed || n.authorizer != (gated{saw}) {
		t.Fatalf("hook saw %#v, installed %v", saw, installed)
	}
	if installedAuthority, err := n.InstallAuthority(); installedAuthority || err != nil {
		t.Fatalf("install in a normal boot: %v %v", installedAuthority, err)
	}
	if !listening(addr) {
		t.Fatal("not listening")
	}
}

// A refusal, an incomplete decision, a failing Authorizer or Install and a
// hook on an endpoint that is not Normal each fail Start, open no listener
// and release the lifetime: the next start on the same directory works.
func TestBootGateRefuseOpensNoListener(t *testing.T) {
	refused := errors.New("gate refused")
	var saw transport.Authorizer
	var installed bool
	for name, tc := range map[string]struct {
		boot   func(addr string) (*EmergencyBoot, error)
		normal bool
		want   string
	}{
		"refusal":  {func(string) (*EmergencyBoot, error) { return nil, refused }, true, "gate refused"},
		"nil boot": {func(string) (*EmergencyBoot, error) { return nil, nil }, true, "complete decision"},
		"no install": {func(string) (*EmergencyBoot, error) {
			return &EmergencyBoot{Authorizer: func(a transport.Authorizer) (transport.Authorizer, error) { return a, nil }}, nil
		}, true, "complete decision"},
		"not normal": {func(addr string) (*EmergencyBoot, error) { return passThrough(false, &saw, &installed, addr, t), nil }, false, "needs a normal endpoint"},
		"authorizer fails": {func(addr string) (*EmergencyBoot, error) {
			b := passThrough(false, &saw, &installed, addr, t)
			b.Authorizer = func(transport.Authorizer) (transport.Authorizer, error) { return nil, refused }
			return b, nil
		}, true, "gate refused"},
		"install fails": {func(addr string) (*EmergencyBoot, error) {
			b := passThrough(false, &saw, &installed, addr, t)
			b.Install = func(EmergencySessions) error { return refused }
			return b, nil
		}, true, "gate refused"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, addr := gateConfig(t, "")
			cfg.Transport.Normal = tc.normal
			if !tc.normal {
				cfg.Replication = ReplicationConfig{}
			}
			cfg.Emergency = func(context.Context, cluster.Identity) (*EmergencyBoot, error) { return tc.boot(addr) }
			n, err := Start(t.Context(), cfg)
			if err == nil {
				_ = n.Close()
				t.Fatal("started")
			}
			if got := err.Error(); !strings.Contains(got, tc.want) {
				t.Fatalf("refused with %q, want %q", got, tc.want)
			}
			if listening(addr) {
				t.Fatal("a listener is open after a refused start")
			}
			cfg.Emergency = nil
			cfg.Transport.Normal = true
			again, _ := gateConfig(t, cfg.ControlDir)
			again.Transport.Local = cfg.Transport.Local
			n, err = Start(t.Context(), again)
			if err != nil {
				t.Fatalf("start after a refused start: %v", err)
			}
			_ = n.Close()
		})
	}
}

// An active decision installs no normal authority: not at startup with the
// authority file present, and not later through InstallAuthority.
func TestBootGateActiveInstallsNoAuthority(t *testing.T) {
	g := newFormationGroup(t, false)
	dir := g.dirs[fA]
	if err := g.nodes[fA].Close(); err != nil {
		t.Fatal(err)
	}
	for _, active := range []bool{true, false} {
		cfg, addr := gateConfig(t, dir)
		cfg.Replication.AuthorityFile = g.file
		var saw transport.Authorizer
		var installed bool
		cfg.Emergency = func(context.Context, cluster.Identity) (*EmergencyBoot, error) {
			return passThrough(active, &saw, &installed, addr, t), nil
		}
		n, err := Start(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := n.InstallAuthority()
		if active && (n.repl.Installed() || ok || !errors.Is(err, ErrEmergencyActive) || n.repl.Ready() == nil) {
			t.Fatalf("active: installed %v, InstallAuthority %v %v", n.repl.Installed(), ok, err)
		}
		t.Logf("active %v: installed %v, InstallAuthority %v %v", active, n.repl.Installed(), ok, err)
		if !active && (!n.repl.Installed() || !ok || err != nil) {
			t.Fatalf("normal: installed %v, InstallAuthority %v %v", n.repl.Installed(), ok, err)
		}
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
