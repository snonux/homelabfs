package normalnode

// The durable promise floor (RC07) in a running node (W1, task zz4;
// Replication-protocol.md, "W1 wiring"). With ReplicationConfig.Promises
// set, Start opens the node's promise store in its control root
// (promise-v1/<cluster>/<generation>/..., recovery/promise) and binds it to
// this lifetime's Authorizer as its promise floor before any authority is
// installed. Every install then first completes the startup floor (P3) of
// each of the authority's volumes from one linearizable grant read; an
// authority is installed only when every volume is StartupReady, and the
// Authorizer refuses any authority the floor closes. Nil, the default,
// opens nothing and binds nothing.

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// PromiseOptions turns on the promise floor. Generation is the node's
// recovery generation (promise.Config): an authority of another generation
// is refused. Grants is the linearizable per-volume grant read
// (coord.Client); nil means coordination is unreachable, so no volume's
// startup floor completes and nothing is installed (fail closed).
type PromiseOptions struct {
	Generation record.UUID
	Grants     promise.GrantReader

	root promise.Root // of a test; nil is the node's control root
}

// ErrPromiseStartup refuses an install while a volume's startup floor is
// not complete (WAITING(coordination), recovery-only or quarantined).
var ErrPromiseStartup = errors.New("normalnode: promise startup floor not ready")

// startPromises opens the store and binds it as the Authorizer's floor.
func (n *Node) startPromises(ctx context.Context, controlDir string, cluster record.UUID, o *PromiseOptions) error {
	if o == nil {
		return nil
	}
	root := o.root
	if root == nil {
		disk, err := vfs.NewOS(ctx, controlDir)
		if err != nil {
			return err
		}
		n.services = append(n.services, disk)
		root = disk
	}
	store, err := promise.Open(ctx, root, promise.Config{Cluster: cluster, Generation: o.Generation})
	if err != nil {
		return err
	}
	if err := n.repl.auth.SetPromiseFloor(store); err != nil {
		return err
	}
	n.promises, n.grants = store, o.Grants
	// A promise is the fence: it never waits for a retention pass, it stops it.
	return store.OnChange(func() { n.repl.lease.interrupt(errAuthorityFloor) })
}

// promiseStartup completes the startup floor of every volume of authority.
// Without a promise store it admits, as before W1. Only a node without takeover
// steps comes here, and such a node writes no close report: it looks for no
// promise in its own streams (nil). With them completeFloor does.
func (n *Node) promiseStartup(ctx context.Context, authority record.NormalAuthority) error {
	if n.promises == nil {
		return nil
	}
	for _, v := range authority.Volumes {
		l := promise.Lineage{Cluster: authority.Cluster, Generation: authority.RecoveryGeneration, Volume: v.Volume}
		st, err := n.promises.Startup(ctx, l, nil, n.grants)
		if err != nil {
			return fmt.Errorf("%w: volume %v: %w", ErrPromiseStartup, v.Volume, err)
		}
		if st != promise.StartupReady {
			return fmt.Errorf("%w: volume %v: state %d", ErrPromiseStartup, v.Volume, st)
		}
	}
	return nil
}

// Promises returns the promise store, or nil when the floor is off (the
// default). Transition participants use it to accept promises (Promise).
func (n *Node) Promises() *promise.Store { return n.promises }
