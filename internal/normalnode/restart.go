package normalnode

// The restart driver (task 355, the y45 split's Y5, W1 remainder;
// Replication-protocol-W1-config.md, "Restart driver (355)"). RunRestart
// first classifies the installed closure for this node with
// recovery.ScopeOf (Takeover G-12, "Restart scope for 7r3"), then:
//   - a restarted A reports WAITING(sequencer-transition) and a restarted B
//     WAITING(partner-transition): only er3/fr3 resume them, so no restart
//     machine is built and no collaborator is asked (review 355 round 1:
//     for A the machine's wait set would be empty, so a local proof alone
//     would pass EXCLUDING);
//   - a node that is neither (an origin, a replica, or both) runs the 7r3
//     recovery.Machine with RunRecovery, but only when the caller knows its
//     immediate predecessor launch (RestartConfig.Previous); only a lifetime
//     ordered since the first start can name it locally;
//   - a node outside S, an authority naming this lifetime itself (a first
//     start), or no installed authority has nothing to restart.
//
// It needs readiness gating; nothing calls it unless a caller asks
// (replication-serve only with its --restart flag), so the default path is
// unchanged. Every report is bound to the install generation
// (ReportReadinessAt): a later install, the same authority included,
// refuses the next report. The 7r3 machine's hint is the installed
// authority (control-root candidate (a)). An ordered start can also read
// the etcd activation (b) before asking for revocation.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// ErrNoRestart reports that this lifetime has no restart to drive.
var ErrNoRestart = errors.New("normalnode: no restart to drive")

type copyUse uint8

const (
	copyInspection copyUse = iota + 1
	copyDelivery
)

// Choose before starting either user, including before the first
// receiver open. A failed start may already have touched the copies.
// Neither a return from LOCAL_VERIFY nor a wait authorizes an advance.
func (n *Node) reserveCopies(use copyUse) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return errors.New("normalnode: closed node cannot reserve copies")
	}
	if n.copyUse != 0 && n.copyUse != use {
		return errors.New("normalnode: ordered restart and catch-up cannot share copies in one lifetime")
	}
	n.copyUse = use
	return nil
}

// RestartConfig supplies the 7r3 restart Machine's collaborators
// (recovery.Config). Previous returns this node's immediate predecessor
// launch, or false when it is not known (nothing is driven then). Streams
// gets the installed authority and that launch. A restart of A or B uses
// none of them.
type RestartConfig struct {
	Excluder  recovery.Excluder
	Discovery recovery.Discovery
	Disk      recovery.Disk
	Sequencer recovery.Sequencer
	Frontend  recovery.Frontend
	Store     recovery.Store
	// RecordExclusion replaces Store for an ordered daemon start. It
	// persists the attempt before asking for revocation, then any resulting
	// proof before inventory. With Activations it also records the full
	// report plan before submission and the proposed installation after
	// the seals. It excludes StartCatchUp for this
	// lifetime. No record grants serving rights.
	RecordExclusion bool
	// InstallReplica opts into one clean first restart under the promise
	// floor, or with ClientOptions.LabRestart into any restart after completed ones. Check the consumed plan before activation and after its reply.
	InstallReplica func(ctx context.Context, next record.Launch, verifyPlan func() error) error
	// SyncReports confirms the immutable origin prefixes before the
	// ordered driver hands any reports to the sequencer.
	SyncReports func(context.Context, []recovery.ReportPrefix) error
	// Activations supplies the G-06 pointer on ordered starts. Discovery
	// retries the read only if coordination was unavailable at startup.
	Activations ActivationReader
	Observed    func() record.Time
	Previous    func(ctx context.Context) (record.Launch, bool, error)
	// ListAfterExclusion is required if Streams reads the old disk.
	ListAfterExclusion bool
	Streams            func(ctx context.Context, authority record.NormalAuthority, previous record.Launch) ([]record.OriginStream, error)
}

// RunRestart runs one restart pass of the installed closure and returns its
// last status. It refuses without readiness gating and returns ErrNoRestart
// when there is nothing to restart; every other error is a refused report,
// the machine's or a collaborator's.
func (n *Node) RunRestart(ctx context.Context, c RestartConfig) (recovery.Status, error) {
	if n.repl == nil || n.readiness == nil {
		return recovery.Status{}, errReadinessOff
	}
	if err := ctx.Err(); err != nil {
		return recovery.Status{}, err
	}
	if c.RecordExclusion {
		if err := n.reserveCopies(copyInspection); err != nil {
			return recovery.Status{}, err
		}
	}
	authority, hash, generation, ok := n.repl.installedAt()
	if !ok {
		return recovery.Status{}, fmt.Errorf("%w: no installed authority", ErrNoRestart)
	}
	id := n.lifetime.Identity()
	successor := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	report := func(h record.Hash, s recovery.Status) error { return n.repl.ReportReadinessAt(generation, h, s) }
	switch scope := recovery.ScopeOf(authority, successor.Node); scope.Path {
	case recovery.SequencerTransition, recovery.PartnerTransition:
		return transitionHold(authority, successor, scope.Path, func(s recovery.Status) error { return report(hash, s) })
	case recovery.Restart:
	default:
		return recovery.Status{}, fmt.Errorf("%w: node %v is not in the installed authority's S", ErrNoRestart, successor.Node)
	}
	if c.Previous == nil || c.Streams == nil {
		return recovery.Status{}, fmt.Errorf("normalnode: 7r3 restart without a predecessor or a stream lister")
	}
	previous, known, err := c.Previous(ctx)
	if err != nil {
		return recovery.Status{}, err
	}
	if !known {
		return recovery.Status{}, fmt.Errorf("%w: 7r3 restart of node %v deferred: its immediate predecessor launch is not known", ErrNoRestart, successor.Node)
	}
	m, err := n.restartMachine(ctx, c, authority, previous, successor)
	if err != nil {
		return recovery.Status{}, err
	}
	return RunRecovery(ctx, report, hash, m)
}

