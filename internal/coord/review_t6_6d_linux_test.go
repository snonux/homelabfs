package coord

// Independent review of T6 slice 6d: the reads of who may ask. See REVIEW-ad5-t6-2.md.

import (
	"context"
	"errors"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// rangeOnly keeps the operation of a read and answers nothing.
type rangeOnly struct {
	clientv3.KV
	ops []clientv3.Op
}

func (r *rangeOnly) Get(_ context.Context, key string, opts ...clientv3.OpOption) (*clientv3.GetResponse, error) {
	r.ops = append(r.ops, clientv3.OpGet(key, opts...))
	return nil, context.DeadlineExceeded
}

// Both reads are linearizable: neither is serializable, nor of an old revision.
func TestReviewT66dLinearizable(t *testing.T) {
	kv := &rangeOnly{}
	c := &Client{store: &etcdBackend{client: &clientv3.Client{KV: kv}, timeout: time.Second, refusals: &refusals{}}, cluster: id(1), capability: Daemon, prefix: keyPrefix(id(1))}
	_, a := c.GetAttempt(t.Context(), id(2))
	_, r := c.GetReservation(t.Context(), id(3))
	if !errors.Is(a, ErrUnavailable) || !errors.Is(r, ErrUnavailable) || len(kv.ops) != 2 {
		t.Fatalf("%v, %v, %d reads", a, r, len(kv.ops))
	}
	for _, op := range kv.ops {
		if op.IsSerializable() || op.Rev() != 0 || op.RangeBytes() != nil {
			t.Fatalf("%s: serializable %v, revision %d", op.KeyBytes(), op.IsSerializable(), op.Rev())
		}
	}
}

// What the client says once it is closed, as at the end of a daemon, while the read's own time is
// not over.
func TestReviewT66dClosedClient(t *testing.T) {
	server := startEtcd(t)
	server.fixture(t)
	c, err := NewEtcd(t.Context(), server.clientConfig(t, "daemon", Daemon, id(101)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetAttempt(t.Context(), id(2)); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = c.GetAttempt(t.Context(), id(2))
	t.Logf("after the close: canceled %v, unavailable %v: %v", errors.Is(err, context.Canceled), errors.Is(err, ErrUnavailable), err)
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}
