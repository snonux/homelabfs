package cluster

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// A daemon that loads the file twice works with the bytes of the first time, and says which they were.
func TestOnceKeepsWhatItLoaded(t *testing.T) {
	t.Parallel()
	name := filepath.Join(t.TempDir(), "cluster.json")
	put := func(raw string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const one = `{"format_version":1,"cluster_id":"00000000-0000-0000-0000-000000000001","registry_revision":1,"nodes":[{"node_id":"00000000-0000-0000-0000-000000000002","admission":"admitted","replication_addresses":["192.0.2.1"]}],"volumes":[]}`
	o := &Once{File: JSONFile{Path: name}}
	if _, err := o.Load(t.Context()); err == nil {
		t.Fatal("there is no file")
	}
	if _, ok := o.Sum(); ok {
		t.Fatal("the sum of nothing")
	}
	put(one)
	first, err := o.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	put("{}")
	first.Nodes[0].Addresses[0], first.Revision = first.Nodes[0].Addresses[0].Next(), 9 // of the caller alone
	again, err := o.Load(t.Context())
	want, bad := Decode([]byte(one))
	if err != nil || bad != nil || !reflect.DeepEqual(again.Nodes, want.Nodes) || again.Revision != 1 {
		t.Fatal(again, err, bad)
	}
	if sum, ok := o.Sum(); !ok || sum != sha256.Sum256([]byte(one)) {
		t.Fatal(sum, ok)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := o.Load(ended); err == nil {
		t.Fatal("after the end")
	}
}
