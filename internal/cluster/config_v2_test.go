package cluster

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
)

// v1Literal pins the static config v1 bytes: EM20 must not change how they
// load. Its SHA-256 is fixed so an edit to the fixture itself is visible.
const (
	v1Literal = `{"format_version":1,"cluster_id":"00000000-0000-0000-0000-000000000001","registry_revision":1,` +
		`"nodes":[{"node_id":"00000000-0000-0000-0000-000000000002","admission":"admitted","replication_addresses":["192.0.2.1"]},` +
		`{"node_id":"00000000-0000-0000-0000-000000000003","admission":"admitted","replication_addresses":["192.0.2.2"]},` +
		`{"node_id":"00000000-0000-0000-0000-000000000004","admission":"admitted","replication_addresses":["2001:db8::3"]}],` +
		`"volumes":[{"volume_id":"00000000-0000-0000-0000-000000000005","generation":"00000000-0000-0000-0000-000000000006",` +
		`"configuration":"00000000-0000-0000-0000-000000000007","epoch":1,"coordinator_term":1,"members":[` +
		`{"node_id":"00000000-0000-0000-0000-000000000002","role":"primary"},{"node_id":"00000000-0000-0000-0000-000000000003","role":"sync"},` +
		`{"node_id":"00000000-0000-0000-0000-000000000004","role":"async"}]}]}`
	v1LiteralSHA256 = "dbe0af67ab52821232026f6558348cfc8a4ebcdd18cb9b5454c4bbc47c945924"
	// v2Literal is the canonical static config v2 golden: three admitted
	// nodes and a fourth registered pending. No volumes and no R.
	v2Literal = `{"format_version":2,"cluster_id":"00000000-0000-0000-0000-000000000001","registry_revision":2,` +
		`"nodes":[{"node_id":"00000000-0000-0000-0000-000000000002","admission":"admitted","replication_addresses":["192.0.2.1"]},` +
		`{"node_id":"00000000-0000-0000-0000-000000000003","admission":"admitted","replication_addresses":["192.0.2.2"]},` +
		`{"node_id":"00000000-0000-0000-0000-000000000004","admission":"admitted","replication_addresses":["2001:db8::3"]},` +
		`{"node_id":"00000000-0000-0000-0000-000000000008","admission":"pending","replication_addresses":["192.0.2.4"]}]}`
)

