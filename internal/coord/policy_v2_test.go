package coord

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// policyV1SHA256 pins the canonical format-1 bytes of policy(id(1)): EM20
// must leave the format-1 encoding byte-identical.
const policyV1SHA256 = "80c1d3bc773e03156a9f281cece3f46b94b422e6fa3a89ffb2a374d1d00a89f4"

const testAuthority = "a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0"

// policyV2 is the EM20 fixture: four admitted nodes 2, 3, 4 and 8, one pending
// node 9, and one closure (id 10) whose volume 5 has R = {2, 3, 4}.
func policyV2(clusterID fsapi.UUID) PolicyV2 {
	node := func(n byte, a cluster.Admission) cluster.Node {
		return cluster.Node{ID: id(n), Admission: a, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{192, 0, 2, n})}}
	}
	return PolicyV2{Format: 2, Mode: Normal,
		Registry: cluster.ConfigV2{Cluster: clusterID, Revision: 3, Nodes: []cluster.Node{node(2, cluster.Admitted), node(3, cluster.Admitted), node(4, cluster.Admitted), node(8, cluster.Admitted), node(9, cluster.Pending)}},
		Volumes:  []VolumeV2{{ID: id(5), History: cluster.History{Generation: id(6), Configuration: id(7), Epoch: 1, CoordinatorTerm: 1}, Closure: id(10), Replicas: []fsapi.UUID{id(2), id(3), id(4)}}},
		Recovery: []RecoveryPeer{}}
}

func movePlan() *PlacementAuthorization {
	return &PlacementAuthorization{Attempt: id(11), Trigger: TriggerPlacement, Closure: id(10), Volume: id(5), Leaving: id(4), Target: id(8), Authority: testAuthority, RegistryRevision: 3, Supersedes: []fsapi.UUID{}}
}

func TestPolicyFormat1Unchanged(t *testing.T) {
	b, err := encode(policy(id(1)))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != policyV1SHA256 {
		t.Fatalf("format-1 policy bytes changed: %x\n%s", sum, b)
	}
	var p Policy
	if err := decode(b, &p); err != nil || p.Validate() != nil {
		t.Fatalf("format-1 policy no longer loads: %v", err)
	}
	if _, err := DecodePolicyV2(b); err == nil {
		t.Fatal("format-2 decoder accepted format-1 bytes")
	}
	v2, err := EncodePolicyV2(policyV2(id(1)))
	if err != nil {
		t.Fatal(err)
	}
	var old Policy
	if err := decode(v2, &old); err == nil && old.Validate() == nil {
		t.Fatal("format-1 reader accepted format-2 bytes")
	}
}

func TestPolicyV2CanonicalRoundTrip(t *testing.T) {
	for name, p := range map[string]PolicyV2{"normal": policyV2(id(1)), "move": func() PolicyV2 { p := policyV2(id(1)); p.Placement = movePlan(); return p }()} {
		b, err := EncodePolicyV2(p)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		back, err := DecodePolicyV2(b)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		again, err := EncodePolicyV2(back)
		if err != nil || !bytes.Equal(again, b) {
			t.Fatalf("%s: round trip changed: %v", name, err)
		}
		// A reordered or re-spaced copy is not canonical and is refused.
		if _, err := DecodePolicyV2(append([]byte(" "), b...)); err == nil {
			t.Fatalf("%s: noncanonical bytes accepted", name)
		}
		if _, err := DecodePolicyV2([]byte(strings.Replace(string(b), `"Format":2`, `"Format":2,"Extra":1`, 1))); err == nil {
			t.Fatalf("%s: unknown field accepted", name)
		}
	}
}

func TestPolicyV2FourthReplicaAndPendingNode(t *testing.T) {
	p := policyV2(id(1))
	// R need not be the fixed triple: four replicas, no roles.
	p.Volumes[0].Replicas = []fsapi.UUID{id(2), id(3), id(4), id(8)}
	if err := p.Validate(); err != nil {
		t.Fatalf("four-member R refused: %v", err)
	}
	if got := p.Replicas(id(5)); len(got) != 4 {
		t.Fatalf("replicas %v", got)
	}
	// A pending node is registered but holds no replica and no admit target
	// before its registry flip.
	if err := p.CheckRecovery(id(9), id(5)); !errors.Is(err, ErrDenied) {
		t.Fatalf("pending node got recovery scope: %v", err)
	}
}

