package daemoncli

// The restart driver on the replication serve path (task 355, the y45
// split's Y5; Replication-protocol-W1-config.md, "Restart driver (355)").
// The --restart flag of replication-serve, off by default and only with
// all_origin_readiness, runs one normalnode.RunRestart pass after the node
// and its admin socket start. The separate ordered port must be selected
// from first launch. Only --restart requests the pass itself.
//
// What a pass does (normalnode.RunRestart, Takeover G-12): a restarted A
// reports WAITING(sequencer-transition) and a restarted B
// WAITING(partner-transition), through the readiness gate (observable over
// the admin socket), and never builds a restart machine. A node that is
// neither needs its immediate predecessor for the 7r3 machine. Only ordered launches from the
// first lifetime supply one. Otherwise the pass logs that
// there is nothing to restart.
//
// A separate opt-in control session confirms exclusion and verifies the
// installed authority against continuous A. Without it the driver waits at
// EXCLUDING. With promises and matching coordination, a first empty
// replica can install its report and rejoin after A acknowledges coverage.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
)

// errRestartNotWired refuses an unavailable restart step.
var errRestartNotWired = errors.New("replication-serve: restart step not wired in the daemon (fail closed)")

// serveRestart runs one restart pass with --restart. A node
// with nothing to restart, and every failure, is logged; neither stops the
// daemon. Only a completed pass may open the gate.
func (s *replicationServe) serveRestart(ctx context.Context) {
	if !s.opts.restart {
		return
	}
	cfg := s.restartConfig()
	if peer, ok := cfg.Excluder.(*restartExchange); ok {
		defer peer.close()
	}
	st, err := s.node.RunRestart(ctx, cfg)
	disk, ok := cfg.Disk.(*restartDisk)
	if installed, live := cfg.Disk.(*installReplica); live {
		disk, ok = installed.restartDisk, true
	}
	if ok {
		err = errors.Join(err, disk.traceLoss(ctx, s.journal, st))
	}
	switch {
	case errors.Is(err, normalnode.ErrNoRestart):
		s.log.Info("restart driver: nothing to restart", "reason", err.Error())
	case err != nil:
		s.log.Warn("restart driver failed (fail closed)", "error", err.Error(), "phase", st.Phase.String(), "hold", int(st.Hold), "reason", st.Reason)
	default:
		if st.Phase == recovery.Serving && s.returned != nil {
			close(s.returned)
		}
		s.log.Info("restart driver stopped", "phase", st.Phase.String(), "hold", int(st.Hold), "reason", st.Reason)
	}
}

func (s *replicationServe) restartConfig() normalnode.RestartConfig {
	if !s.opts.orderLaunches {
		return daemonRestart(s.journal, s.ownJournal())
	}
	cfg := orderedRestart(s.journal, s.ownJournal(), s.opts.journals)
	cfg.Previous = s.node.PreviousLaunch
	cfg.Excluder = replicaExclusion{node: s.node}
	if s.recoveryEndpoint != nil {
		peer := &restartExchange{replicaExclusion: replicaExclusion{node: s.node}, service: s}
		cfg.Excluder, cfg.Discovery = peer, peer
	}
	cfg.Activations = s.restartReader()
	if peer, ok := cfg.Excluder.(*restartExchange); ok && cfg.Activations != nil && s.node.Promises() != nil {
		d := &installReplica{restartDisk: cfg.Disk.(*restartDisk), exchange: peer, reader: cfg.Activations}
		d.floorOf = func() *record.ReportFloor { return peer.floor }
		cfg.Sequencer, cfg.Disk, cfg.InstallReplica = d, d, d.activate
	}
	return cfg
}

// Only this deployment can attest no local or guest frontend. The NFS server of
// the lab mount is in this process and has no mount of its own. A missing
// kernel identity leaves a gap, also for every later start.
func (s *replicationServe) orderedBoot(r normalnode.ReplicationConfig) fsapi.UUID {
	if !s.opts.orderLaunches || s.opts.assemble != nil || s.emergency != nil ||
		!r.Enabled || r.Readiness == nil || r.Client != nil && !r.Client.LabRestart {
		return fsapi.UUID{}
	}
	read := s.opts.replicaBoot
	if read == nil {
		read = bootID
	}
	txt := read()
	var id fsapi.UUID
	if len(txt) != hex.EncodedLen(len(id)) {
		return fsapi.UUID{}
	}
	if _, err := hex.Decode(id[:], []byte(txt)); err != nil {
		return fsapi.UUID{}
	}
	return id
}

