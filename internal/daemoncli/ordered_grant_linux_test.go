//go:build linux

package daemoncli

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// GetActivation still returns the exact pointer. Each independent observation
// disagrees on one field outside that pointer or lacks the whole transaction.
type changedObservation struct {
	*coord.Client
	change func(*coord.Observation)
}

func (r changedObservation) Observe(ctx context.Context, v record.UUID) (coord.Observation, error) {
	o, err := r.Client.Observe(ctx, v)
	if err == nil {
		r.change(&o)
	}
	return o, err
}

func checkOrderedGrant(t *testing.T, s *serveCluster, reader *coord.Client, a record.NormalAuthority) {
	t.Helper()
	digest, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	origin := s.serves[2].node.Identity().Node
	for _, i := range []int{0, 2} {
		sessions := normalnode.RestartSessions{Node: s.serves[i].node}
		if err := sessions.CheckActivation(t.Context(), reader, digest, origin); err != nil {
			t.Fatal(err)
		}
		for name, change := range map[string]func(*coord.Observation){
			"grant absent":        func(o *coord.Observation) { o.Grant = nil },
			"activation absent":   func(o *coord.Observation) { o.Activation = nil },
			"volume":              func(o *coord.Observation) { o.Grant.Grant.Volume = uuidN(63) },
			"cluster":             func(o *coord.Observation) { o.Grant.Grant.Cluster = uuidN(64) },
			"generation":          func(o *coord.Observation) { o.Grant.Grant.History.Generation = uuidN(65) },
			"epoch":               func(o *coord.Observation) { o.Grant.Grant.History.Epoch++ },
			"configuration":       func(o *coord.Observation) { o.Grant.Grant.History.Configuration = uuidN(66) },
			"term":                func(o *coord.Observation) { o.Grant.Grant.History.CoordinatorTerm++ },
			"owner":               func(o *coord.Observation) { o.Grant.Grant.Owner = origin },
			"launch":              func(o *coord.Observation) { o.Grant.Grant.Incarnation = uuidN(67) },
			"grant revision":      func(o *coord.Observation) { o.Grant.Revision++ },
			"activation revision": func(o *coord.Observation) { o.Activation.Revision++ },
			"both revisions":      func(o *coord.Observation) { o.Grant.Revision++; o.Activation.Revision++ },
			"policy":              func(o *coord.Observation) { o.Grant.Grant.PolicyRevision++ },
			"authority":           func(o *coord.Observation) { o.Activation.Activation.Authority = hexHash(record.Hash{14}) },
		} {
			if err := sessions.CheckActivation(t.Context(), changedObservation{reader, change}, digest, origin); err == nil {
				t.Errorf("member %d accepted different %s", i, name)
			}
		}
	}
}
