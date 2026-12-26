package normalnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

type reviewVoteContext struct{}

// Interpose on just the vote call, not the carrier workers' handshakes.
type reviewVoteLink struct {
	*SocketLink
	before func()
}

func (l *reviewVoteLink) Send(ctx context.Context, class transport.Class, raw []byte) error {
	if ctx.Value(reviewVoteContext{}) != nil {
		l.before()
	}
	return l.SocketLink.Send(ctx, class, raw)
}

func reviewVoteHook(t *testing.T, g *formationGroup, peer int, before func()) {
	t.Helper()
	carrier := g.nodes[fA].carrier
	id := g.launch(peer).Node
	carrier.mu.Lock()
	defer carrier.mu.Unlock()
	old := carrier.links[id]
	if old == nil {
		t.Fatal("no current registration")
	}
	replacement := *old
	replacement.link = &reviewVoteLink{SocketLink: old.link.(*SocketLink), before: before}
	carrier.links[id] = &replacement
}

func reviewVoteLinks(t *testing.T, g *formationGroup, i int, m FormationManifest) FormationLinks {
	t.Helper()
	links, ok := (RestartSessions{Node: g.nodes[i]}).FormationLinks(m)
	if !ok {
		t.Fatalf("no READY formation links at %d", i)
	}
	return links
}

// The manifest orders C before B. While A sends to C, change B's session
// without changing its launch. The new session has no PREPARED vote.
func TestReviewFormationRetryRebindDuringSend(t *testing.T) {
	t.Run("first", func(t *testing.T) { reviewFormationRebindDuringSend(t, true) })
	t.Run("repeat", func(t *testing.T) { reviewFormationRebindDuringSend(t, false) })
}

func reviewFormationRebindDuringSend(t *testing.T, first bool) {
	t.Helper()
	g := newFormationGroup(t, true)
	a := RestartSessions{Node: g.nodes[fA]}
	var c FormationCommit
	send := a.RepeatFormation
	if first {
		c = g.prepared(91)
		g.announce(c.Manifest, fB, fC)
		send = a.CommitFormation
	} else {
		c = g.form()
	}
	ctx := context.WithValue(t.Context(), reviewVoteContext{}, true)
	changed, leaked := false, false
	reviewVoteHook(t, g, fC, func() {
		session, _ := g.session(fA, fB)
		g.nodes[fA].repl.CloseSession(session)
		g.await("B released its previous session", func() bool {
			_, ok := g.nodes[fB].repl.SessionWith(formationIDs[fA])
			return !ok
		})
		g.connect(fA, fB)
		changed = true
		reviewVoteHook(t, g, fB, func() { leaked = true })
	})
	before := reviewVoteLinks(t, g, fA, c.Manifest)
	err := send(ctx, c, before)
	if !changed || leaked || err == nil || first && !errors.Is(err, ErrCommittedNotSent) {
		t.Fatalf("reconnected %v, sent on replacement %v, error %v", changed, leaked, err)
	}
	g.wantServing(fA, "after interrupted delivery")
	after := reviewVoteLinks(t, g, fA, c.Manifest)
	if before == after || a.RepeatFormation(t.Context(), c, after) == nil {
		t.Fatal("missing replacement PREPARED vote ignored")
	}
	g.announce(c.Manifest, fB)
	if a.RepeatFormation(t.Context(), c, before) == nil {
		t.Fatal("accepted the stale set of links after the new vote")
	}
	if err := a.RepeatFormation(t.Context(), c, after); err != nil {
		t.Fatal(err)
	}
	g.awaitVote(fB, g.launch(fA), c.Manifest, record.FormationCommitted)
}

func TestReviewFormationRetryReadiness(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.form()
	for i, n := range g.nodes {
		links := reviewVoteLinks(t, g, i, c.Manifest)
		n.Readiness().Forget(c.Manifest.Closure)
		sessions := RestartSessions{Node: n}
		if sessions.RepeatFormation(t.Context(), c, links) == nil {
			t.Errorf("member %d repeated after losing readiness", i)
		}
		if _, ok := n.Readiness().Status(c.Manifest.Closure); ok {
			t.Errorf("member %d recreated readiness", i)
		}
	}
}

func TestReviewFormationRetryRecords(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.form()
	for i, n := range g.nodes {
		links := reviewVoteLinks(t, g, i, c.Manifest)
		sessions := RestartSessions{Node: n}
		bad := c
		bad.Receipts = bad.Receipts[:2]
		if sessions.RepeatFormation(t.Context(), bad, links) == nil {
			t.Fatalf("member %d accepted two receipts", i)
		}
		file := filepath.Join(n.formation.dir, committedName)
		if err := os.WriteFile(file, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		if sessions.RepeatFormation(t.Context(), c, links) == nil {
			t.Fatalf("member %d ignored changed committed record", i)
		}
		if raw, err := os.ReadFile(file); err != nil || string(raw) != "{}" {
			t.Fatalf("member %d rewrote the decision, %v", i, err)
		}
	}
}

func TestReviewFormationRetryChangedLaunch(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.form()
	a := RestartSessions{Node: g.nodes[fA]}
	links := reviewVoteLinks(t, g, fA, c.Manifest)
	other := g.launch(fC)
	other.Incarnation = id(158)
	if err := a.Node.repl.ExpectIncarnation(other); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.FormationLinks(c.Manifest); ok || a.RepeatFormation(t.Context(), c, links) == nil {
		t.Fatal("old vote survives a new expected incarnation")
	}
}
