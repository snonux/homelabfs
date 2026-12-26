package daemoncli

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Start with the ordered recovery listener, but do not use orderedThree:
// the reviewer needs to withhold one vote before formation can finish.
func reviewPreparedGroup(t *testing.T) (*serveCluster, normalnode.FormationCommit) {
	t.Helper()
	s := newServeCluster(t)
	for i, c := range s.configs {
		restartKeys(&c)
		s.configs[i] = c
		writeAllOrigin(t, configName(c), c)
	}
	opts := defaultServeOptions
	opts.tick = 20 * time.Millisecond
	for opts.restartPort == 0 || opts.restartPort == s.configs[0].AllOriginPort {
		opts.restartPort = freePort(t)
	}
	opts.replicaBoot = func() string { return fmt.Sprintf("%032x", 23) }
	s.start(opts)
	a := s.install(0, 1)
	var attestations []normalnode.FormationAttestation
	for _, srv := range s.serves {
		s.await("installed for formation", srv.node.Replication().Installed)
		att, err := srv.node.FormationAttest(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		attestations = append(attestations, att)
	}
	m, err := normalnode.NewFormationManifest(uuidN(115), a, attestations)
	if err != nil {
		t.Fatal(err)
	}
	c := normalnode.FormationCommit{Manifest: m}
	for _, srv := range s.serves {
		receipt, err := srv.node.FormationPrepare(t.Context(), m)
		if err != nil {
			t.Fatal(err)
		}
		c.Receipts = append(c.Receipts, receipt)
	}
	return s, c
}

func reviewFormationHeld(t *testing.T, s *serveCluster, c normalnode.FormationCommit) {
	t.Helper()
	for i, srv := range s.serves {
		n := srv.node
		if err := n.FormationCommit(t.Context(), c); !errors.Is(err, normalnode.ErrNotFormable) {
			t.Fatalf("node %d with one missing vote: %v", i, err)
		}
		if n.Readiness().ServingReady(c.Manifest.Closure, c.Manifest.Authority) || n.Replication().Ready() == nil {
			t.Fatalf("node %d serves without the last vote", i)
		}
	}
}

func reviewFormationPeers(t *testing.T, s *serveCluster, c normalnode.FormationCommit) ([]record.Launch, map[record.UUID]*normalnode.Node) {
	t.Helper()
	a := s.serves[0].node
	var peers []record.Launch
	by := map[record.UUID]*normalnode.Node{}
	for _, srv := range s.serves {
		by[srv.node.Identity().Node] = srv.node
	}
	for _, member := range c.Manifest.Members {
		if member.Node == a.Identity().Node {
			continue
		}
		peers = append(peers, member)
		s.await("matching sessions on both sides", func() bool {
			here, ok := a.Replication().SessionWith(member.Node)
			there, bound := by[member.Node].Replication().SessionWith(a.Identity().Node)
			return ok && bound && here.Valid() && here == there
		})
	}
	if len(peers) != 2 || len(c.Receipts) != 3 {
		t.Fatalf("peers %v, receipts %d", peers, len(c.Receipts))
	}
	return peers, by
}

func TestReviewOrderedFormationMissingVote(t *testing.T) {
	s, c := reviewPreparedGroup(t)
	a := s.serves[0].node
	peers, by := reviewFormationPeers(t, s, c)
	// A checks votes in manifest order. Its refusal naming the second
	// peer proves the first vote arrived. A successful send alone cannot.
	first := by[peers[0].Node]
	for range 2 {
		s.await("first peer announced", func() bool { return first.FormationAnnounce(t.Context()) == nil })
	}
	s.await("A received the first peer's PREPARED vote", func() bool {
		err := a.FormationCommit(t.Context(), c)
		if !errors.Is(err, normalnode.ErrNotFormable) {
			t.Fatalf("A without second peer's vote: %v", err)
		}
		return strings.Contains(err.Error(), fmt.Sprintf("from %v", peers[1]))
	})
	reviewFormationHeld(t, s, c)
	// Same manifest and receipts, now with the missing member's vote.
	s.await("second peer announced", func() bool { return by[peers[1].Node].FormationAnnounce(t.Context()) == nil })
	for i, srv := range s.serves {
		s.await("commit after final authenticated vote", func() bool {
			err := srv.node.FormationCommit(t.Context(), c)
			if err != nil && !errors.Is(err, normalnode.ErrNotFormable) {
				t.Fatalf("commit %d: %v", i, err)
			}
			return err == nil
		})
	}
	s.await("all serving after formation", s.allReady)
}
