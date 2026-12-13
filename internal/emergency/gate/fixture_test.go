package gate

import (
	"net/netip"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// The fixtures build one 2.0 cluster 01 with members 44 (designated), 55
// (barred, later the recovery-only grantee) and 66 (barred), one closure 99
// of volume 11. Incarnations are node+1, launches node+2.

const (
	nodeA = 0x44 // designated
	nodeB = 0x55 // grantee when a grant is installed
	nodeC = 0x66 // always barred
)

func id(b byte) em.UUID {
	var u em.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func fid(b byte) fsapi.UUID { return fsapi.UUID(id(b)) }

func hash(b byte) [32]byte {
	var h [32]byte
	for i := range h {
		h[i] = b
	}
	return h
}

func launch(node byte) em.NodeLaunch {
	return em.NodeLaunch{Node: id(node), Incarnation: id(node + 1), Launch: id(node + 2)}
}

func ident(node byte) cluster.Identity {
	return cluster.Identity{Cluster: fid(1), Node: fid(node), Incarnation: fid(node + 1)}
}

func members() []em.UUID { return []em.UUID{id(nodeA), id(nodeB), id(nodeC)} }

func scope() em.Scope {
	return em.Scope{Closures: []em.ClosureKey{{Closure: id(0x99), Version: 1, Volumes: []em.UUID{id(0x11)}}}}
}

func budget() em.Budget {
	return em.Budget{
		TotalBytes:   1000,
		PerVolume:    []em.VolumeBudget{{Volume: id(0x11), Ceiling: 500, StopAt: 400, Reserve: 50}},
		ReserveBytes: 10, QueueBytes: 10, GraphBytes: 10, ArchiveBytes: 10, StagingBytes: 10,
		Deadline: em.Time{Seconds: 1700000900},
	}
}

func ref(kind em.Kind, b byte) em.ObjectRef {
	return em.ObjectRef{Kind: kind, Length: 100, SHA256: hash(b)}
}

func refp(kind em.Kind, b byte) *em.ObjectRef { r := ref(kind, b); return &r }

// genesis is the ENROLLED record (normal mode).
func genesis() em.Control {
	return em.Control{Registry: id(0x0a), Cluster: id(1), Run: id(2), Revision: 1,
		Transition: id(0x30), Generation: id(0x22), Designated: id(nodeA), Phase: em.PhaseEnrolled,
		Scope: scope(), Budget: budget(),
		Coordination: em.Coordination{Lineage: id(0x0c), Predecessors: []em.UUID{id(0x0b)}, ConfigurationSHA256: hash(0xcf)}}
}

// active is an EMERGENCY_ACTIVE record at revision rev with the designated
// current launch of node A.
func active(rev uint64) em.Control {
	c := genesis()
	c.Revision, c.Previous, c.Phase = rev, refp(em.KindControl, byte(rev)), em.PhaseEmergencyActive
	c.Generation, c.Transition = id(0x23), id(0x31)
	c.Plan, c.Approval = refp(em.KindPlan, 0xa1), refp(em.KindApproval, 0xa2)
	cur := launch(nodeA)
	c.Current = &cur
	return c
}

func encode(t *testing.T, c em.Control) ([]byte, em.ObjectRef) {
	t.Helper()
	b, err := em.EncodeControlObject(c, em.Minor20)
	if err != nil {
		t.Fatal(err)
	}
	r, err := registry.ObjectRefOf(b)
	if err != nil {
		t.Fatal(err)
	}
	return b, r
}

// grant is a recovery-only grant of the grantee's launch from designated A.
func grant(t *testing.T, c em.Control, cref em.ObjectRef, grantee byte) ([]byte, em.ObjectRef, em.Grant) {
	t.Helper()
	return grantWith(t, c, cref, grantee, func(*em.Grant) {})
}

// grantWith is grant with mutate applied before encoding.
func grantWith(t *testing.T, c em.Control, cref em.ObjectRef, grantee byte, mutate func(*em.Grant)) ([]byte, em.ObjectRef, em.Grant) {
	t.Helper()
	g := em.Grant{Registry: c.Registry, Cluster: c.Cluster, Generation: c.Generation, Grant: id(0x77),
		Predecessor: cref, Plan: *c.Plan, Approval: *c.Approval, Role: em.GrantRecoveryOnly,
		Launch: launch(grantee), Scope: scope(), Source: id(nodeA),
		Capabilities: em.CapRecoveryReceive | em.CapRecoveryReport, SessionRevision: 1,
		Staging: id(0x78), Budget: budget()}
	mutate(&g)
	b, err := em.EncodeGrantObject(g, em.Minor20)
	if err != nil {
		t.Fatal(err)
	}
	r, err := registry.ObjectRefOf(b)
	if err != nil {
		t.Fatal(err)
	}
	return b, r, g
}

func revocation(t *testing.T, c em.Control, gref em.ObjectRef) ([]byte, em.ObjectRef) {
	t.Helper()
	v := em.Revocation{Registry: c.Registry, Cluster: c.Cluster, Generation: c.Generation, Grant: gref,
		Predecessor: *c.Previous, Plan: *c.Plan, Approval: *c.Approval, SessionRevision: 2,
		Reason: em.RevokeAdministrator, ExcludedLaunch: launch(nodeB), Evidence: ref(em.KindLaunchEvidence, 0xe8)}
	b, err := em.EncodeRevocationObject(v, em.Minor20)
	if err != nil {
		t.Fatal(err)
	}
	r, err := registry.ObjectRefOf(b)
	if err != nil {
		t.Fatal(err)
	}
	return b, r
}

func clusterConfig() cluster.Config {
	return cluster.Config{Cluster: fid(1), Revision: 1, Nodes: []cluster.Node{
		{ID: fid(nodeA), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.2")}},
		{ID: fid(nodeB), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.3")}},
		{ID: fid(nodeC), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.4")}},
	}, Volumes: []cluster.Volume{{ID: fid(0x11), History: cluster.History{Generation: fid(6), Configuration: fid(7), Epoch: 1, CoordinatorTerm: 1},
		Members: []cluster.Member{{Node: fid(nodeA), Role: cluster.Primary}, {Node: fid(nodeB), Role: cluster.Sync}, {Node: fid(nodeC), Role: cluster.Async}}}}}
}

// mirror is the etcd emergency policy mirror of active(): generation 23,
// serving node A, recovery peers as given.
func mirror(peers ...coord.RecoveryPeer) *coord.Policy {
	return &coord.Policy{Format: 1, Registry: clusterConfig(), Mode: coord.Emergency,
		EmergencyGeneration: fid(0x23), ServingNode: fid(nodeA), Recovery: peers}
}

func normalMirror() *coord.Policy {
	return &coord.Policy{Format: 1, Registry: clusterConfig(), Mode: coord.Normal}
}

func peerB() coord.RecoveryPeer {
	return coord.RecoveryPeer{Node: fid(nodeB), Volumes: []fsapi.UUID{fid(0x11)}}
}

type granted struct {
	policy Policy
	grant  em.UUID
}

// grantFor is active(7) with one recovery-only grant to grantee, mirrored.
func grantFor(t *testing.T, grantee byte) granted {
	t.Helper()
	act := active(7)
	gb, gref, g := grant(t, act, ref(em.KindControl, 6), grantee)
	act.Grants = []em.ObjectRef{gref}
	b, _ := encode(t, act)
	m := mirror(coord.RecoveryPeer{Node: fid(grantee), Volumes: []fsapi.UUID{fid(0x11)}})
	return granted{policy: Policy{Minor: em.Minor20, Control: b, Objects: map[em.ObjectRef][]byte{gref: gb}, Mirror: m}, grant: g.Grant}
}
