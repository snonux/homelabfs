package normalnode

// The restart driver (task 355, the y45 split's Y5, W1 remainder;
// Replication-protocol-W1-config.md, "Restart driver (355)"). RunRestart
// builds one recovery.Machine for the installed closure and drives it with
// RunRecovery, reporting every status through Replication under the install
// it was built for. It needs readiness gating; nothing calls it unless a
// caller asks (replication-serve only with all_origin_restart), so the
// default path is unchanged.
//
// Defaults (Paul's standing rule: fail closed, smallest scope):
//   - only a node the installed authority names as A or B with an earlier
//     incarnation is restarting (Previous is that launch); any other node,
//     or an authority naming this lifetime, has no restart to drive;
//   - the hint is the installed authority (control-root candidate (a)); the
//     etcd pointer (b) is not read;
//   - the run is bound to the install generation (ReportReadinessAt), so a
//     later install, the same authority included, stops it at its next
//     report.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// ErrNoRestart reports that this lifetime has no restart to drive: no
// installed authority, or one that names no earlier launch of this node.
var ErrNoRestart = errors.New("normalnode: no restart to drive")

// RestartConfig supplies a restart Machine's collaborators and this node's
// origin streams of the installed closure (recovery.Config). Streams gets
// the installed authority and the predecessor launch.
type RestartConfig struct {
	Excluder  recovery.Excluder
	Discovery recovery.Discovery
	Disk      recovery.Disk
	Sequencer recovery.Sequencer
	Frontend  recovery.Frontend
	Store     recovery.Store
	Observed  func() record.Time
	Streams   func(ctx context.Context, authority record.NormalAuthority, previous record.Launch) ([]record.OriginStream, error)
}

// RunRestart drives one restart pass of the installed closure and returns
// its last status. It refuses without readiness gating and returns
// ErrNoRestart when there is nothing to restart; every other error is the
// machine's, the stream lister's or a refused report.
func (n *Node) RunRestart(ctx context.Context, c RestartConfig) (recovery.Status, error) {
	if n.repl == nil || n.readiness == nil {
		return recovery.Status{}, errReadinessOff
	}
	if c.Streams == nil {
		return recovery.Status{}, fmt.Errorf("normalnode: restart without a stream lister")
	}
	authority, hash, generation, ok := n.repl.installedAt()
	if !ok {
		return recovery.Status{}, fmt.Errorf("%w: no installed authority", ErrNoRestart)
	}
	id := n.lifetime.Identity()
	successor := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	previous, ok := previousLaunch(authority, successor)
	if !ok {
		return recovery.Status{}, fmt.Errorf("%w: the installed authority names no earlier launch of node %v", ErrNoRestart, successor.Node)
	}
	streams, err := c.Streams(ctx, authority, previous)
	if err != nil {
		return recovery.Status{}, err
	}
	var attempt record.UUID
	if _, err := rand.Read(attempt[:]); err != nil {
		return recovery.Status{}, err
	}
	candidate := authority
	m, err := recovery.New(recovery.Config{Cluster: authority.Cluster, Closure: authority.Closure, Previous: previous, Successor: successor,
		Attempt: attempt, Streams: streams, Admitted: authority.Admitted, Hints: recovery.Hints{Candidate: &candidate},
		Observed: c.Observed, Excluder: c.Excluder, Discovery: c.Discovery, Disk: c.Disk, Sequencer: c.Sequencer, Frontend: c.Frontend, Store: c.Store})
	if err != nil {
		return recovery.Status{}, err
	}
	report := func(h record.Hash, s recovery.Status) error { return n.repl.ReportReadinessAt(generation, h, s) }
	return RunRecovery(ctx, report, hash, m)
}

// previousLaunch is this node's launch as A or B in authority when it is an
// earlier incarnation than successor's.
func previousLaunch(authority record.NormalAuthority, successor record.Launch) (record.Launch, bool) {
	for _, l := range []record.Launch{authority.Sequencer, authority.OwnerPartner} {
		if l.Node == successor.Node && l.Incarnation != successor.Incarnation && l.Incarnation.Valid() {
			return l, true
		}
	}
	return record.Launch{}, false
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
