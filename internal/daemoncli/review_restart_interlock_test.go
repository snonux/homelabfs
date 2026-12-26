package daemoncli

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/normalnode"
)

// A first start has no authority, so RunRestart returns before finding a
// predecessor. A lifetime that selected inspection must still exclude a
// late receiver. The ordinary --restart flag must leave delivery alone.
func TestReviewRestartBeforeAnyInstall(t *testing.T) {
	for _, ordered := range []bool{false, true} {
		opts := retentionServeOptions
		opts.restart, opts.orderLaunches = true, ordered
		s := startSolo(t, newServeCluster(t), 0, opts, func(c *Config) {
			withRetention(c)
			restartKeys(c)
		})
		if _, err := s.node.RunRestart(t.Context(), s.restartConfig()); !errors.Is(err, normalnode.ErrNoRestart) {
			t.Fatalf("ordered=%v, expected no authority, got %v", ordered, err)
		}
		if !ordered {
			if s.catchUp == nil {
				t.Fatal("ordinary --restart lost delivery")
			}
			continue
		}
		if s.catchUp != nil {
			t.Fatal("ordered first start ran delivery")
		}
		svc, err := s.node.StartCatchUp(normalnode.CatchUpOptions{Dial: s.dialBulk, Report: s.report})
		if svc != nil || err == nil || !strings.Contains(err.Error(), "ordered restart") {
			t.Fatalf("late receiver on first start: %v", err)
		}
	}
}

// A failed newCatchUp cannot be inferred from node.catchUp. Its caller
// already claimed delivery and must keep that reservation.
func TestReviewRestartAfterFailedDelivery(t *testing.T) {
	opts := defaultServeOptions
	opts.orderLaunches = true
	s := startSolo(t, newServeCluster(t), 0, opts, restartKeys)
	svc, err := s.node.StartCatchUp(normalnode.CatchUpOptions{Dial: s.dialBulk, Report: s.report})
	if svc != nil || err == nil || !strings.Contains(err.Error(), "shared journals") {
		t.Fatalf("expected receiver setup failure, got %v", err)
	}
	if _, err := s.node.RunRestart(t.Context(), s.restartConfig()); err == nil || !strings.Contains(err.Error(), "catch-up") {
		t.Fatalf("ordered restart after failed delivery setup: %v", err)
	}
}
