package normalnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

type denyAll struct{}

func (denyAll) Check(cluster.Identity, transport.Frame, transport.Direction) error {
	return errors.New("deny")
}

// A Normal Endpoint takes its Authorizer from the all-origin wiring: it is
// refused without the wiring or with a caller's Authorizer, and a carrier
// needs the wiring and role state without a carrier. Every refusal releases
// the lifetime. Without Normal the caller's Authorizer is kept as before.
func TestStartNormalEndpointAndCarrierGuards(t *testing.T) {
	roles := roleConfig(t)
	withCarrier := roleConfig(t)
	withCarrier.Carrier = noCarrier{}
	for name, edit := range map[string]func(*Config){
		"normal without wiring":      func(c *Config) { c.Replication, c.Transport.Normal = ReplicationConfig{}, true },
		"normal with own authorizer": func(c *Config) { c.Transport.Normal, c.Transport.Authorizer = true, denyAll{} },
		"carrier without wiring":     func(c *Config) { c.Replication = ReplicationConfig{Carrier: &CarrierOptions{}} },
		"carrier without roles":      func(c *Config) { c.Replication.Roles, c.Replication.Carrier = nil, &CarrierOptions{} },
		"carrier with a carrier":     func(c *Config) { c.Replication.Roles, c.Replication.Carrier = &withCarrier, &CarrierOptions{} },
	} {
		t.Run(name, func(t *testing.T) {
			cfg, _ := setup(t)
			cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600), Roles: &roles}
			edit(&cfg)
			if n, err := Start(context.Background(), cfg); err == nil {
				_ = n.Close()
				t.Fatal("started")
			}
			next, err := cluster.Start(context.Background(), cfg.ControlDir, id(1), id(2))
			if err != nil {
				t.Fatalf("lifetime not released: %v", err)
			}
			_ = next.Close()
		})
	}
	cfg, _ := setup(t)
	cfg.Transport.Authorizer = denyAll{}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = n.Close() }()
	if n.Carrier() != nil || n.Replication() != nil {
		t.Fatal("the default start built a carrier or replication")
	}
}

