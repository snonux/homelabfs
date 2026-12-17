package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/transport"
)

// Authenticated formation (W1, task z45): votes travel on the authenticated
// normal sessions A-B and C-A of a formationGroup, and only a complete set
// reaches SERVING.

// prepared attests and prepares every member under seed and returns the
// commit with the operator's receipts.
func (g *formationGroup) prepared(seed byte) FormationCommit {
	g.t.Helper()
	m := g.manifest(seed, g.attestAll())
	return FormationCommit{Manifest: m, Receipts: g.prepare([]int{fA, fB, fC}, m)}
}

func (g *formationGroup) wantRefused(i int, c FormationCommit, why string) {
	g.t.Helper()
	if err := g.nodes[i].FormationCommit(context.Background(), c); !errors.Is(err, ErrNotFormable) {
		g.t.Fatalf("member %d commit %s: %v", i, why, err)
	}
	g.wantNotServing(i, why)
}

// session returns member i's bound session with member j and its header.
func (g *formationGroup) session(i, j int) (record.UUID, record.ControlHeader) {
	g.t.Helper()
	id, ok := g.nodes[i].repl.SessionWith(formationIDs[j])
	if !ok {
		g.t.Fatalf("member %d has no session with %d", i, j)
	}
	h, err := g.nodes[i].repl.sessionHeader(id)
	if err != nil {
		g.t.Fatal(err)
	}
	return id, h
}

// A fresh group reaches SERVING on every member through the authenticated
// steps, and the admin projection reads SERVING.
func TestFormationAuthenticatedFreshGroupServes(t *testing.T) {
	g := newFormationGroup(t, true)
	g.form()
	for i, n := range g.nodes {
		g.wantServing(i, "after the authenticated formation")
		if admin, reason := recovery.Summarize(n.readiness.Statuses()); admin != "SERVING" {
			t.Fatalf("member %d admin %s %s", i, admin, reason)
		}
	}
}

// A partly initialised group never serves: with C prepared but its PREPARED
// vote never sent, A's commit is refused and sends nothing, so B and C hold
// no COMMITTED vote and are refused too. Operator receipts are complete.
func TestFormationAuthenticatedPartlyInitialisedNeverServes(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.prepared(100)
	g.announce(c.Manifest, fB)
	g.wantRefused(fA, c, "without C's PREPARED vote")
	for _, i := range []int{fB, fC} {
		g.wantRefused(i, c, "without A's COMMITTED vote")
	}
}

// A second initialisation of a group that prepared but never committed is
// refused at preparation everywhere, so no member can vote for it, and its
// commit is refused on every member, even with the first formation's votes
// held: a vote counts only for the manifest it names.
func TestFormationAuthenticatedSecondInitialisationNeverServes(t *testing.T) {
	g := newFormationGroup(t, true)
	first := g.prepared(101)
	g.announce(first.Manifest, fB, fC)
	second := first.Manifest
	second.Formation = id(102)
	h, err := second.Hash()
	if err != nil {
		t.Fatal(err)
	}
	c := FormationCommit{Manifest: second}
	for i, n := range g.nodes {
		r, err := n.FormationPrepare(context.Background(), second)
		if !errors.Is(err, ErrNotFormable) {
			t.Fatalf("member %d prepared a second initialisation: %v", i, err)
		}
		_ = r
		c.Receipts = append(c.Receipts, FormationReceipt{Formation: second.Formation, Member: g.launch(i), Manifest: h})
	}
	for i := range g.nodes {
		g.wantRefused(i, c, "of a second initialisation")
	}
}

