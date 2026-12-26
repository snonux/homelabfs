package normalnode

import (
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// BootstrapReplica builds a private view from one installed checkpoint and
// every subsequent ordinary publication. No caller admits clients yet.
// The caller holds the closure and lifetime gates, proves current policy,
// supplies the authenticated publication frontier independently of the
// claims, and verifies all sources, grants, choices, results and retentions
// through the view verifier. No durable obligation ends at bootstrap.
func BootstrapReplica(ctx context.Context, r *receiver.Receiver, in receiver.RestoreInput) (*logicalview.Store, error) {
	if r == nil || in.Published == nil {
		return nil, fsapi.Unavailable
	}
	if in.CheckPublished != nil {
		return nil, fsapi.Invalid
	}
	in.CheckPublished = fsservice.CheckReplicaPublications
	view, _, err := r.RestoreInstalled(ctx, in)
	return view, err
}
