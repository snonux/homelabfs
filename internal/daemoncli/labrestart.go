package daemoncli

// Restart with data for the lab mount (key all_origin_nfs_lab_restart, off by
// default; docs/design/Lab-mount.md, "Node C comes back"). Node C stops, starts
// again after a boot with --restart, and serves the same files, while A and B run
// on. A checks C's journal against its own memory first: every write in it must be
// published, but for one that C left open. The machinery is the ordered restart (w1restart.go); this key only
// lets it run beside the mount's clients.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// checkLabRestart validates the key. The ordered restart compares C's journal
// with A's memory and refuses beside the copies of all_origin_retention, so the
// mount does without them: a write is on C's disk only, until C is back. An
// inspection rebuilds from the copies and takes no journal of an earlier launch.
func checkLabRestart(c Config) error {
	if !c.AllOriginNFSLabRestart {
		return nil
	}
	if !c.AllOriginNFSLabMount || !c.AllOriginReadiness || !c.AllOriginPromises || c.AllOriginRetention || c.AllOriginReplicaInspect {
		return errors.New("all_origin_nfs_lab_restart needs all_origin_nfs_lab_mount, all_origin_readiness and all_origin_promises, and excludes all_origin_retention and all_origin_replica_inspect")
	}
	return nil
}

func (s *replicationServe) labRestarts() bool { return s.lab != nil && s.lab.again }

// checkLabReturn looks, before a launch is recorded, at what would make this
// node's one return fail: the ordered restart takes only the second launch, so a
// start that cannot succeed would cost the run its data. It is no evidence. The
// restart pass checks all of it again.
func (s *replicationServe) checkLabReturn(ctx context.Context, c Config, node, boot fsapi.UUID) error {
	if !s.labRestarts() || !s.opts.restart {
		return nil
	}
	refuse := func(format string, args ...any) error {
		return fmt.Errorf("all_origin_nfs_lab_restart: "+format+". Nothing was changed", args...)
	}
	if s.lab.launches != 1 {
		return refuse("this node has started %d times before, and only its second start can bring the data back", s.lab.launches)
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