// A replayed vote never counts: a vote of another formation (another UUID
// with the manifest's own hash, or another hash), a vote replayed on another
// session, and a vote whose session closed. The phase is part of the vote:
// a PREPARED vote from A does not commit B.
func TestFormationAuthenticatedReplayRefused(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.prepared(103)
	g.announce(c.Manifest, fC)
	h, err := c.Manifest.Hash()
	if err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]record.FormationVote{
		"another formation UUID": {Formation: id(104), Manifest: h, Phase: record.FormationPrepared},
		"another manifest hash":  {Formation: c.Manifest.Formation, Manifest: sha256.Sum256([]byte("other")), Phase: record.FormationPrepared},
		"the COMMITTED phase":    {Formation: c.Manifest.Formation, Manifest: h, Phase: record.FormationCommitted},
	} {
		session, header := g.session(fA, fB)
		if err := g.nodes[fA].repl.formationVote(session, record.NormalControl{Header: reversed(header), Payload: v}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		g.wantRefused(fA, c, "with B's vote of "+name)
	}
	// B's real vote on its session, then that session replayed elsewhere.
	g.announce(c.Manifest, fB)
	session, header := g.session(fA, fB)
	cSession, _ := g.session(fA, fC)
	vote := record.NormalControl{Header: reversed(header), Payload: record.FormationVote{Formation: c.Manifest.Formation, Manifest: h, Phase: record.FormationPrepared}}
	if err := g.nodes[fA].repl.formationVote(cSession, vote); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("B's vote replayed on C's session: %v", err)
	}
	// The session closes: its vote ends with it, and a new session starts
	// without one (a vote never outlives its session).
	g.nodes[fA].repl.CloseSession(session)
	g.await("B's session closed on B", func() bool { _, ok := g.nodes[fB].repl.SessionWith(formationIDs[fA]); return !ok })
	if err := g.nodes[fA].repl.formationVote(session, vote); err == nil {
		t.Fatal("B's vote replayed on its closed session")
	}
	g.connect(fA, fB)
	g.wantRefused(fA, c, "after B's session was replaced")
	g.announce(c.Manifest, fB)
	if err := g.nodes[fA].FormationCommit(context.Background(), c); err != nil {
		t.Fatalf("A's commit once B announced again: %v", err)
	}
	// A PREPARED vote on B's session with A is no COMMITTED vote.
	g.awaitVote(fB, g.authority.Sequencer, c.Manifest, record.FormationCommitted)
	bSession, bHeader := g.session(fB, fA)
	prepared := record.NormalControl{Header: reversed(bHeader), Payload: record.FormationVote{Formation: c.Manifest.Formation, Manifest: h, Phase: record.FormationPrepared}}
	if err := g.nodes[fB].repl.formationVote(bSession, prepared); err != nil {
		t.Fatal(err)
	}
	g.wantRefused(fB, c, "with a PREPARED vote from A")
}

// A vote in another member's name never counts: one whose header names B on
// C's session, or names another incarnation of C, or another authority, is
// refused when it arrives; A then holds no vote from B and refuses. Over the
// wire the Authorizer refuses the same frames (authz TestFormationVoteRules),
// and C's carrier refuses to send a header that is not its session's.
func TestFormationAuthenticatedWrongIdentityRefused(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.prepared(105)
	g.announce(c.Manifest, fC)
	h, err := c.Manifest.Hash()
	if err != nil {
		t.Fatal(err)
	}
	v := record.FormationVote{Formation: c.Manifest.Formation, Manifest: h, Phase: record.FormationPrepared}
	cSession, cHeader := g.session(fA, fC)
	asB := reversed(cHeader)
	asB.Sender = g.launch(fB)
	otherC := reversed(cHeader)
	otherC.Sender.Incarnation = id(106)
	otherAuthority := reversed(cHeader)
	otherAuthority.Authority = sha256.Sum256([]byte("other"))
	for name, header := range map[string]record.ControlHeader{"B's launch": asB, "another incarnation of C": otherC, "another authority": otherAuthority} {
		if err := g.nodes[fA].repl.formationVote(cSession, record.NormalControl{Header: header, Payload: v}); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("vote naming %s on C's session: %v", name, err)
		}
	}
	_, toA := g.session(fC, fA)
	forged := toA
	forged.Sender = g.launch(fB)
	if err := g.nodes[fC].carrier.Control(context.Background(), g.launch(fA), record.NormalControl{Header: forged, Payload: v}); err == nil {
		t.Fatal("C's carrier sent a vote in B's name")
	}
	g.awaitVote(fA, g.launch(fC), c.Manifest, record.FormationPrepared) // C's own vote is intact
	g.wantRefused(fA, c, "with a vote in B's name")
}

