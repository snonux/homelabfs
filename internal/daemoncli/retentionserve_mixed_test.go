package daemoncli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Nodes with all_origin_retention beside nodes without it: no session ends and
// READY stays, however long the keys differ (REVIEW-gb5.md, F2). So the nodes
// may be restarted one by one.
func TestRetentionServeMixedKeys(t *testing.T) {
	for name, with := range map[string][]int{"A": {0}, "B": {1}, "C": {2}, "A and C": {0, 2}, "B and C": {1, 2}} {
		t.Run(name, func(t *testing.T) {
			s := newCatchUpCluster(t)
			s.run(retentionServeOptions) // leaves copies, whose checkpoints are PROGRESS
			for m := range s.serves {
				s.append(m, 3)
			}
			for m := range s.serves {
				s.converged(m, s.own(m), 3)
			}
			for m := range s.serves {
				s.setKeys(m, func(c *Config) { c.AllOriginRetention = slices.Contains(with, m) })
			}
			s.restart(retentionServeOptions)
			for m, serve := range s.serves {
				_, shared := serve.roles.Journals.(*normalnode.SharedJournals)
				if keyed := s.configs[m].AllOriginRetention; shared != keyed || (serve.catchUp != nil) != keyed {
					t.Fatalf("daemon %d with the key %v: rolling journals %v, service %v", m, keyed, shared, serve.catchUp != nil)
				}
			}
			before := s.sessions()
			for range 60 { // many ticks of 20 ms
				time.Sleep(20 * time.Millisecond)
				if !s.allReady() {
					t.Fatal("a daemon lost READY")
				}
			}
			for pair, id := range before {
				if now := s.sessions()[pair]; now != id {
					t.Fatalf("the session of daemons %v was replaced", pair)
				}
			}
		})
	}
}

// sessions are the READY sessions of every daemon by the two daemons.
func (s *catchUpCluster) sessions() map[[2]int]fsapi.UUID {
	out := map[[2]int]fsapi.UUID{}
	for m, serve := range s.serves {
		for p, peer := range s.serves {
			if id, ok := serve.node.Replication().SessionWith(peer.node.Identity().Node); ok && p != m {
				out[[2]int{m, p}] = id
			}
		}
	}
	return out
}

// A copy that lost a confirmed frame while its daemon was down is reported in
// the log at the next start, and gets the frame again (REVIEW-gb5.md, F1).
func TestRetentionServeLostCopy(t *testing.T) {
	s := newCatchUpCluster(t)
	s.run(retentionServeOptions)
	s.append(2, 5)
	stream := s.own(2)
	s.converged(2, stream, 5)
	s.stop()
	frame := filepath.Join(s.configs[1].ControlDir, "normal-journal", "replica-v3"+strings.TrimPrefix(segment.OriginDirectory(stream), "origin-v3"), fmt.Sprintf("s%020d.hfsn", 5))
	if err := os.Remove(frame); err != nil {
		t.Fatal(err)
	}
	s.restart(retentionServeOptions)
	s.converged(2, stream, 5)
	for m, want := range []bool{false, true, false} {
		if got := strings.Contains(s.logs[m].String(), "ends at 4, but this node confirmed 5"); got != want {
			t.Errorf("daemon %d reports a loss: %v\n%s", m, got, s.logs[m].String())
		}
	}
}
