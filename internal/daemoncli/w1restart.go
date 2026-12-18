package daemoncli

// The restart driver on the replication serve path (task 355, the y45
// split's Y5; Replication-protocol-W1-config.md, "Restart driver (355)").
// The --restart flag of replication-serve, off by default and only with
// all_origin_readiness, runs one normalnode.RunRestart pass after the node
// and its admin socket start. Without the flag nothing here runs and the
// serve path is unchanged. A flag, not a configuration key: the pass is an
// operator's per-start request, and the configuration schema stays as it is.
//
// What a pass does (normalnode.RunRestart, Takeover G-12): a restarted A
// reports WAITING(sequencer-transition) and a restarted B
// WAITING(partner-transition), through the readiness gate (observable over
// the admin socket), and never builds a restart machine. A node that is
// neither would run the 7r3 machine, but the daemon does not know its
// immediate predecessor launch (the lifetime store records no order of
// incarnations), so that path is deferred: Previous always answers "not
// known" and the pass logs that there is nothing to restart.
//
// The 7r3 collaborators below are the fail-closed wiring that path will use
// once its predecessor is known (Paul's standing rule: fail closed,
// smallest scope, feature deferred). The daemon has no recovery-only
// sessions, no local cache or client proof, no discovery over EXCLUDING, no
// seal path to A and no durable intent store yet: Revoke confirms no node
// and Local proves nothing, which is WAITING(exclusion); every later
// collaborator refuses (errRestartNotWired) and the intent store admits
// only EXCLUDING, whose collaborators have no side effect. The gate is never
// opened; a pass runs once per lifetime.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
)

// errRestartNotWired refuses every restart step past EXCLUDING.
var errRestartNotWired = errors.New("replication-serve: restart step not wired in the daemon (fail closed)")

// serveRestart runs one restart pass with --restart. A node
// with nothing to restart, and every failure, is logged; neither stops the
// daemon, and the gate stays closed.
func (s *replicationServe) serveRestart(ctx context.Context) {
	if !s.opts.restart {
		return
	}
	st, err := s.node.RunRestart(ctx, daemonRestart(s.journal, s.roles.Journal))
	switch {
	case errors.Is(err, normalnode.ErrNoRestart):
		s.log.Info("restart driver: nothing to restart", "reason", err.Error())
	case err != nil:
		s.log.Warn("restart driver failed (fail closed)", "error", err.Error(), "phase", st.Phase.String(), "hold", int(st.Hold), "reason", st.Reason)
	default:
		s.log.Info("restart driver stopped", "phase", st.Phase.String(), "hold", int(st.Hold), "reason", st.Reason)
	}
}

// daemonRestart is the serve path's fail-closed restart configuration over
// the journal root; current is this lifetime's journal, never a predecessor
// stream.
func daemonRestart(journal segment.Backend, current fsapi.UUID) normalnode.RestartConfig {
	return normalnode.RestartConfig{Excluder: unprovenExclusion{}, Discovery: unwiredRestart{}, Disk: unwiredRestart{}, Sequencer: unwiredRestart{},
		Frontend: unwiredRestart{}, Store: exclusionIntents{}, Observed: func() record.Time { return fsapi.WallClock{}.Now() },
		Previous: unknownPredecessor,
		Streams: func(ctx context.Context, a record.NormalAuthority, previous record.Launch) ([]record.OriginStream, error) {
			return earlierStreams(ctx, journal, a, previous.Node, current)
		}}
}

// unknownPredecessor is the daemon's predecessor lookup: the lifetime store
// keeps one unordered file per incarnation, so the immediate predecessor
// launch is never known (7r3 deferred).
func unknownPredecessor(ctx context.Context) (record.Launch, bool, error) {
	return record.Launch{}, false, ctx.Err()
}

// earlierStreams lists node's origin streams of a's volumes on journal,
// except the current lifetime's journal, in a stable order. A name that is
// not a journal UUID refuses (fail closed); a volume without a directory
// has none.
func earlierStreams(ctx context.Context, journal segment.Backend, a record.NormalAuthority, node, current fsapi.UUID) ([]record.OriginStream, error) {
	var out []record.OriginStream
	for _, v := range a.Volumes {
		probe := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: node}
		dir := path.Dir(segment.OriginDirectory(probe)) // the journals of node's stream
		names, err := readDirNames(ctx, journal, dir)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			id, err := fsapi.ParseUUID(name)
			if err != nil || !id.Valid() || id.String() != name {
				return nil, fmt.Errorf("restart driver: %s/%s is not a journal stream", dir, name)
			}
			if id == current {
				continue
			}
			s := probe
			s.Journal = id
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(x, y record.OriginStream) int {
		if c := bytes.Compare(x.Volume[:], y.Volume[:]); c != 0 {
			return c
		}
		return bytes.Compare(x.Journal[:], y.Journal[:])
	})
	return out, nil
}

// readDirNames returns the entry names of dir, none when it does not exist.
// Every entry must be a directory (no-follow metadata): a symlink or a
// plain file under a journal name refuses, so a later Scan never follows
// one (review 355 round 1, non-blocking).
func readDirNames(ctx context.Context, journal segment.Backend, dir string) (_ []string, retErr error) {
	d, err := journal.OpenDir(ctx, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	var names []string
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, e := range entries {
			if !e.Info.Mode.IsDir() {
				return nil, fmt.Errorf("restart driver: %s/%s is not a journal directory", dir, e.Name)
			}
			names = append(names, e.Name)
		}
		if errors.Is(err, io.EOF) {
			return names, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// unprovenExclusion is the daemon's Excluder: it has no recovery-only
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
