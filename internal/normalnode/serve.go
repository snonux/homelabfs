package normalnode

import (
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Serve-path support (task 435, R11; Replication-protocol.md, "Daemon serve
// path (R11)"). Everything here is reached only with the all-origin wiring
// enabled; the default path builds none of it.

// CarrierOptions asks Start to build this lifetime's SessionCarrier over its
// Replication and to make it the role state's Carrier. Planner and Observe
// may be nil. Without a Planner, client or explicit PlanSnapshotRequests
// option the carrier refuses every REQUEST (G-09).
type CarrierOptions struct {
	Planner Planner
	Observe func(record.NormalControl)
}

// Installed reports whether an authority is installed.
func (r *Replication) Installed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.authority != nil
}

// installedHash is the hash of the installed authority, if there is one.
func (r *Replication) installedHash() (record.Hash, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hash, r.authority != nil
}

// SessionWith returns the bound session with peer node (READY or not). A
// closed session is forgotten, so a serve loop redials it.
func (r *Replication) SessionWith(node fsapi.UUID) (fsapi.UUID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, s := range r.sessions {
		if s.peer.Node == node {
			return id, true
		}
	}
	return fsapi.UUID{}, false
}

// DialPeers returns the dependencies this node dials under the installed
// authority: A for a node other than A and B for A, except that of the
// mutual pair A-B only the node with the smaller node ID dials (a second
// session of a peer would replace the first). Nil without an admitted
// authority. In a mesh (joinMesh) it also dials every other admitted node that
// is not A and has a larger node ID; its incarnation is zero while unknown.
func (r *Replication) DialPeers() []record.Launch {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.authority == nil || r.auth.Permitted(r.local) == 0 {
		return nil
	}
	a := r.authority
	dep := a.Sequencer
	if r.local == a.Sequencer {
		dep = a.OwnerPartner
	}
	var peers []record.Launch
	mutual := r.local == a.Sequencer || r.local == a.OwnerPartner
	if !mutual || slices.Compare(r.local.Node[:], dep.Node[:]) <= 0 {
		peers = append(peers, dep)
	}
	if !r.mesh || r.local == a.Sequencer {
		return peers
	}
	for _, node := range a.Admitted {
		if node != a.Sequencer.Node && slices.Compare(r.local.Node[:], node[:]) < 0 {
			l, _ := r.auth.Expected(node)
			peers = append(peers, record.Launch{Node: node, Incarnation: l.Incarnation})
		}
	}
	return peers
}

// joinMesh makes this node open sessions with every admitted node, not only
// with the one it depends on (task gb5): each replica gets every creator's
// frames from that creator and tells every node its checkpoints. The rule is
// the same on all nodes of the cluster, or a pair may never meet.
func (r *Replication) joinMesh() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mesh = true
}

// pinFirst installs, on A only (but see joinMesh), the first incarnation of a node other than
// A and B that negotiates under the installed authority (owner default of
// task 435, standing rule; spec "Daemon serve path (R11)"): A's own launch
// is bound into the authority, so A served every lifetime of that node that
// could hold a grant of this closure. An expectation once installed is
// never replaced here: a later incarnation is refused until reconciliation
// (RC work) installs it.
//
// In a mesh every node pins so. Such a peer gets no role here (only A takes a
// REQUEST, only A and B are memory), only frames and a say about its own copies.
// What it says is a durable fact of its disk, which a later lifetime of that
// node still has; so an old lifetime pinned first does no harm.
//
// A node that a takeover gave up has no right at any node (ErrKeepsCopies), or only one launch of it has (claimLocked), so each of its launches is taken, one after the other
// (transport.Endpoint.AnyLaunch).
func (r *Replication) pinFirst(peer cluster.Identity) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.authority
	if r.closed || a == nil || r.local != a.Sequencer && !r.mesh || peer.Cluster != a.Cluster || !slices.Contains(a.Admitted, peer.Node) ||
		peer.Node == a.Sequencer.Node || peer.Node == a.OwnerPartner.Node {
		return
	}
	if _, ok := r.auth.Expected(peer.Node); ok && !r.roles.succeeds(r.hash).without(peer.Node) {
		return
	}
	_ = r.auth.ExpectIncarnation(record.Launch{Node: peer.Node, Incarnation: peer.Incarnation}) // a refusal leaves Negotiate to refuse
}

