package normalnode

// The plan of a takeover (task ad5, T3; docs/spec/Takeover/15-the-status-of-a-takeover.md,
// "The plan of a takeover"): what D1 would find at this node now, and everything that this node
// knows to block it. It only reads: etcd with the rights of a daemon, the journals that are
// open anyway, and the RAM. It asks no other node, reserves nothing and writes nothing. What it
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
	snapshots bool   // this node has the snapshot barrier's gate
	nameless  bool   // the key all_origin_nameless_end here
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
	id := n.lifetime.Identity()
	f := planFacts{ask: ask, o: o, self: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, held: n.AdminNotInstalled(), stopped: n.adminStopped(),
		barred: n.barred(), registry: n.endpoint.RegistryRevision()}
	f.authority, f.hash, _, f.installed = n.repl.installedAt()
	if f.known = f.installed; !f.known {
		f.authority, f.hash, f.known = n.triedAuthority()
	}
	if r := n.repl.roles; r != nil {
		f.nameless = r.cfg.NamelessEnd
	}
	f.snapshots = n.repl.snapshot != nil
	f.sessions, f.peers = n.repl.planSessions()
	if !f.known {
		return f
	}
	ctx, cancel := context.WithTimeout(ctx, planReads)
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() { f.etcd = readPlanEtcd(ctx, n.takeover.attempts, f.authority.Volumes[0].Volume) })
	wg.Go(func() { f.disk = n.planDiskInTime(ctx, f.authority, f.hash) })
	wg.Wait()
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

// planEtcd is what etcd has for the volume; nil is a key that is not there. With err nothing
// of it is known.
type planEtcd struct {
	err         error
	policy      *coord.Snapshot
	grant       *coord.Allocation
	activation  *coord.ActivationRecord
	reservation *coord.ReservationRecord
	changed     bool // the policy, between the first read and the last
}

// readPlanEtcd makes four reads, each with a quorum. Grant and activation are of one revision. The policy
// is read before and behind them: an emergency that began between would be missed, and the facts be of no one moment.
func readPlanEtcd(ctx context.Context, attempts participant.Attempts, volume record.UUID) (e planEtcd) {
	reader, ok := attempts.(PlanReader)
	if !ok {
		return planEtcd{err: fmt.Errorf("%w: this node has no client for etcd", coord.ErrUnavailable)}
	}
	before, err := readPlanPolicy(ctx, reader)
	if err != nil {
		return planEtcd{err: err}
	}
	found, err := reader.Observe(ctx, volume)
	if err != nil {
		return planEtcd{err: fmt.Errorf("grant and activation: %w", err)}
	}
	e.grant, e.activation = found.Grant, found.Activation
	reservation, err := reader.GetReservation(ctx, volume)
	if err == nil {
		e.reservation = &reservation
	} else if !errors.Is(err, coord.ErrNotFound) {
		return planEtcd{err: fmt.Errorf("reservation: %w", err)}
	}
	if e.policy, err = readPlanPolicy(ctx, reader); err != nil {
		return planEtcd{err: err}
	}
	e.changed = (before == nil) != (e.policy == nil) || before != nil && before.Revision != e.policy.Revision
	return e
}

// readPlanPolicy is nil if there is none.
func readPlanPolicy(ctx context.Context, reader PlanReader) (*coord.Snapshot, error) {
	policy, err := reader.GetPolicy(ctx)
	switch {
	case errors.Is(err, coord.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("policy: %w", err)
	}
	return &policy, nil
}

// nextEpoch is what coord.Client.Reserve would give: one above everything that etcd has. It is
// zero if there is no policy to begin from, or no number left.
func (e planEtcd) nextEpoch(volume record.UUID) uint64 {
	if e.policy == nil {
		return 0
	}
	var top uint64
	for _, v := range e.policy.Policy.Registry.Volumes {
		if v.ID == volume {
			top = v.History.Epoch
		}
	}
	if top == 0 {
		return 0
	}
	if e.grant != nil {
		top = max(top, e.grant.Grant.History.Epoch)
	}
	if e.reservation != nil {
		top = max(top, e.reservation.Reservation.History.Epoch)
	}
	return top + 1 // 0 after the last one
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
	out := admin.TakeoverFound{Node: f.self.Node.String(), Launch: f.self.Incarnation.String(), Role: "none", Installed: f.installed, Sessions: f.sessions, NamelessEnd: f.nameless}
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
	for _, v := range f.authority.Volumes {
		out.Volumes = append(out.Volumes, admin.PlanVolume{Volume: v.Volume.String(), Epoch: v.Epoch, Configuration: v.Configuration.String()})
	}
	if pair, err := f.pair(); err == nil {
		out.Pair = &admin.PlanPair{A: planLaunch(pair[0]), B: planLaunch(pair[1])}
	}
	out.Etcd = f.etcd.shown(f.authority.Volumes[0].Volume)
	return out
}