// With the wiring and Normal set, Start builds the carrier as the role
// state's carrier and the Endpoint negotiates through the lifetime's
// Authorizer; InstallAuthority installs nothing while the file is absent,
// installs it once present, and never replaces it.
func TestStartBuildsCarrierAndPicksUpAuthority(t *testing.T) {
	cfg, _ := setup(t)
	roles := roleConfig(t)
	file := filepath.Join(t.TempDir(), "authority")
	cfg.Transport.Normal = true
	cfg.Transport.Limits.Message, cfg.Transport.Limits.Bytes = 1<<16, 1<<20
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: file, Roles: &roles, Carrier: &CarrierOptions{}}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = n.Close() }()
	if n.Carrier() == nil || n.Replication().roles.cfg.Carrier != n.Carrier() {
		t.Fatal("the role state's carrier is not the node's carrier")
	}
	if ok, err := n.InstallAuthority(); ok || err != nil {
		t.Fatalf("installed without a file: %v %v", ok, err)
	}
	foreign, err := os.ReadFile(writeAuthority(t, cfg, id(9), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, foreign, 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := n.InstallAuthority(); ok || err == nil || n.Replication().Installed() {
		t.Fatalf("installed an authority of another cluster: %v %v", ok, err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	src := writeAuthority(t, cfg, id(1), 0o600)
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := n.InstallAuthority(); !ok || err != nil || !n.Replication().Installed() {
		t.Fatalf("authority not picked up: %v %v", ok, err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatalf("an installed authority was reread: %v %v", ok, err)
	}
}

// installBare installs the world's authority on every node without any
// incarnation expectation (no reconciliation has run).
func (w *simWorld) installBare() {
	for _, n := range w.nodes {
		if err := n.r.Install(w.authority); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *simWorld) negotiate(at int, peer cluster.Identity, session string) error {
	descriptor, err := w.nodes[roleC].r.Authorizer().Advertise()
	if err != nil {
		w.t.Fatal(err)
	}
	return endpointAuthorizer{w.nodes[at].r}.Negotiate(peer, sim.UUID(w.seed, session), descriptor)
}

// A pins the first incarnation of C that negotiates and never replaces it;
// B pins none; a node the authority does not admit is not pinned.
func TestFirstSeenPinOnAOnly(t *testing.T) {
	w := newSimWorld(t, 41)
	w.installBare()
	c := w.nodes[roleC].identity()
	if err := w.negotiate(roleB, c, "b"); err == nil {
		t.Fatal("B admitted C without an expectation")
	}
	if _, ok := w.nodes[roleB].r.Authorizer().Expected(c.Node); ok {
		t.Fatal("B pinned C")
	}
	if err := w.negotiate(roleA, c, "a1"); err != nil {
		t.Fatalf("A refused C's first incarnation: %v", err)
	}
	later := c
	later.Incarnation = sim.UUID(41, "later")
	if err := w.negotiate(roleA, later, "a2"); err == nil {
		t.Fatal("A accepted a second incarnation of C")
	}
	if l, _ := w.nodes[roleA].r.Authorizer().Expected(c.Node); l.Incarnation != c.Incarnation {
		t.Fatal("A replaced C's pinned incarnation")
	}
	stranger := cluster.Identity{Cluster: c.Cluster, Node: sim.UUID(41, "stranger"), Incarnation: sim.UUID(41, "s")}
	if err := w.negotiate(roleA, stranger, "a3"); err == nil {
		t.Fatal("A admitted a node outside the authority")
	}
	if _, ok := w.nodes[roleA].r.Authorizer().Expected(stranger.Node); ok {
		t.Fatal("A pinned a node outside the authority")
	}
}

// Every node dials its dependency; of A and B only the smaller node ID
// dials. Without an authority nobody dials.
func TestDialPeers(t *testing.T) {
	w := newSimWorld(t, 42)
	if w.nodes[roleA].r.DialPeers() != nil {
		t.Fatal("dialling without an authority")
	}
	w.installBare()
	a, b := w.nodes[roleA].launch, w.nodes[roleB].launch
	if got := w.nodes[roleC].r.DialPeers(); !slices.Equal(got, []record.Launch{a}) {
		t.Fatalf("C dials %v", got)
	}
	// A restarted A (same node, new incarnation) is not admitted: it dials
	// nobody, although its launch is no longer the authority's sequencer.
	stale := w.nodes[roleA].launch
	stale.Incarnation = sim.UUID(42, "restarted")
	r, err := NewReplication(stale, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Install(w.authority); err != nil {
		t.Fatal(err)
	}
	if got := r.DialPeers(); got != nil {
		t.Fatalf("an unadmitted node dials %v", got)
	}
	aDials, bDials := w.nodes[roleA].r.DialPeers(), w.nodes[roleB].r.DialPeers()
	smallerA := slices.Compare(a.Node[:], b.Node[:]) < 0
	if smallerA && (!slices.Equal(aDials, []record.Launch{b}) || bDials != nil) || !smallerA && (aDials != nil || !slices.Equal(bDials, []record.Launch{a})) {
		t.Fatalf("A dials %v, B dials %v", aDials, bDials)
	}
}

// The empty baseline needs the authority and one volume; for it, it is an
// empty root of that volume's history.
func TestEmptyBaseline(t *testing.T) {
	b := EmptyBaseline{Limits: storeLimits, MaxBytes: 1 << 20}
	if _, _, err := b.Baseline(t.Context()); err == nil {
		t.Fatal("captured without an authority")
	}
	w := newSimWorld(t, 43)
	two := w.authority
	two.Volumes = append(slices.Clone(two.Volumes), two.Volumes[0])
	if _, _, err := b.BaselineFor(t.Context(), two); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("two volumes: %v", err)
	}
	s, _, err := b.BaselineFor(t.Context(), w.authority)
	if err != nil {
		t.Fatal(err)
	}
	if s.Image.Root.Home != w.authority.Volumes[0].Volume || len(s.Image.Objects) != 1 {
		t.Fatalf("not an empty root of the volume: %+v", s.Image)
	}
}
