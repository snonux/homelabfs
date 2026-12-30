package normalnode

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// AdminRequestResync is the admin.Config.RequestResync hook (key all_origin_replica_resync).
func (c *CatchUp) AdminRequestResync(ctx context.Context, volume, replica string) (admin.ReplicaResync, error) {
	v, err := fsapi.ParseUUID(volume)
	if err != nil {
		return admin.ReplicaResync{}, err
	}
	r, err := fsapi.ParseUUID(replica)
	if err != nil {
		return admin.ReplicaResync{}, err
	}
	got, err := c.RequestResync(ctx, v, r)
	if errors.Is(err, errPolicyUnsure) {
		return admin.ReplicaResync{}, fmt.Errorf("%w: %w", admin.ErrUncertain, err)
	}
	if err != nil { // the append did not begin
		return admin.ReplicaResync{}, admin.NotOrdered(err)
	}
	return resyncAnswer(got), nil
}

func resyncAnswer(r ResyncRequested) admin.ReplicaResync {
	return admin.ReplicaResync{Replica: r.Replica.String(), Checkpoint: hex.EncodeToString(r.Checkpoint[:]),
		PolicySerial: r.Serial, PolicySequence: r.Policy.Sequence, Already: r.Already}
}
