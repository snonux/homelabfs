package normalnode

// The plan of a takeover (task ad5, T3; docs/spec/Takeover/15-the-status-of-a-takeover.md,
// "The plan of a takeover"): what D1 would find at this node now, and everything that this node
// knows to block it. It only reads: etcd with the rights of a daemon, the journals that are
// open anyway, and the RAM. It asks the other node of the pair one thing, what that has of the journals
// (planOther), and it reserves nothing and writes nothing. What it
// gathers is here, what follows from it in takeover_plan_blocks.go, without a read.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// PlanReader is what a plan reads of etcd. TakeoverOptions.Attempts of a daemon is one.
type PlanReader interface {
	participant.Attempts
	GetPolicy(context.Context) (coord.Snapshot, error)
	Observe(context.Context, fsapi.UUID) (coord.Observation, error)
}

// PlanOptions are the facts that the daemon knows and the node does not.
type PlanOptions struct {
	FrontEnd bool // it serves a FUSE or NFS front end of the volume
	Whole    bool // it has the keys of a whole takeover; without them takeover-start is refused, whatever this node could serve
	Attempt  bool // its controller goes on with an attempt now
}

// ErrNoPlan: a node without ReplicationConfig.Takeover makes no plan.
var ErrNoPlan = errors.New("normalnode: a takeover plan needs all_origin_takeover")

// planReads is how long a plan reads etcd and the disk, both at once. What was not read by
// then is not known.
const planReads = 12 * time.Second

// planFacts is all that a plan rests on.
type planFacts struct {
	ask       admin.TakeoverPlanRequest
	o         PlanOptions
	self      record.Launch
	known     bool // of authority and hash: installed, or at least in this node's file
	installed bool
	authority record.NormalAuthority
	hash      record.Hash
	held      *admin.NotInstalled
	stopped   *admin.HeldAlso
	barred    error
	noBase    bool   // the authority came of a takeover, and this node lacks what it began with
	nameless  bool   // the key all_origin_nameless_end here
	runs      bool   // whether this node is set for transactions
	noServer  error  // why this launch can serve no successor; only with PlanOptions.Whole
	retires   bool   // the key all_origin_retirement here, which brings the permanent ledger
	registry  uint64 // the revision of this node's registry
	sessions  []admin.PlanSession
	peers     map[record.UUID]record.Launch // those of sessions
	etcd      planEtcd
	disk      planDisk
}

// TakeoverPlan makes a plan. An error means that there is none, never that nothing blocks.
func (n *Node) TakeoverPlan(ctx context.Context, ask admin.TakeoverPlanRequest, o PlanOptions) (admin.TakeoverPlan, error) {
	if n.takeover == nil {
		return admin.TakeoverPlan{}, ErrNoPlan
	}
	f := n.planFacts(ctx, ask, o)
	if err := context.Cause(ctx); err != nil {
		return admin.TakeoverPlan{}, fmt.Errorf("normalnode: the takeover plan was not finished: %w", err)
	}
	return f.plan(time.Now()), nil
}

// planFacts gathers the facts one after the other, so they are not of one moment.
func (n *Node) planFacts(ctx context.Context, ask admin.TakeoverPlanRequest, o PlanOptions) planFacts {
	f := n.planNode(ask, o)
	if !f.known {
		return f
	}
	ctx, cancel := context.WithTimeout(ctx, planReads)
	defer cancel()
	node := f // the reads below write to f
	var wg sync.WaitGroup
	wg.Go(func() { f.etcd = readPlanEtcd(ctx, n.takeover.attempts, f.authority.Volumes[0].Volume) })
	wg.Go(func() { f.disk = n.planDiskInTime(ctx, f.authority, f.hash) })
	var other takeover.Facts
	var otherErr error
	wg.Go(func() { other, otherErr = n.planOther(ctx, node) })
	wg.Wait()
	f.disk.other, f.disk.runs.other, f.disk.otherErr = other.Space, other.Starts, otherErr
	return f
}

// planOther is what the other node of the pair says, beside an error only what is of this authority, as D1 asks it. That is a look at its disk, and changes nothing there.
// An error is no block: takeover-start asks again.
// It is not asked while an attempt of this node runs: there is one session of this node with that one, and a new one ends that of the
// controller, with the answer that it waits for.
func (n *Node) planOther(ctx context.Context, f planFacts) (none takeover.Facts, _ error) {
	other, ok := f.other()
	switch {
	case !ok:
		return none, nil // and a block
	case n.takeover.fence == nil:
		return none, errors.New("this node runs without the keys of a whole takeover, and asks nobody")
	case f.o.Attempt:
		return none, errors.New("an attempt of this node runs, and a question beside it would break into its session. Its own looks ask for the room")
	case f.installed && !f.ready(other):
		return none, fmt.Errorf("there is no session with node %s that is ready", other)
	}
	said, err := n.TakeoverFacts(n.takeover.fence.route)(ctx, other)
	if err != nil {
		return none, err
	}
	if its, err := record.NormalAuthorityHash(said.Authority); err == nil && its == f.hash {
		none.Starts = said.Starts
	}
	none.Space, err = spaceSaid(said, f.hash)
	return none, err
}

// spaceSaid is the space in what another node said, if it runs under the authority hash.
func spaceSaid(said takeover.Facts, hash record.Hash) (*record.FactsSpace, error) {
	node := said.By.Node
	switch its, err := record.NormalAuthorityHash(said.Authority); {
	case err != nil:
		return nil, fmt.Errorf("the authority of node %s cannot be read: %w", node, err)
	case its != hash:
		return nil, fmt.Errorf("node %s runs under another authority, %x and not %x", node, its[:6], hash[:6])
	case said.Space == nil && said.Asks < record.AsksLast:
		return nil, fmt.Errorf("node %s runs an older build, which does not say it", node)
	case said.Space == nil:
		return nil, fmt.Errorf("node %s does not know all of its journals now", node)
	}
	return said.Space, nil
}

