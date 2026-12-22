package csirecord

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// EtcdClaims keeps claims under claims/<volume-uuid> of the cluster's
// coordination root.
type EtcdClaims struct {
	client  *clientv3.Client
	cluster ID
	timeout time.Duration
}

var _ ClaimStore = (*EtcdClaims)(nil)

// NewEtcdClaims uses a client the caller has opened, and still closes, with
// the mutual TLS that Coordination.md requires and the publication identity
// that ClaimPermissions describes. timeout bounds each request.
func NewEtcdClaims(client *clientv3.Client, cluster ID, timeout time.Duration) (*EtcdClaims, error) {
	if client == nil || !cluster.Valid() || timeout <= 0 {
		return nil, fmt.Errorf("%w: claim store configuration", ErrInvalid)
	}
	return &EtcdClaims{client: client, cluster: cluster, timeout: timeout}, nil
}

func claimPrefix(cluster ID) string { return "/homelabfs/v1/clusters/" + cluster.String() + "/claims/" }

// ClaimPermissions returns the only etcd range of a host's publication
// identity. It is separate from every coord capability.
func ClaimPermissions(cluster ID) ([]coord.Permission, error) {
	if !cluster.Valid() {
		return nil, fmt.Errorf("%w: cluster", ErrInvalid)
	}
	p := claimPrefix(cluster)
	return []coord.Permission{{Start: p, End: clientv3.GetPrefixRangeEnd(p), Write: true}}, nil
}

func (e *EtcdClaims) clusterID() ID { return e.cluster }

func (e *EtcdClaims) get(ctx context.Context, volume ID) (ClaimRecord, error) {
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	response, err := e.client.Get(ctx, claimPrefix(e.cluster)+volume.String())
	if err != nil {
		return ClaimRecord{}, etcdError(err)
	}
	if len(response.Kvs) != 1 {
		return ClaimRecord{}, ErrNoClaim
	}
	kv := response.Kvs[0]
	c, err := decodeClaim(kv.Value, e.cluster, volume)
	return ClaimRecord{Claim: c, Revision: kv.ModRevision}, err
}

func (e *EtcdClaims) swap(ctx context.Context, revision int64, c Claim) error {
	data, err := encodeClaim(c)
	if err != nil {
		return err
	}
	if c.Cluster != e.cluster {
		return fmt.Errorf("%w: claim of another cluster", ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	key := claimPrefix(e.cluster) + c.Volume.String()
	response, err := e.client.Txn(ctx).If(clientv3.Compare(clientv3.ModRevision(key), "=", revision)).Then(clientv3.OpPut(key, string(data))).Commit()
	if err != nil {
		return etcdError(err)
	}
	if !response.Succeeded {
		return coord.ErrConflict
	}
	return nil
}

func etcdError(err error) error {
	if errors.Is(err, rpctypes.ErrPermissionDenied) || errors.Is(err, rpctypes.ErrAuthFailed) {
		return fmt.Errorf("%w: %w", coord.ErrDenied, err)
	}
	return fmt.Errorf("%w: %w", coord.ErrUnavailable, err)
}