// An identity change after voting voids the vote: B announces, then
// restarts on its own disk. Its session ends, so A's vote from B is gone,
// and B's new lifetime cannot negotiate with A (A expects B's installed
// launch). A's commit is refused.
func TestFormationAuthenticatedIdentityChangeRefused(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.prepared(107)
	g.announce(c.Manifest, fB, fC)
	dir := g.dirs[fB]
	_ = g.nodes[fB].Close()
	g.await("A drops B's session", func() bool { _, ok := g.nodes[fA].repl.SessionWith(formationIDs[fB]); return !ok })
	g.start(fB, dir, true)
	g.installAll()
	addr, err := g.nodes[fA].Transport().Address()
	if err != nil {
		t.Fatal(err)
	}
	if conn, err := g.nodes[fB].Transport().Dial(context.Background(), formationIDs[fA], addr, transport.Control); err == nil {
		_ = conn.Close()
		t.Fatal("B's new lifetime negotiated with A")
	}
	g.wantRefused(fA, c, "after B's identity changed")
	// B's new launch is not the authority's partner, so it is not even
	// admitted; its commit is refused and its gate holds nothing.
	if err := g.nodes[fB].FormationCommit(context.Background(), c); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("B's new lifetime committed: %v", err)
	}
	if g.servingReady(fB) || g.nodes[fB].Replication().Ready() == nil {
		t.Fatal("B's new lifetime serves")
	}
}

// A member that lost its disk cannot even reach A: A pinned the first
// incarnation of C, so C's new lifetime is refused at negotiation and can
// neither send nor receive a vote (TestFormationForgedReceiptsLostMember is
// the forged commit itself).
func TestFormationAuthenticatedLostMemberCannotVote(t *testing.T) {
	g := newFormationGroup(t, true)
	g.form()
	_ = g.nodes[fC].Close()
	g.start(fC, "", true)
	g.installAll()
	addr, err := g.nodes[fA].Transport().Address()
	if err != nil {
		t.Fatal(err)
	}
	if conn, err := g.nodes[fC].Transport().Dial(context.Background(), formationIDs[fA], addr, transport.Control); err == nil {
		_ = conn.Close()
		t.Fatal("C's new lifetime negotiated with A")
	}
	if err := g.nodes[fC].FormationAnnounce(context.Background()); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("C announced without a prepared record: %v", err)
	}
	g.wantNotServing(fC, "after losing its disk")
}

// Only A's COMMITTED vote commits a member: B holding a COMMITTED vote of the
// manifest from C, on an authenticated B-C session, is refused. (The
// Authorizer already refuses such a frame on the wire; the vote is injected
// behind it.)
func TestFormationAuthenticatedCommitOnlyFromSequencer(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.prepared(108)
	if err := g.nodes[fB].repl.ExpectIncarnation(g.launch(fC)); err != nil {
		t.Fatal(err)
	}
	g.connect(fC, fB)
	h, err := c.Manifest.Hash()
	if err != nil {
		t.Fatal(err)
	}
	session, header := g.session(fB, fC)
	v := record.FormationVote{Formation: c.Manifest.Formation, Manifest: h, Phase: record.FormationCommitted}
	if err := g.nodes[fB].repl.formationVote(session, record.NormalControl{Header: reversed(header), Payload: v}); err != nil {
		t.Fatal(err)
	}
	g.wantRefused(fB, c, "with a COMMITTED vote from C")
}