func TestPolicyV2Refusals(t *testing.T) {
	requirePolicyRefusals(t, map[string]func(*PolicyV2){
		"format 1":                   func(p *PolicyV2) { p.Format = 1 },
		"duplicate node":             func(p *PolicyV2) { p.Registry.Nodes[4].ID = id(2) },
		"R with a pending node":      func(p *PolicyV2) { p.Volumes[0].Replicas = []fsapi.UUID{id(2), id(3), id(9)} },
		"R with an unknown node":     func(p *PolicyV2) { p.Volumes[0].Replicas = []fsapi.UUID{id(2), id(3), id(12)} },
		"R with a removed node":      func(p *PolicyV2) { p.Registry.Nodes[2].Admission = cluster.Removed },
		"R with two members":         func(p *PolicyV2) { p.Volumes[0].Replicas = []fsapi.UUID{id(2), id(3)} },
		"R duplicate member":         func(p *PolicyV2) { p.Volumes[0].Replicas = []fsapi.UUID{id(2), id(3), id(3)} },
		"R unsorted":                 func(p *PolicyV2) { p.Volumes[0].Replicas = []fsapi.UUID{id(3), id(2), id(4)} },
		"duplicate volume":           func(p *PolicyV2) { p.Volumes = append(p.Volumes, p.Volumes[0]) },
		"zero epoch":                 func(p *PolicyV2) { p.Volumes[0].History.Epoch = 0 },
		"zero closure":               func(p *PolicyV2) { p.Volumes[0].Closure = fsapi.UUID{} },
		"normal with emergency peer": func(p *PolicyV2) { p.Recovery = []RecoveryPeer{{Node: id(3), Volumes: []fsapi.UUID{id(5)}}} },
		"emergency with placement": func(p *PolicyV2) {
			p.Mode, p.EmergencyGeneration, p.ServingNode, p.Placement = Emergency, id(13), id(2), movePlan()
		},
		"plan trigger 1":              func(p *PolicyV2) { p.Placement = movePlan(); p.Placement.Trigger = TriggerSequencer },
		"plan stale registry":         func(p *PolicyV2) { p.Placement = movePlan(); p.Placement.RegistryRevision = 2 },
		"plan bad authority":          func(p *PolicyV2) { p.Placement = movePlan(); p.Placement.Authority = strings.ToUpper(testAuthority) },
		"plan unknown closure":        func(p *PolicyV2) { p.Placement = movePlan(); p.Placement.Closure = id(14) },
		"move X not in R":             func(p *PolicyV2) { p.Placement = movePlan(); p.Placement.Leaving = id(8); p.Placement.Target = id(3) },
		"move D already in R":         func(p *PolicyV2) { p.Placement = movePlan(); p.Placement.Target = id(3) },
		"move D pending":              func(p *PolicyV2) { p.Placement = movePlan(); p.Placement.Target = id(9) },
		"move volume outside closure": func(p *PolicyV2) { p.Placement = movePlan(); p.Placement.Volume = id(15) },
		"move superseding":            func(p *PolicyV2) { p.Placement = movePlan(); p.Placement.Supersedes = []fsapi.UUID{id(16)} },
	})
}

func TestPolicyV2PlanRefusals(t *testing.T) {
	requirePolicyRefusals(t, map[string]func(*PolicyV2){
		"admit D pending": func(p *PolicyV2) {
			p.Placement = &PlacementAuthorization{Attempt: id(11), Trigger: TriggerAdmit, Closure: id(10), Target: id(9), Authority: testAuthority, RegistryRevision: 3, Supersedes: []fsapi.UUID{}}
		},
		"admit D in R": func(p *PolicyV2) {
			p.Placement = &PlacementAuthorization{Attempt: id(11), Trigger: TriggerAdmit, Closure: id(10), Target: id(4), Authority: testAuthority, RegistryRevision: 3, Supersedes: []fsapi.UUID{}}
		},
		"admit names a volume": func(p *PolicyV2) {
			p.Placement = &PlacementAuthorization{Attempt: id(11), Trigger: TriggerAdmit, Closure: id(10), Volume: id(5), Target: id(8), Authority: testAuthority, RegistryRevision: 3, Supersedes: []fsapi.UUID{}}
		},
		"reinstall without supersede": func(p *PolicyV2) {
			p.Placement = &PlacementAuthorization{Attempt: id(11), Trigger: TriggerPlacement, Closure: id(10), Authority: testAuthority, RegistryRevision: 3, Supersedes: []fsapi.UUID{}}
		},
	})
}

