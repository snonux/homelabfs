package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of D1. An A with runs grants nothing before every node said that it is marked. That
// must not hang on the client path of A: without it everyNodeLooked asks nobody, and the phase
// slots reach disks whose nodes never said anything.
func TestReviewD1AWithRunsWaitsAlsoWithoutTheClientPath(t *testing.T) {
	for name, planner := range map[string]bool{"with the client path": true, "without it": false} {
		t.Run(name, func(t *testing.T) {
			a := newRunWorldWith(t, 439, func(_ int, c *RoleConfig) {
				if planner {
					c.planner = func(p *fsservice.LogicalPlanner) sequencer.Planner { return p }
				}
			}).nodes[roleA].r
			a.selfChecked(a.hash)
			a.confirmed = nil // nobody said it
			if err := a.everyNodeLooked(a.hash); err == nil {
				t.Fatal("A with runs waits for nobody, although no node said that it is marked")
			}
		})
	}
}

// Review of D1. A launch in an active emergency returns before the mark: a node with the option
// has none, and one that was marked before takes an authority past its missing look, if
// something installs it otherwise than by InstallAuthority.
func TestReviewD1TheMarkInAnActiveEmergency(t *testing.T) {
	cfg, _ := setup(t)
	cfg.Transport.Network, cfg.Transport.Normal = transport.TCP{}, true
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600), phaseSlots: true}
	start := func() *Node {
		t.Helper()
		n, err := Start(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := start().Close(); err != nil || bindingOf(t, cfg.ControlDir) != 2 {
		t.Fatal(err)
	}
	cfg.Replication.phaseSlots = false
	cfg.Emergency = func(context.Context, cluster.Identity) (*EmergencyBoot, error) {
		return &EmergencyBoot{Active: true,
			Authorizer: func(a transport.Authorizer) (transport.Authorizer, error) { return a, nil },
			Install:    func(EmergencySessions) error { return nil }}, nil
	}
	n := start()
	defer func() { _ = n.Close() }()
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, ErrEmergencyActive) {
		t.Fatal(ok, err)
	}
	a, ok, err := LoadAuthorityFile(cfg.Replication.AuthorityFile)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := n.Replication().Install(a); !errors.Is(err, errNoPhaseLook) {
		t.Errorf("a marked node without a look, straight at the replication: %v", err)
	}
}