func testConfigV2() ConfigV2 {
	c := testConfig()
	nodes := append(c.Nodes, Node{ID: testID(8), Admission: Pending, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.4")}})
	return ConfigV2{Cluster: c.Cluster, Revision: 2, Nodes: nodes}
}

func TestStaticConfigV1Unchanged(t *testing.T) {
	sum := sha256.Sum256([]byte(v1Literal))
	if hex.EncodeToString(sum[:]) != v1LiteralSHA256 {
		t.Fatalf("v1 fixture changed: %x", sum)
	}
	if v1Literal != configJSON(t) {
		t.Fatal("v1 literal differs from the v1 test encoder")
	}
	name := filepath.Join(t.TempDir(), "v1.json")
	writeTestFile(t, name, v1Literal)
	c, err := (JSONFile{Path: name}).Load(context.Background())
	if err != nil || fmt.Sprint(c) != fmt.Sprint(testConfig()) {
		t.Fatalf("v1 load changed: %v", err)
	}
	if _, err := (JSONFileV2{Path: name}).LoadV2(context.Background()); err == nil {
		t.Fatal("v2 loader accepted a v1 file")
	}
}

func TestStaticConfigV2Golden(t *testing.T) {
	got, err := EncodeConfigV2(testConfigV2())
	if err != nil || string(got) != v2Literal {
		t.Fatalf("encoder disagrees with the golden: %v\n%s", err, got)
	}
	name := filepath.Join(t.TempDir(), "v2.json")
	writeTestFile(t, name, v2Literal)
	c, err := (JSONFileV2{Path: name}).LoadV2(context.Background())
	if err != nil || fmt.Sprint(c) != fmt.Sprint(testConfigV2()) {
		t.Fatalf("v2 load: %v", err)
	}
	if _, err := (JSONFile{Path: name}).Load(context.Background()); err == nil {
		t.Fatal("v1 loader accepted a v2 file")
	}
	r, err := NewV2(c)
	if err != nil {
		t.Fatal(err)
	}
	// Pending D holds nothing: no transport, no origin, no placement.
	if err := r.CheckPeer(testID(1), testID(8), netip.MustParseAddr("192.0.2.4")); err == nil {
		t.Fatal("pending node passed the peer check")
	}
	if err := r.CheckPeer(testID(1), testID(2), netip.MustParseAddr("192.0.2.1")); err != nil {
		t.Fatal(err)
	}
	// A v2 registry carries no R: every assignment and origin check refuses.
	if err := r.CheckAssignment(testID(1), testID(2), testID(5), testConfig().Volumes[0].History, Primary); err == nil {
		t.Fatal("v2 registry granted a fixed role")
	}
	if err := r.CheckOrigin(testID(1), testID(2), testID(5), testConfig().Volumes[0].History); err == nil {
		t.Fatal("v2 registry granted origin eligibility")
	}
}

func TestStaticConfigV2Refusals(t *testing.T) {
	cases := []struct{ name, raw string }{
		{"duplicate node", strings.Replace(v2Literal, `000000000008","admission":"pending"`, `000000000002","admission":"pending"`, 1)},
		{"duplicate address", strings.Replace(v2Literal, `"192.0.2.4"`, `"192.0.2.1"`, 1)},
		{"volumes listed (R is never static)", strings.Replace(v2Literal, `]}]}`, `]}],"volumes":[]}`, 1)},
		{"format 1", strings.Replace(v2Literal, `"format_version":2`, `"format_version":1`, 1)},
		{"format 3", strings.Replace(v2Literal, `"format_version":2`, `"format_version":3`, 1)},
		{"unknown admission", strings.Replace(v2Literal, `"pending"`, `"joining"`, 1)},
		{"zero revision", strings.Replace(v2Literal, `"registry_revision":2`, `"registry_revision":0`, 1)},
		{"duplicate key", strings.Replace(v2Literal, `"registry_revision":2`, `"registry_revision":2,"registry_revision":2`, 1)},
		{"no nodes", v2Literal[:strings.Index(v2Literal, `"nodes"`)] + `"nodes":[]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name := filepath.Join(t.TempDir(), "v2.json")
			writeTestFile(t, name, tc.raw)
			if _, err := (JSONFileV2{Path: name}).LoadV2(context.Background()); err == nil {
				t.Fatal("accepted invalid v2 config")
			}
		})
	}
}

func TestStaticConfigV2NodeBound(t *testing.T) {
	c := ConfigV2{Cluster: testID(1), Revision: 1}
	for i := 0; i < 4097; i++ {
		id := testID(0)
		id[0], id[1], id[2] = 0x40, byte(i>>8), byte(i)
		addr := netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)})
		c.Nodes = append(c.Nodes, Node{ID: id, Admission: Admitted, Addresses: []netip.Addr{addr}})
	}
	if _, err := NewV2(c); err == nil {
		t.Fatal("accepted 4097 nodes")
	}
	c.Nodes = c.Nodes[:4096]
	if _, err := NewV2(c); err != nil {
		t.Fatalf("refused 4096 nodes: %v", err)
	}
	if _, err := EncodeConfigV2(ConfigV2{Cluster: testID(1), Revision: 1, Nodes: append(c.Nodes, c.Nodes[0])}); err == nil {
		t.Fatal("encoded a config with more than 4096 nodes")
	}
}

func TestAdmitV2(t *testing.T) {
	c := testConfigV2()
	next, err := AdmitV2(c, testID(8))
	if err != nil {
		t.Fatal(err)
	}
	if next.Revision != c.Revision+1 || next.Nodes[3].Admission != Admitted || c.Nodes[3].Admission != Pending {
		t.Fatalf("admit did not produce a new revision with D admitted: %+v", next)
	}
	r, err := NewV2(next)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.CheckPeer(testID(1), testID(8), netip.MustParseAddr("192.0.2.4")); err != nil {
		t.Fatalf("admitted D failed the peer check: %v", err)
	}
	for name, id := range map[string]byte{"already admitted": 2, "unknown": 9} {
		if _, err := AdmitV2(c, testID(id)); err == nil {
			t.Errorf("%s: admitted", name)
		}
	}
	removed := testConfigV2()
	removed.Nodes[3].Admission = Removed
	if _, err := AdmitV2(removed, testID(8)); err == nil {
		t.Error("removed node re-admitted")
	}
}
