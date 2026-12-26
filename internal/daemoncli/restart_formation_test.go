package daemoncli

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Carry every member's attestation and receipt between the three running
// daemons. PREPARED and COMMITTED votes travel on the normal sockets.
func formOrderedGroup(t *testing.T, s *serveCluster, a record.NormalAuthority) {
	t.Helper()
	ctx := t.Context()
	var atts []normalnode.FormationAttestation
	for _, srv := range s.serves {
		att, err := srv.node.FormationAttest(ctx)
		if err != nil {
			t.Fatal(err)
		}
		atts = append(atts, att)
	}
	manifest, err := normalnode.NewFormationManifest(uuidN(111), a, atts)
	if err != nil {
		t.Fatal(err)
	}
	commit := normalnode.FormationCommit{Manifest: manifest}
	for _, srv := range s.serves {
		receipt, err := srv.node.FormationPrepare(ctx, manifest)
		if err != nil {
			t.Fatal(err)
		}
		commit.Receipts = append(commit.Receipts, receipt)
	}
	// Receipts alone do not authenticate the members.
	if err := s.serves[0].node.FormationCommit(ctx, commit); !errors.Is(err, normalnode.ErrNotFormable) {
		t.Fatalf("formation before peer votes: %v", err)
	}
	announceOrdered(t, s, commit)
}

func announceOrdered(t *testing.T, s *serveCluster, c normalnode.FormationCommit) {
	t.Helper()
	for _, srv := range s.serves[1:] {
		s.await("session to the sequencer for formation", func() bool {
			_, ok := srv.node.Replication().SessionWith(s.serves[0].node.Identity().Node)
			return ok
		})
		s.await("send formation vote", func() bool {
			return srv.node.FormationAnnounce(t.Context()) == nil
		})
	}
	for i, srv := range s.serves {
		s.await("authenticated formation commit", func() bool {
			err := srv.node.FormationCommit(t.Context(), c)
			if err == nil {
				return true
			}
			if !errors.Is(err, normalnode.ErrNotFormable) {
				t.Fatalf("member %d commit: %v", i, err)
			}
			return false
		})
		if _, err := srv.node.FormationAttest(t.Context()); !errors.Is(err, normalnode.ErrNotFormable) {
			t.Fatalf("member %d re-attested after commit: %v", i, err)
		}
	}
}
