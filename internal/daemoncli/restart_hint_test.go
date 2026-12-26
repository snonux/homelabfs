package daemoncli

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
)

type activeGrants struct{ *scriptedGrants }

func (g activeGrants) GetActivation(ctx context.Context, v fsapi.UUID) (coord.ActivationRecord, error) {
	_, err := g.GetGrant(ctx, v)
	return coord.ActivationRecord{Activation: coord.Activation{Volume: v}, Revision: 65}, err
}

func TestRestartActivationClientOnlyOnOrderedStart(t *testing.T) {
	g := &activeGrants{&scriptedGrants{t: t}}
	s := &replicationServe{node: &normalnode.Node{}, roles: &normalnode.RoleConfig{}, reopening: &reopeningGrants{client: g}}
	if s.restartConfig().Activations != nil {
		t.Fatal("default reader")
	}
	s.opts.orderLaunches = true
	cfg := s.restartConfig()
	if cfg.Activations != s.reopening || !cfg.RecordExclusion || !cfg.ListAfterExclusion {
		t.Fatal("ordered reader")
	}
	v := uuidN(7)
	got, err := cfg.Activations.GetActivation(t.Context(), v)
	if err != nil || got.Revision != 65 || got.Activation.Volume != v {
		t.Fatalf("%v %v", got, err)
	}
	if err := s.reopening.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Activations.GetActivation(t.Context(), v); !errors.Is(err, coord.ErrUnavailable) {
		t.Fatal(err)
	}
	s.reopening = nil
	if s.restartConfig().Activations != nil {
		t.Fatal("typed nil reader")
	}
	s.grants = &coord.Client{}
	if s.restartConfig().Activations != s.grants {
		t.Fatal("plain reader")
	}
}