// endpointAuthorizer is the Authorizer a Normal Endpoint of this lifetime
// uses: the normal-role Authorizer, with A's first-seen pin before each
// negotiation.
type endpointAuthorizer struct{ r *Replication }

// Check leaves a live message that arrives before the peer's READY to the
// carrier, which holds it and checks it then (SessionCarrier.receive).
func (e endpointAuthorizer) Check(peer cluster.Identity, f transport.Frame, d transport.Direction) error {
	if e.r.excluding(peer.Node) {
		return ErrNotReady
	}
	if d == transport.Incoming && e.r.auth.AwaitsReady(peer, f) {
		return nil
	}
	return e.r.auth.Check(peer, f, d)
}

func (e endpointAuthorizer) Advertise() ([]byte, error) { return e.r.auth.Advertise() }

func (e endpointAuthorizer) Negotiate(peer cluster.Identity, session fsapi.UUID, descriptor []byte) error {
	if e.r.excluding(peer.Node) {
		return ErrNotReady
	}
	e.r.pinFirst(peer)
	return e.r.auth.Negotiate(peer, session, descriptor)
}

// Carrier returns the SessionCarrier Start built (ReplicationConfig.Carrier),
// or nil.
func (n *Node) Carrier() *SessionCarrier { return n.carrier }

// Identity is this node's lifetime identity (cluster, node, incarnation).
func (n *Node) Identity() cluster.Identity { return n.lifetime.Identity() }

// Cluster is the cluster of this node's lifetime.
func (n *Node) Cluster() fsapi.UUID { return n.lifetime.Identity().Cluster }

// InstallAuthority installs the authority file when none is installed yet
// and reports whether one is installed. An authority installed while the
// node runs (homelabfs authority-install) is so picked up without a
// restart; an installed authority is never replaced (R17/R19). A file that
// is present but not canonical, not private or of another cluster is an
// error and installs nothing.
//
// It does not end at a stop. A daemon calls InstallAuthorityWithin.
func (n *Node) InstallAuthority() (bool, error) {
	return n.InstallAuthorityWithin(context.Background())
}

// InstallAuthorityWithin is InstallAuthority, which ends with ctx's error once ctx ends
// before the install changes anything: the looks at the disk can take long (S1).
func (n *Node) InstallAuthorityWithin(ctx context.Context) (bool, error) {
	if n.repl == nil {
		return false, fmt.Errorf("normalnode: replication wiring off")
	}
	if n.emergencyActive {
		return false, ErrEmergencyActive
	}
	n.installMu.Lock()
	defer n.installMu.Unlock()
	if n.repl.Installed() {
		return true, nil
	}
	authority, ok, err := LoadAuthorityFile(n.authorityFile)
	if err == nil && ok && authority.Cluster != n.Cluster() {
		err = fmt.Errorf("installed authority names another cluster")
	}
	switch {
	case err != nil:
		n.takeover.hold(HeldFile, err)
		return false, err
	case !ok:
		n.takeover.hold(HeldNoAuthority, nil)
		return false, nil
	}
	if err := n.heldRestored(ctx, authority); err != nil {
		return false, err
	}
	switch {
	case n.takeover != nil:
		_, err := n.installOrHold(ctx, authority)
		return err == nil, err
	}
	if err := n.refuseStoppedGates(ctx, authority); err != nil {
		return false, err // before the promise floor writes anything, as the next one
	}
	if err := n.refuseEarlierData(ctx, authority); err != nil {
		return false, err // before the promise floor writes anything
	}
	// The grant read is bounded by the coordination client's own deadline too;
	// without a floor it is skipped.
	if err := n.promiseStartup(ctx, authority); err != nil {
		return false, err
	}
	err = n.repl.install(ctx, authority)
	return err == nil, err
}