func (n *Node) restartMachine(ctx context.Context, c RestartConfig, a record.NormalAuthority, previous, successor record.Launch) (*recovery.Machine, error) {
	var attempt record.UUID
	if _, err := rand.Read(attempt[:]); err != nil {
		return nil, err
	}
	cfg := recovery.Config{Cluster: a.Cluster, Closure: a.Closure, Previous: previous, Successor: successor,
		Attempt: attempt, Admitted: a.Admitted, Hints: recovery.Hints{Candidate: &a},
		Observed: c.Observed, Excluder: c.Excluder, Discovery: c.Discovery, Disk: c.Disk, Sequencer: c.Sequencer, Frontend: c.Frontend, Store: c.Store}
	if c.RecordExclusion {
		if err := n.recordRestart(ctx, c, a, &cfg); err != nil {
			return nil, err
		}
	}
	if c.Activations != nil {
		if !c.RecordExclusion {
			return nil, errors.New("normalnode: activation hint needs ordered restart")
		}
		p, err := restartPointer(ctx, c.Activations, a, successor.Node)
		if err != nil {
			return nil, err
		}
		cfg.Hints.Pointer = p
		if p == nil && c.Discovery != nil {
			cfg.Discovery = coordinatedDiscovery{c.Activations, a, successor.Node, c.Discovery}
		}
	}
	if c.ListAfterExclusion {
		cfg.ListStreams = func(ctx context.Context) ([]record.OriginStream, error) { return c.Streams(ctx, a, previous) }
	} else {
		streams, err := c.Streams(ctx, a, previous)
		if err != nil {
			return nil, err
		}
		cfg.Streams = streams
	}
	return recovery.New(cfg)
}

func (n *Node) recordRestart(ctx context.Context, c RestartConfig, a record.NormalAuthority, cfg *recovery.Config) error {
	prior, known, err := n.PreviousLaunch(ctx)
	if err != nil {
		return err
	}
	if !known || cfg.Previous != prior || n.formation == nil || !c.ListAfterExclusion || c.Store != nil {
		return errors.New("normalnode: recording exclusion requires ordered launches, deferred streams and no other intent store")
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	intent := restartIntent{node: n, prior: prior, successor: cfg.Successor, authority: hash, closure: a.Closure, attempt: cfg.Attempt}
	cfg.Store, cfg.SaveExclusion = intent, intent.saveExclusion
	if c.Activations != nil {
		cfg.SaveReportIntent = intent.saveReports
		cfg.SyncReports = c.syncReports
		cfg.SaveInstallPlan = intent.saveInstallPlan
		if c.InstallReplica != nil {
			if c := n.Client(); n.promises == nil || !mayReturn(len(n.PriorLaunches()), c != nil && c.restarts) {
				return ErrNotReady
			}
			plan := &replicaPlan{restartIntent: intent, activate: c.InstallReplica}
			cfg.Frontend = plan
			cfg.Store, cfg.SaveInstallPlan = plan, plan.save
		}
	}
	cfg.PriorOrder = n.PriorLaunches()
	if c.Disk != nil {
		cfg.Disk = orderedLocalDisk{Disk: c.Disk, order: cfg.PriorOrder}
	}
	return nil
}

func (c RestartConfig) syncReports(ctx context.Context, expected []recovery.ReportPrefix) error {
	if c.SyncReports == nil {
		return errors.New("normalnode: ordered report submission requires durable origins")
	}
	return c.SyncReports(ctx, expected)
}

// transitionHold reports the G-12 hold of a restarted A or B at STARTING.
// An authority naming this lifetime itself in that role is a first start,
// not a restart.
func transitionHold(authority record.NormalAuthority, successor record.Launch, path recovery.Path, report func(recovery.Status) error) (recovery.Status, error) {
	role, reason := authority.Sequencer, recovery.ReasonSequencer
	if path == recovery.PartnerTransition {
		role, reason = authority.OwnerPartner, recovery.ReasonPartner
	}
	if role == successor {
		return recovery.Status{}, fmt.Errorf("%w: the installed authority names this lifetime itself", ErrNoRestart)
	}
	s := recovery.Status{Closure: authority.Closure, Phase: recovery.Starting, Hold: recovery.Waiting, Reason: reason}
	return s, report(s)
}

// installedAt returns the installed authority, its hash and the install
// generation it was installed by, or false with none.
func (r *Replication) installedAt() (record.NormalAuthority, record.Hash, uint64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.authority == nil {
		return record.NormalAuthority{}, record.Hash{}, 0, false
	}
	return *r.authority, r.hash, r.generation, true
}

// PreviousLaunch supplies RestartConfig.Previous only with ordered lifetimes.
// A recorded predecessor may have ended before it opened a session.
func (n *Node) PreviousLaunch(ctx context.Context) (record.Launch, bool, error) {
	if err := ctx.Err(); err != nil {
		return record.Launch{}, false, err
	}
	p, known := n.lifetime.Previous()
	return record.Launch{Node: p.Node, Incarnation: p.Incarnation}, known, nil
}

// ReplicaBoot exposes only the local no-frontend evidence of ordered
// replication-only launches. It says nothing about peer revocation.
func (n *Node) ReplicaBoot(ctx context.Context) (record.UUID, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed || n.lifetime == nil {
		return record.UUID{}, false, ErrNotReady
	}
	return n.lifetime.ReplicaBoot(ctx)
}
