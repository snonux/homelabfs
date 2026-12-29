//go:build linux

package coord

import (
	"errors"
	"fmt"
	"testing"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// An etcd with RBAC: the certificate of one user with both roles is enough, that of the operator or
// the controller alone or of the daemon is not. What a half certificate leaves, the right one ends.
func TestReviewAd5T17Certificates(t *testing.T) {
	server := startEtcd(t)
	f := server.fixture(t)
	ctx, clusterID := t.Context(), f.operator.cluster
	if _, err := server.root.UserAddWithOptions(ctx, "first", "", &clientv3.UserAddOptions{NoPassword: true}); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"operator", "controller"} {
		if _, err := server.root.UserGrantRole(ctx, "first", fmt.Sprintf("%s-%d", role, server.next)); err != nil {
			t.Fatal(err)
		}
	}
	p := policy(clusterID)
	call := func(user string) error {
		var c [2]*Client
		for i, as := range []Capability{Operator, Controller} {
			client, err := NewEtcd(ctx, server.clientConfig(t, user, as, clusterID))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = client.Close() }()
			c[i] = client
		}
		_, err := RegisterFirst(ctx, c[0], c[1], p, firstOf(p))
		return err
	}
	for _, half := range []struct {
		user   string
		policy bool // it leaves a policy
	}{{"daemon", false}, {"controller", false}, {"operator", true}} {
		if err := call(half.user); !errors.Is(err, ErrDenied) {
			t.Fatalf("%s: %v", half.user, err)
		}
		nothing(t, f, half.policy)
	}
	for range 2 {
		if err := call("first"); err != nil {
			t.Fatal(err)
		}
	}
}