// Without readiness gating (formation not configured, the default) a
// FORMATION_VOTE is refused everywhere: the Authorizer denies sending one,
// one arriving over the wire from a peer that does admit votes is denied
// by A's Authorizer and closes the session, and Replication refuses one
// handed to it directly. Nothing is kept. (Before z45, kind 11 did not
// decode; the end state, a refused vote and a closed session, is the same,
// the path is not.)
func TestFormationAuthenticatedVoteNeedsReadiness(t *testing.T) {
	g := newFormationGroup(t, false)
	v := record.FormationVote{Formation: id(109), Manifest: sha256.Sum256([]byte("m")), Phase: record.FormationPrepared}
	session, header := g.session(fA, fC)
	if err := g.nodes[fA].repl.formationVote(session, record.NormalControl{Header: reversed(header), Payload: v}); !errors.Is(err, errReadinessOff) {
		t.Fatalf("vote without gating: %v", err)
	}
	if err := g.nodes[fC].carrier.controlTo(context.Background(), g.launch(fA), v); err == nil {
		t.Fatal("C sent a vote without formation configured")
	}
	g.nodes[fC].repl.auth.AdmitFormationVotes() // a peer that does admit votes
	if err := g.nodes[fC].carrier.controlTo(context.Background(), g.launch(fA), v); err != nil {
		t.Fatal(err)
	}
	g.await("A closes C's session", func() bool { _, ok := g.nodes[fA].repl.SessionWith(formationIDs[fC]); return !ok })
	if votes := g.nodes[fA].repl.formationVotes(g.hash); len(votes) != 0 {
		t.Fatalf("A kept votes: %v", votes)
	}
}

// z45 review item 2: A reports SERVING before it sends COMMITTED. When a
// send fails (here A's carrier has no session links), the commit returns
// ErrCommittedNotSent, not a refusal: A serves and B does not yet. A
// repeated commit on A re-checks and re-sends, and then B can commit.
func TestFormationAuthenticatedCommittedNotSent(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.prepared(110)
	g.announce(c.Manifest, fB, fC)
	carrier := g.nodes[fA].carrier
	unlinked, err := NewSessionCarrier(CarrierConfig{Replication: g.nodes[fA].repl})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unlinked.Close() })
	g.nodes[fA].carrier = unlinked
	err = g.nodes[fA].FormationCommit(context.Background(), c)
	if !errors.Is(err, ErrCommittedNotSent) || errors.Is(err, ErrNotFormable) {
		t.Fatalf("commit with unsent COMMITTED votes: %v", err)
	}
	g.wantServing(fA, "after its commit, though COMMITTED was not sent")
	g.wantRefused(fB, c, "without A's COMMITTED vote")
	g.nodes[fA].carrier = carrier
	if err := g.nodes[fA].FormationCommit(context.Background(), c); err != nil {
		t.Fatalf("repeated commit on A: %v", err)
	}
	g.awaitVote(fB, g.authority.Sequencer, c.Manifest, record.FormationCommitted)
	if err := g.nodes[fB].FormationCommit(context.Background(), c); err != nil {
		t.Fatalf("B's commit after A re-sent: %v", err)
	}
	g.wantServing(fB, "after A re-sent COMMITTED")
}

// z45 review item 1 (mutant M8): votes are read only under the installed
// authority's hash; under any other hash none are returned, so a commit
// checked against another authority finds no vote.
func TestFormationAuthenticatedVotesOnlyUnderInstalledHash(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.prepared(111)
	g.announce(c.Manifest, fB, fC)
	if votes := g.nodes[fA].repl.formationVotes(g.hash); len(votes) != 2 {
		t.Fatalf("votes under the installed hash: %v", votes)
	}
	other := g.hash
	other[0] ^= 1
	if votes := g.nodes[fA].repl.formationVotes(other); len(votes) != 0 {
		t.Fatalf("votes under another hash: %v", votes)
	}
	if err := g.nodes[fA].authenticated(g.authority, other, c.Manifest); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("votes checked under another hash: %v", err)
	}
}