func requirePolicyRefusals(t *testing.T, cases map[string]func(*PolicyV2)) {
	t.Helper()
	for name, mutate := range cases {
		p := policyV2(id(1))
		mutate(&p)
		err := p.Validate()
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		t.Logf("%s: %v", name, err)
		if _, err := EncodePolicyV2(p); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
}

func TestPolicyV2Plans(t *testing.T) {
	plans := map[string]*PlacementAuthorization{
		"move":      movePlan(),
		"admit":     {Attempt: id(11), Trigger: TriggerAdmit, Closure: id(10), Target: id(8), Authority: testAuthority, RegistryRevision: 3, Supersedes: []fsapi.UUID{}},
		"reinstall": {Attempt: id(11), Trigger: TriggerPlacement, Closure: id(10), Authority: testAuthority, RegistryRevision: 3, Supersedes: []fsapi.UUID{id(16)}},
	}
	for name, plan := range plans {
		p := policyV2(id(1))
		p.Placement = plan
		if err := p.Validate(); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}
	if TriggerPlacement != 4 || TriggerAdmit != 5 {
		t.Fatal("placement trigger values changed")
	}
}

func TestPolicyV2Bounds(t *testing.T) {
	p := policyV2(id(1))
	p.Registry.Nodes = nil
	p.Volumes[0].Replicas = nil
	for i := 0; i < 4097; i++ {
		var n fsapi.UUID
		n[0], n[1], n[2] = 2, byte(i>>8), byte(i)
		p.Registry.Nodes = append(p.Registry.Nodes, cluster.Node{ID: n, Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{10, 1, byte(i >> 8), byte(i)})}})
		p.Volumes[0].Replicas = append(p.Volumes[0].Replicas, n)
	}
	requireErrorText(t, p.Validate(), "policy registry", "accepted 4097 nodes")
	// The registry cap makes a 4097-member R of admitted nodes impossible;
	// the count bound is checked before membership, so its own error must
	// be the one returned (review round 1, mutant m1).
	p.Registry.Nodes = p.Registry.Nodes[:4096]
	requireErrorText(t, p.Validate(), "replica count out of bounds", "accepted R of 4097")
	p.Volumes[0].Replicas = p.Volumes[0].Replicas[:4096]
	if err := p.Validate(); err != nil {
		t.Fatalf("refused R of 4096: %v", err)
	}
	q := policyV2(id(1))
	for i := 0; i < 4096; i++ {
		v := q.Volumes[0]
		v.ID[0], v.ID[1], v.ID[2] = 3, byte(i>>8), byte(i)
		q.Volumes = append(q.Volumes, v)
	}
	requireErrorText(t, q.Validate(), "too many volumes", "accepted 4097 volumes")
}

func requireErrorText(t *testing.T, err error, want, what string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: want error %q, got %v", what, want, err)
	}
}