type replicaExclusion struct {
	unprovenExclusion // still no Revoke confirmations
	node              *normalnode.Node
}

func (r replicaExclusion) Local(ctx context.Context) (recovery.LocalFacts, bool, error) {
	boot, ok, err := r.node.ReplicaBoot(ctx)
	if !ok || err != nil {
		return recovery.LocalFacts{}, false, err
	}
	return recovery.LocalFacts{Boot: boot, LocalCache: segment.CacheBootChanged, Clients: segment.ClientsNone}, true, nil
}

// daemonRestart is the serve path's fail-closed restart configuration over
// the journal root; current is this lifetime's journal, never a predecessor
// stream.
func daemonRestart(journal segment.Backend, current fsapi.UUID) normalnode.RestartConfig {
	return normalnode.RestartConfig{Excluder: unprovenExclusion{}, Discovery: unwiredRestart{}, Disk: unwiredRestart{}, Sequencer: unwiredRestart{},
		Frontend: unwiredRestart{}, Store: exclusionIntents{}, Observed: func() record.Time { return fsapi.WallClock{}.Now() },
		Previous: unknownPredecessor, ListAfterExclusion: true,
		Streams: func(ctx context.Context, a record.NormalAuthority, previous record.Launch) ([]record.OriginStream, error) {
			return normalnode.EarlierStreams(ctx, journal, a, previous.Node, current)
		}}
}

// unknownPredecessor is the default predecessor lookup: the lifetime store
// keeps one unordered file per incarnation, so the immediate predecessor
// launch is never known (7r3 deferred).
func unknownPredecessor(ctx context.Context) (record.Launch, bool, error) {
	return record.Launch{}, false, ctx.Err()
}

// unprovenExclusion is the default Excluder: it has no recovery-only
// session, so no node confirms revocation, and no local cache or client
// proof, so facts 2 and 3 are never proven. Silence is never exclusion.
type unprovenExclusion struct{}

func (unprovenExclusion) Revoke(ctx context.Context, _ []record.UUID) ([]record.Launch, error) {
	return nil, ctx.Err()
}

func (unprovenExclusion) Local(ctx context.Context) (recovery.LocalFacts, bool, error) {
	return recovery.LocalFacts{}, false, ctx.Err()
}

// unwiredRestart refuses every collaborator past EXCLUDING.
type unwiredRestart struct{}

func (unwiredRestart) Discover(context.Context) (recovery.Discovered, error) {
	return recovery.Discovered{}, errRestartNotWired
}

func (unwiredRestart) Scan(context.Context, record.OriginStream) (recovery.Scan, error) {
	return recovery.Scan{}, errRestartNotWired
}

func (unwiredRestart) Release(context.Context, record.OriginStream, record.TornTail) error {
	return errRestartNotWired
}

func (unwiredRestart) Append(context.Context, record.OriginStream, []byte) (record.NormalRef, error) {
	return record.NormalRef{}, errRestartNotWired
}

func (unwiredRestart) Reconcile(context.Context, recovery.Submission) (recovery.Sealed, error) {
	return recovery.Sealed{}, errRestartNotWired
}

func (unwiredRestart) Register(context.Context, record.Launch) error { return errRestartNotWired }

// exclusionIntents admits only the EXCLUDING intent, whose daemon
// collaborators have no side effect to precede; it keeps nothing durable.
// Any later phase is refused: it needs a durable intent store first.
type exclusionIntents struct{}

func (exclusionIntents) Intent(ctx context.Context, _ record.UUID, phase recovery.Phase) error {
	if phase != recovery.Excluding {
		return fmt.Errorf("%w: no durable intent store for %v", errRestartNotWired, phase)
	}
	return ctx.Err()
}

func (s *replicationServe) restartReader() normalnode.ActivationReader {
	if s.opts.activations != nil {
		return s.opts.activations
	}
	if s.reopening != nil {
		return s.reopening
	}
	if s.grants != nil {
		return s.grants
	}
	return nil
}
