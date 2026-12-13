package cluster

import (
	"net/netip"
	"testing"
)

// EM23 registry hardening (Security.md SEC01, SEC10). These are local
// registry checks; the WireGuard mapping itself stays a lab item (EW4).

func dualFamily() Config {
	return Config{Cluster: testID(1), Revision: 1, Nodes: []Node{
		{ID: testID(2), Admission: Admitted, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("2001:db8::2"), netip.MustParseAddr("2001:db8:1::2")}},
		{ID: testID(3), Admission: Admitted, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.3"), netip.MustParseAddr("2001:db8::3")}},
		{ID: testID(4), Admission: Removed, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.4")}},
		{ID: testID(5), Admission: Pending, Addresses: []netip.Addr{netip.MustParseAddr("2001:db8::5")}},
	}}
}

// TestSECDualFamilyAddressMapping: one node may own an IPv4 and several IPv6
// addresses (alternate paths); each observed address maps to exactly that node
// and to no other claim.
func TestSECDualFamilyAddressMapping(t *testing.T) {
	r, err := New(dualFamily())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		addr  string
		owner byte // 0: no admitted owner
	}{
		{"192.0.2.2", 2}, {"2001:db8::2", 2}, {"2001:db8:1::2", 2},
		{"192.0.2.3", 3}, {"2001:db8::3", 3},
		{"192.0.2.4", 0},   // removed node keeps its reservation, admits nothing
		{"2001:db8::5", 0}, // pending node admits nothing
		{"192.0.2.9", 0}, {"::ffff:192.0.2.2", 0}, {"2001:db8::2%wg0", 0},
	} {
		a := netip.MustParseAddr(c.addr)
		got, ok := r.AdmittedAt(a)
		if c.owner == 0 {
			if ok {
				t.Errorf("%s mapped to %v, want no admitted owner", a, got)
			}
		} else if !ok || got != testID(c.owner) {
			t.Errorf("%s mapped to %v/%v, want node %d", a, got, ok, c.owner)
		}
		for _, claim := range []byte{2, 3, 4, 5, 6} {
			want := c.owner != 0 && claim == c.owner
			if err := r.CheckPeer(testID(1), testID(claim), a); (err == nil) != want {
				t.Errorf("CheckPeer(node %d, %s) = %v, want ok=%v", claim, a, err, want)
			}
		}
	}
	var zero Registry
	if _, ok := zero.AdmittedAt(netip.MustParseAddr("192.0.2.2")); ok {
		t.Fatal("zero registry mapped an address")
	}
}

// TestSECDuplicateIdentityAcrossNodes: one UUID cannot appear as two nodes, on
// either family, and no address (in any spelling the codec accepts) can serve
// two nodes, a node and a volume, or the cluster.
func TestSECDuplicateIdentityAcrossNodes(t *testing.T) {
	base := dualFamily
	cases := map[string]func(*Config){
		"same UUID on second family": func(c *Config) {
			c.Nodes = append(c.Nodes, Node{ID: testID(2), Admission: Admitted, Addresses: []netip.Addr{netip.MustParseAddr("2001:db8::99")}})
		},
		"same UUID removed and admitted": func(c *Config) {
			c.Nodes = append(c.Nodes, Node{ID: testID(4), Admission: Admitted, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.44")}})
		},
		"IPv6 path shared across nodes": func(c *Config) {
			c.Nodes[1].Addresses = append(c.Nodes[1].Addresses, netip.MustParseAddr("2001:db8:1::2"))
		},
		"reuse of removed reservation": func(c *Config) {
			c.Nodes[1].Addresses = append(c.Nodes[1].Addresses, netip.MustParseAddr("192.0.2.4"))
		},
		"IPv4-mapped alias of another node": func(c *Config) {
			c.Nodes[1].Addresses = append(c.Nodes[1].Addresses, netip.MustParseAddr("::ffff:192.0.2.2"))
		},
		"node UUID equals cluster": func(c *Config) {
			c.Nodes = append(c.Nodes, Node{ID: c.Cluster, Admission: Admitted, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.77")}})
		},
	}
	if _, err := New(base()); err != nil {
		t.Fatal(err)
	}
	for name, edit := range cases {
		c := base()
		edit(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// TestSECRegistryRevisionIsExplicit: revisions are positive and carried as
// given, so a replaying installer (transport.InstallRegistry) can order them.
// Rollback refusal itself is the installer's duty and is pinned in transport.
func TestSECRegistryRevisionIsExplicit(t *testing.T) {
	c := dualFamily()
	c.Revision = 0
	if _, err := New(c); err == nil {
		t.Fatal("revision zero accepted")
	}
	c.Revision = 7
	r, err := New(c)
	if err != nil || r.Revision() != 7 {
		t.Fatalf("revision %v, %v", r, err)
	}
}
