package coord

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// A daemon's certificate exports everything that it may read, page by page and at one revision, and nothing of another cluster.
func TestExportHasWhatADaemonReads(t *testing.T) {
	server := startEtcd(t)
	f := server.fixture(t)
	first, err := f.operator.PutPolicy(t.Context(), 0, policy(f.operator.cluster))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{f.daemon.prefix + "policy"}
	put := f.controller.store.(*etcdBackend).client
	for i := byte(1); i <= 3; i++ {
		for _, key := range []string{f.controller.grantKey(id(i)), f.controller.activationKey(id(i)), f.controller.attemptKey(id(i))} {
			if _, err := put.Put(t.Context(), key, strings.Repeat("x", int(i))); err != nil {
				t.Fatal(err)
			}
			want = append(want, key)
		}
	}
	if _, err := put.Put(t.Context(), f.controller.configurationKey(id(1)), "no daemon reads this"); err != nil {
		t.Fatal(err)
	}
	config := server.clientConfig(t, "daemon", Daemon, f.daemon.cluster)
	e, err := Export(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	var have []string
	for _, k := range e.Keys {
		have = append(have, k.Key)
		if len(k.Value) == 0 || k.ModRevision > e.Revision || k.CreateRevision == 0 {
			t.Errorf("%+v at %d", k, e.Revision)
		}
	}
	slices.Sort(have)
	slices.Sort(want)
	if !slices.Equal(have, want) || e.Revision <= first.Revision || e.Etcd == 0 {
		t.Errorf("%+v, and it has to have %q", e, want)
	}
	raw, err := e.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var again Exported
	if err := json.Unmarshal(raw, &again); err != nil || len(again.Keys) != len(e.Keys) || again.Schema != ExportFormat {
		t.Errorf("%+v, %v", again, err)
	}
	config.Cluster = id(99)
	if _, err := Export(t.Context(), config); err == nil {
		t.Error("it exported another cluster")
	}
	config.Cluster = fsapi.UUID{}
	if _, err := Export(t.Context(), config); err == nil {
		t.Error("it exported no cluster")
	}
}
