package daemoncli

// Restart with data for the lab mount (key all_origin_nfs_lab_restart, off by
// default; docs/design/Lab-mount.md, "Node C comes back"). Node C stops, starts
// again after a boot with --restart, and serves the same files, while A and B run
// on. A checks C's journal against its own memory first: every write in it must be
// published, but for one that C left open. C can do so again and again, as long as each
// return was completed. The machinery is the ordered restart
// (w1restart.go); this key only lets it run beside the mount's clients.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/transport"
)

// checkLabRestart validates the key. The ordered restart compares C's journal with A's
// memory. Without copies a write is on C's disk only, until C is back. With copies A has all
// of them, and then the volume must also go on (Takeover part 20): the three keys for that
// come together. An inspection rebuilds from the copies and takes no journal of an earlier
// launch, and a resync gives a node copies, which C may not have.
// The ordered restart knows no snapshot barrier (checkRestartPort).
func checkLabRestart(c Config) error {
	if !c.AllOriginNFSLabRestart {
		return nil
	}
	if !c.AllOriginNFSLabMount || !c.AllOriginReadiness || !c.AllOriginPromises || c.AllOriginRetention != c.AllOriginRetirement || c.AllOriginReplicaInspect || c.AllOriginReplicaResync || c.AllOriginSnapshotHolder != "" {
		return errors.New("all_origin_nfs_lab_restart needs all_origin_nfs_lab_mount, all_origin_readiness and all_origin_promises, takes all_origin_retention, all_origin_checkpoints and all_origin_retirement only together, and excludes all_origin_replica_inspect, all_origin_replica_resync and all_origin_snapshot_holder")
	}
	return nil
}

// continueJournal makes this start go on in the journal that the starts before it wrote
// (Takeover part 2, G-04). A knows C's data as one stream. The restart pass finishes that
// before the node's origin opens the journal, on its first READY session with A. Each start
// that came back has left its report there. One without a report may have reached A, or not,
// and A takes none after it.
func (s *replicationServe) continueJournal(ctx context.Context, a record.NormalAuthority, node fsapi.UUID) error {
	streams, err := normalnode.EarlierStreams(ctx, s.journal, a, node, s.roles.Journal)
	if err != nil || len(streams) == 0 { // without one the restart pass finds nothing to bring back
		return err
	}
	if len(streams) != 1 {
		return fmt.Errorf("this node has %d journals, and only one can go on", len(streams))
	}
	files := &restartBudget{Backend: s.journal, entries: maxAbove, bytes: 64 << 20, listed: make(map[string]*restartEntry)}
	if s.returnsAbove() { // node A tells later how much of it lies below its floor
		files.entries, files.floor = math.MaxInt32, math.MaxUint64
	}
	back, err := recovery.CountReturns(ctx, files, streams[0], segment.OriginLimits{})
	if err != nil {
		return err
	}
	if back != s.lab.launches-1 {
		return fmt.Errorf("this node started %d times after its first start and came back %d times, and node A takes no start after one that did not come back", s.lab.launches-1, back)
	}
	s.unused, s.roles.Journal = s.roles.Journal, streams[0].Journal
	return nil
}

// ownJournal is the one that the restart pass must not take for an earlier one: that of this
// launch, unless it goes on in the old one.
func (s *replicationServe) ownJournal() fsapi.UUID {
	if s.unused.Valid() {
		return s.unused
	}
	return s.roles.Journal
}

func (s *replicationServe) labRestarts() bool { return s.lab != nil && s.lab.again }

// returnsAbove reports whether C comes back on a volume that goes on: node A then forgets
// what its checkpoints prove, and tells C where the report must start.
func (s *replicationServe) returnsAbove() bool { return s.labRestarts() && s.lab.retires }

// checkLabReturn looks, before a launch is recorded, at what would make this
// node's return fail: A takes no launch after one that failed, so a
// start that cannot succeed would cost the run its data. It is no evidence. The
// restart pass checks all of it again.
func (s *replicationServe) checkLabReturn(ctx context.Context, c Config, node, boot fsapi.UUID) error {
	if !s.labRestarts() || !s.opts.restart {
		return nil
	}
	refuse := func(format string, args ...any) error {
		return fmt.Errorf("all_origin_nfs_lab_restart: "+format+". Nothing was changed", args...)
	}
	if s.lab.launches < 1 {
		return refuse("this node has never started before, so it has no data to bring back")
	}
	if s.lab.launches > transport.MaxReturns {
		return refuse("this node came back %d times, and that is the limit", transport.MaxReturns)
	}
	a, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority)
	if err != nil || !ok {
		return refuse("no authority is installed (%v)", err)
	}
	if node == a.Sequencer.Node || node == a.OwnerPartner.Node {
		return refuse("this node is A or B, and only node C can come back")
	}
	if _, err := os.Lstat(filepath.Join(c.ControlDir, serveAdminSocket)); err == nil {
		return refuse("the admin socket %s of a daemon that was killed is still there. Make sure that none runs, remove it and start again", serveAdminSocket)
	}
	if !boot.Valid() {
		return refuse("the kernel gives no boot ID")
	}
	if ran, err := cluster.ReplicaRanIn(c.ControlDir, boot); err != nil || ran {
		return refuse("this node must be rebooted first (%v)", err)
	}
	if s.grants != nil {
		if _, err := s.grants.Observe(ctx, a.Volumes[0].Volume); err != nil {
			return refuse("the etcd gives no answer: %v", err)
		}
	}
	if err := s.continueJournal(ctx, a, node); err != nil {
		return refuse("%v", err)
	}
	at, err := s.restartAddress(node)
	if err != nil {
		return err
	}
	for _, own := range []netip.AddrPort{at, netip.AddrPortFrom(at.Addr(), s.port), s.lab.listen} {
		l, err := new(net.ListenConfig).Listen(ctx, "tcp", own.String())
		if err == nil {
			err = l.Close()
		}
		if err != nil {
			return refuse("this node cannot listen: %v", err)
		}
	}
	if at, err = s.restartAddress(a.Sequencer.Node); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.opts.timeout)
	defer cancel()
	for {
		conn, err := new(net.Dialer).DialContext(ctx, "tcp", at.String())
		if err == nil {
			return conn.Close()
		}
		select {
		case <-ctx.Done():
			return refuse("node A does not answer: %v", err)
		case <-time.After(s.opts.tick):
		}
	}
}
