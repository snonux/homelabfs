package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// p15 review 1, N3: the metrics observation takes a closure's status only
// under the installed authority's hash, as the serving gate does.
func TestMetricsObservationChecksAuthorityHash(t *testing.T) {
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600), Readiness: &ReadinessOptions{}}
	n, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	authority, hash, _, _ := n.Replication().installedAt()
	volume, serving := authority.Volumes[0].Volume, recovery.Status{Closure: authority.Closure, Phase: recovery.Serving}
	other := record.Hash{9}
	if other == hash {
		t.Fatal("fixture: same hash")
	}
	if err := n.Readiness().Report(other, serving); err != nil {
		t.Fatal(err)
	}
	if o := n.MetricsObservation(volume); o.Recovery == nil || o.Recovery.Readiness().ServingReady {
		t.Fatalf("status of another authority observed: %+v", o.Recovery)
	}
	if err := n.Readiness().Report(hash, serving); err != nil {
		t.Fatal(err)
	}
	if o := n.MetricsObservation(volume); o.Recovery == nil || !o.Recovery.Readiness().ServingReady {
		t.Fatalf("status of the installed authority missing: %+v", o.Recovery)
	}
}