// planNode is what this node knows without etcd and without its journals.
func (n *Node) planNode(ask admin.TakeoverPlanRequest, o PlanOptions) planFacts {
	id := n.lifetime.Identity()
	f := planFacts{ask: ask, o: o, self: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, held: n.AdminNotInstalled(), stopped: n.adminStopped(),
		barred: n.barred(), registry: n.endpoint.RegistryRevision()}
	f.authority, f.hash, _, f.installed = n.repl.installedAt()
	if f.known = f.installed; !f.known {
		f.authority, f.hash, f.known = n.triedAuthority()
	}
	if r := n.repl.roles; r != nil {
		f.nameless, f.retires, f.runs = r.cfg.NamelessEnd, r.cfg.Limits.Ledger > 0, r.cfg.runs != nil
	}
	f.noBase = f.known && !takeover.First(f.authority) && !n.repl.roles.hasBaseOf(f.authority, f.hash)
	if o.Whole {
		f.noServer = n.cannotServe()
	}
	f.sessions, f.peers = n.repl.planSessions()
	return f
}

// triedAuthority is the authority that this node last tried to install, if there is one.
func (n *Node) triedAuthority() (record.NormalAuthority, record.Hash, bool) {
	n.takeover.mu.Lock()
	a := n.takeover.about
	n.takeover.mu.Unlock()
	if len(a.Volumes) == 0 {
		return a, record.Hash{}, false
	}
	hash, err := record.NormalAuthorityHash(a)
	return a, hash, err == nil
}

// planSessions are the nodes that have a session with this one, in the order of their IDs.
func (r *Replication) planSessions() ([]admin.PlanSession, map[record.UUID]record.Launch) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out, peers := []admin.PlanSession{}, map[record.UUID]record.Launch{}
	for _, s := range r.sessions {
		out = append(out, admin.PlanSession{PlanLaunch: planLaunch(s.peer), Ready: s.ready})
		peers[s.peer.Node] = s.peer
	}
	slices.SortFunc(out, func(a, b admin.PlanSession) int { return slices.Compare([]byte(a.Node), []byte(b.Node)) })
	return out, peers
}

func planLaunch(l record.Launch) admin.PlanLaunch {
	return admin.PlanLaunch{Node: l.Node.String(), Launch: l.Incarnation.String()}
}

func (e planEtcd) shown(volume record.UUID) *admin.PlanEtcd {
	if e.err != nil {
		return nil
	}
	out := &admin.PlanEtcd{NextEpoch: e.nextEpoch(volume)}
	if p := e.policy; p != nil {
		out.PolicyRevision, out.RegistryRevision = p.Revision, p.Policy.Registry.Revision
	}
	if g := e.grant; g != nil {
		out.GrantRevision, out.GrantEpoch, out.GrantConfiguration = g.Revision, g.Grant.History.Epoch, g.Grant.History.Configuration.String()
	}
	if a := e.activation; a != nil {
		out.ActivationRevision, out.ActivatedAuthority = a.Revision, a.Activation.Authority
	}
	if r := e.reservation; r != nil {
		out.ReservedBy, out.ReservedEpoch = r.Reservation.Attempt.String(), r.Reservation.History.Epoch
	}
	return out
}

const planNote = "This plan is what one node saw while it was made. It promises nothing about a later moment, it changed nothing, and nothing stops, starts or is reserved because of it. " +
	"NO_BLOCK_FOUND is no yes: not_known lists what this node cannot tell. Make the plan at the other node that lives, too."

// plan is the answer to the operator.
func (f planFacts) plan(now time.Time) admin.TakeoverPlan {
	p := admin.TakeoverPlan{Note: planNote, Verdict: admin.PlanNoBlock, At: now.UTC().Format(time.RFC3339), Blocks: f.blocks(), NotKnown: f.notKnown(), Found: f.found()}
	if len(p.Blocks) > 0 {
		p.Verdict = admin.PlanBlocked
	}
	return p
}

func (f planFacts) found() admin.TakeoverFound {
	out := admin.TakeoverFound{Node: f.self.Node.String(), Launch: f.self.Incarnation.String(), Role: "none", Installed: f.installed, Sessions: f.sessions, NamelessEnd: f.nameless, Retirement: f.retires}
	if out.Sessions == nil {
		out.Sessions = []admin.PlanSession{}
	}
	out.Slots = f.disk.shown()
	if !f.known {
		return out
	}
	if out.Role = roleOf(f.authority, f.self.Node); out.Role == "" {
		if out.Role = "none"; slices.Contains(f.authority.Admitted, f.self.Node) {
			out.Role = "C"
		}
	}
	a, b := planLaunch(f.authority.Sequencer), planLaunch(f.authority.OwnerPartner)
	out.Authority, out.ManifestVersion, out.A, out.B = hex.EncodeToString(f.hash[:]), f.authority.ManifestVersion, &a, &b
	out.TakenOver = record.TakenOver(f.authority)
	for _, v := range f.authority.Volumes {
		out.Volumes = append(out.Volumes, admin.PlanVolume{Volume: v.Volume.String(), Epoch: v.Epoch, Configuration: v.Configuration.String()})
	}
	if pair, err := f.pair(); err == nil {
		out.Pair = &admin.PlanPair{A: planLaunch(pair[0]), B: planLaunch(pair[1])}
	}
	out.Etcd = f.etcd.shown(f.authority.Volumes[0].Volume)
	return out
}