// TestPolicyV2SmallChecks pins the policy checks that review round 1 found
// untested (mutants m20, m22, m23) and the canonical Supersedes order.
func TestPolicyV2SmallChecks(t *testing.T) {
	reinstall := func(n int) *PlacementAuthorization {
		a := &PlacementAuthorization{Attempt: id(11), Trigger: TriggerPlacement, Closure: id(10), Authority: testAuthority, RegistryRevision: 3}
		for i := 0; i < n; i++ {
			var u fsapi.UUID
			u[0], u[15] = 4, byte(i)
			a.Supersedes = append(a.Supersedes, u)
		}
		return a
	}
	p := policyV2(id(1))
	p.Placement = reinstall(32)
	if err := p.Validate(); err != nil {
		t.Fatalf("32 supersedes refused: %v", err)
	}
	p.Placement = reinstall(33)
	requireErrorText(t, p.Validate(), "placement plan identity", "33 supersedes")
	p.Placement = reinstall(2)
	p.Placement.Supersedes[0], p.Placement.Supersedes[1] = p.Placement.Supersedes[1], p.Placement.Supersedes[0]
	requireErrorText(t, p.Validate(), "not ascending and unique", "unsorted supersedes")
	p.Placement = reinstall(2)
	p.Placement.Supersedes[1] = p.Placement.Supersedes[0]
	requireErrorText(t, p.Validate(), "not ascending and unique", "duplicate supersedes")

	q := policyV2(id(1))
	q.Volumes[0].ID = id(8)
	requireErrorText(t, q.Validate(), "volume reuses node identity", "volume equal to a node")

	e := policyV2(id(1))
	e.Mode, e.EmergencyGeneration, e.ServingNode = Emergency, id(13), id(2)
	e.Recovery = []RecoveryPeer{{Node: id(3), Volumes: []fsapi.UUID{id(5)}}}
	if err := e.Validate(); err != nil {
		t.Fatalf("valid emergency policy refused: %v", err)
	}
	e.Recovery[0].Volumes = []fsapi.UUID{id(15)}
	requireErrorText(t, e.Validate(), "unknown or duplicate recovery volume", "unknown recovery volume")
}

// policyV2MoveLiteral is the format-2 golden of the move fixture, written out
// field by field so the canonical form is reviewable, not only the encoder's
// output (review round 1). UUIDs are JSON byte arrays, as in format 1.
var policyV2MoveLiteral = `{"Format":2,` +
	`"Registry":{"Cluster":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,1],"Revision":3,"Nodes":[` +
	`{"ID":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,2],"Admission":"admitted","Addresses":["192.0.2.2"]},` +
	`{"ID":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,3],"Admission":"admitted","Addresses":["192.0.2.3"]},` +
	`{"ID":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,4],"Admission":"admitted","Addresses":["192.0.2.4"]},` +
	`{"ID":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,8],"Admission":"admitted","Addresses":["192.0.2.8"]},` +
	`{"ID":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,9],"Admission":"pending","Addresses":["192.0.2.9"]}]},` +
	`"Mode":"normal","EmergencyGeneration":[0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0],"ServingNode":[0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0],"Recovery":[],` +
	`"Volumes":[{"ID":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,5],"History":{"Generation":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,6],"Configuration":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,7],"Epoch":1,"CoordinatorTerm":1},` +
	`"Closure":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,10],"Replicas":[[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,2],[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,3],[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,4]]}],` +
	`"Placement":{"Attempt":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,11],"Trigger":4,"Closure":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,10],"Volume":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,5],"Leaving":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,4],"Target":[1,0,0,0,0,0,0,0,0,0,0,0,0,0,0,8],` +
	`"Authority":"a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0","RegistryRevision":3,"Supersedes":[]}}`

// policyV2MoveSHA256 additionally pins the literal itself.
const policyV2MoveSHA256 = "248bc1e181dc0f10dbd0321887b3ad909829a3b5714749c243bb3f6ec5496f0b"

func TestPolicyV2Golden(t *testing.T) {
	sum := sha256.Sum256([]byte(policyV2MoveLiteral))
	if hex.EncodeToString(sum[:]) != policyV2MoveSHA256 {
		t.Fatalf("format-2 literal changed: %x", sum)
	}
	p := policyV2(id(1))
	p.Placement = movePlan()
	b, err := EncodePolicyV2(p)
	if err != nil || string(b) != policyV2MoveLiteral {
		t.Fatalf("encoder disagrees with the literal: %v\n%s", err, b)
	}
	back, err := DecodePolicyV2([]byte(policyV2MoveLiteral))
	if err != nil || back.Placement == nil || back.Placement.Target != id(8) {
		t.Fatalf("literal does not decode to the fixture: %v", err)
	}
}
