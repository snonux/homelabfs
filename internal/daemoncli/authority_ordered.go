package daemoncli

// The first authority of an ordered formation (ad5; Static-cluster.md, "The first
// authority of an ordered formation"): --ordered of authority-first and of
// authority-first-identity. Such a formation needs all_origin_readiness, which both refuse
// without the flag, as a daemon with readiness serves under no authority that it did not
// form. Everything else that they check stays.

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
)

const orderedUsage = "for a formation with --ordered-formation-dir: the daemons have readiness and the etcd keys, and started with --ordered-restart-port"

// orderedNext is part of the output, as the wrong order costs the cluster ID.
const orderedNext = "run authority-register before the three authority-install"

// checkFirstMode is what the keys of one node must be.
func checkFirstMode(c Config, ordered bool) error {
	if !ordered {
		return checkFirstKeys(c)
	}
	port := 1 // the daemon's own is a flag, so any that its keys allow
	if c.AllOriginPort == port {
		port++
	}
	if err := checkRestartPort(c, serveOptions{restartPort: port}); err != nil {
		return fmt.Errorf("authority-first --ordered: a daemon with these keys begins no ordered formation: %w", err)
	}
	if c.AllOriginPort == 0 || c.AllOriginCluster == "" || !c.AllOriginPromises || len(c.AllOriginEtcdEndpoints) == 0 || c.Trim {
		return errors.New("authority-first --ordered needs all_origin_promises and the all_origin_etcd keys with a static cluster and port, without trim")
	}
	return nil
}

// checkFirstOrder refuses a daemon that started without the ordered port. It would never
// serve, and once the file is in etcd the cluster ID takes no other.
func checkFirstOrder(ctx context.Context, c Config, m cluster.Config, l record.Launch, ordered bool) error {
	if !ordered {
		return nil
	}
	if err := cluster.OnlyOrdered(ctx, c.ControlDir, cluster.Identity{Cluster: m.Cluster, Node: l.Node, Incarnation: l.Incarnation}); err != nil {
		return fmt.Errorf("the daemon was not started with --ordered-restart-port: %w", err)
	}
	return nil
}

// firstFormat is the format of an identity file. A node writes format 2 for an ordered
// formation, so neither kind is taken for the other, nor by a build that knows only one.
func firstFormat(ordered bool) uint64 {
	if ordered {
		return 2
	}
	return 1
}
