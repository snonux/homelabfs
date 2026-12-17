package normalnode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Recovery of a half-formed group (W1, task 055, Y2): a member restarted
// between attesting and committing leaves the group closed until the
// explicit operator procedure (abandon, recovery attestation, the z45 steps
// over a superseding manifest) re-forms it.

// halfFormed prepares every member under seed, has B and C announce, and
// returns the stuck formation's commit and its ref. Nobody committed.
func (g *formationGroup) halfFormed(seed byte) (FormationCommit, FormationRef) {
	g.t.Helper()
	c := g.prepared(seed)
	g.announce(c.Manifest, fB, fC)
	h, err := c.Manifest.Hash()
	if err != nil {
		g.t.Fatal(err)
	}
	return c, FormationRef{Formation: c.Manifest.Formation, Manifest: h}
}

// restartC restarts C on its own disk; A's Authorizer and transport then
// expect C's new incarnation (the existing operator paths for a reconciled
// peer lifetime) and C-A reconnects.
func (g *formationGroup) restartC() {
	g.t.Helper()
	dir := g.dirs[fC]
	_ = g.nodes[fC].Close()
	g.await("A drops C's session", func() bool { _, ok := g.nodes[fA].repl.SessionWith(formationIDs[fC]); return !ok })
	g.start(fC, dir, true)
	g.installAll()
	g.expect(fA, fC)
	g.connect(fC, fA)
}

// expect has member i's transport (and, unless j is A or B, its Authorizer)
// expect member j's current incarnation.
func (g *formationGroup) expect(i, j int) {
	g.t.Helper()
	l := g.launch(j)
	if err := g.nodes[i].Transport().ExpectIncarnation(l.Node, l.Incarnation); err != nil {
		g.t.Fatal(err)
	}
	if j == fC {
		if err := g.nodes[i].repl.ExpectIncarnation(l); err != nil {
			g.t.Fatal(err)
		}
	}
}

// abandonAll runs recovery step 1 on every member.
func (g *formationGroup) abandonAll(ref FormationRef) {
	g.t.Helper()
	for i, n := range g.nodes {
		if err := n.FormationAbandon(context.Background(), ref, AbandonPrecondition); err != nil {
			g.t.Fatalf("member %d abandon: %v", i, err)
		}
	}
}

// recover runs recovery steps 2 and 3 on every member and checks that
// every member serves by the recovery formation.
func (g *formationGroup) recover(seed byte, ref FormationRef) FormationCommit {
	g.t.Helper()
	var atts []FormationAttestation
	for i, n := range g.nodes {
		a, err := n.FormationRecoveryAttest(context.Background(), ref)
		if err != nil {
			g.t.Fatalf("member %d recovery attest: %v", i, err)
		}
		atts = append(atts, a)
	}
	m := g.manifest(seed, atts)
	if m.Supersedes == nil || *m.Supersedes != ref {
		g.t.Fatalf("recovery manifest supersedes %v, want %v", m.Supersedes, ref)
	}
	c := FormationCommit{Manifest: m, Receipts: g.prepare([]int{fA, fB, fC}, m)}
	g.announce(m, fB, fC)
	for i, n := range g.nodes {
		if i != fA {
			g.awaitVote(i, g.authority.Sequencer, m, record.FormationCommitted)
		}
		if err := n.FormationCommit(context.Background(), c); err != nil {
			g.t.Fatalf("member %d recovery commit: %v", i, err)
		}
		g.wantServing(i, "after the recovery formation")
	}
	return c
}

// formationNames lists member i's formation-v1 entries.
func (g *formationGroup) formationNames(i int) []string {
	g.t.Helper()
	entries, err := os.ReadDir(filepath.Join(g.dirs[i], formationRoot))
	if err != nil {
		g.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// The task's case: C restarts between attesting (and preparing) and
// committing. The group stays closed: C's new lifetime cannot attest,
// prepare or commit, and A's commit lacks C's vote. The explicit recovery
// re-forms it, and the abandoned records stay preserved.
func TestFormationRecoveryHalfFormedGroupServes(t *testing.T) {
	g := newFormationGroup(t, true)
	c, ref := g.halfFormed(120)
	g.restartC()
	if _, err := g.nodes[fC].FormationAttest(context.Background()); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("restarted C attested: %v", err)
	}
	if _, err := g.nodes[fC].FormationPrepare(context.Background(), c.Manifest); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("restarted C prepared: %v", err)
	}
	g.wantRefused(fA, c, "without the restarted C's vote")
	for _, i := range []int{fB, fC} {
		g.wantRefused(i, c, "in a half-formed group")
	}
	g.abandonAll(ref)
	g.abandonAll(ref) // a repeat only re-checks
	g.recover(121, ref)
	for i := range g.nodes {
		names := g.formationNames(i)
		want := []string{id(1).String(), id(1).String() + abandonedInfix + ref.Formation.String()}
		if !slices.Equal(names, want) {
			t.Fatalf("member %d formation state %v, want %v", i, names, want)
		}
		live, err := os.ReadDir(filepath.Join(g.dirs[i], formationRoot, id(1).String()))
		if err != nil || len(live) != 2 || live[0].Name() != committedName || live[1].Name() != preparedName {
			t.Fatalf("member %d live records %v: %v", i, live, err)
		}
	}
	// The abandoned formation stays dead: its commit is refused everywhere,
	// and with the recovery formation live (and committed) no member attests
	// another recovery from it.
	for i, n := range g.nodes {
		if err := n.FormationCommit(context.Background(), c); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("member %d committed the abandoned formation: %v", i, err)
		}
		if _, err := n.FormationRecoveryAttest(context.Background(), ref); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("member %d attested a second recovery over a live formation: %v", i, err)
		}
	}
}

// A restarts before committing: the operator installs a new authority
// naming A's new launch everywhere, and the recovery re-forms under it.
func TestFormationRecoverySequencerRestarted(t *testing.T) {
	g := newFormationGroup(t, true)
	_, ref := g.halfFormed(122)
	dir := g.dirs[fA]
	_ = g.nodes[fA].Close()
	g.start(fA, dir, true)
	g.authority.Sequencer = g.launch(fA)
	g.authority.FenceLineage = append(g.authority.FenceLineage, record.Hash{2})
	var err error
	if g.hash, err = record.NormalAuthorityHash(g.authority); err != nil {
		t.Fatal(err)
	}
	// Replacing the authority file is an authority transition (R17/R19),
	// not implemented; the test installs the new authority directly.
	for i, n := range g.nodes {
		if err := n.repl.Install(g.authority); err != nil {
			t.Fatalf("member %d install: %v", i, err)
		}
	}
	g.expect(fB, fA)
	g.expect(fC, fA)
	g.connect(fA, fB)
	g.connect(fC, fA)
	for i := range g.nodes {
		g.wantNotServing(i, "in a half-formed group after A's restart")
	}
	g.abandonAll(ref)
	g.recover(123, ref)
}

// A group that committed anywhere is not recoverable: A records
// committed.json before it reports SERVING, so A's abandon is refused and A
// keeps serving; B and C may abandon (they never served), but no member can
// then recover alongside A.
func TestFormationRecoveryRefusedAfterACommitted(t *testing.T) {
	g := newFormationGroup(t, true)
	c, ref := g.halfFormed(124)
	if err := g.nodes[fA].FormationCommit(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	g.wantServing(fA, "after its commit")
	if err := g.nodes[fA].FormationAbandon(context.Background(), ref, AbandonPrecondition); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("A abandoned a formation it committed: %v", err)
	}
	g.wantServing(fA, "after a refused abandon")
	if _, err := g.nodes[fA].FormationRecoveryAttest(context.Background(), ref); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("A attested a recovery: %v", err)
	}
	if err := g.nodes[fC].FormationAbandon(context.Background(), ref, AbandonPrecondition); err != nil {
		t.Fatalf("C abandon: %v", err)
	}
	a, err := g.nodes[fC].FormationRecoveryAttest(context.Background(), ref)
	if err != nil {
		t.Fatalf("C recovery attest: %v", err)
	}
	m := FormationManifest{Formation: id(125), Cluster: id(1), Closure: g.authority.Closure, Authority: g.hash,
		Members: c.Manifest.Members, Supersedes: a.Supersedes}
	if _, err := g.nodes[fA].FormationPrepare(context.Background(), m); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("committed A prepared a recovery: %v", err)
	}
	// A fully formed group: every member holds committed.json and refuses.
	g2 := newFormationGroup(t, true)
	c2 := g2.form()
	h, err := c2.Manifest.Hash()
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range g2.nodes {
		if err := n.FormationAbandon(context.Background(), FormationRef{Formation: c2.Manifest.Formation, Manifest: h}, AbandonPrecondition); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("formed member %d abandoned: %v", i, err)
		}
		g2.wantServing(i, "after a refused abandon")
	}
}

// The operator must name the stuck formation exactly: another UUID or hash
// is refused and writes nothing. Nothing is inferred: without an abandon, a
// recovery attestation is refused, and so is one for another formation.
func TestFormationRecoveryNeedsTheExplicitFormation(t *testing.T) {
	g := newFormationGroup(t, true)
	_, ref := g.halfFormed(126)
	otherHash := ref
	otherHash.Manifest[0] ^= 1
	for name, bad := range map[string]FormationRef{
		"another formation": {Formation: id(127), Manifest: ref.Manifest},
		"another hash":      otherHash,
		"no formation":      {Manifest: ref.Manifest},
	} {
		if err := g.nodes[fC].FormationAbandon(context.Background(), bad, AbandonPrecondition); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("abandon of %s: %v", name, err)
		}
		if names := g.formationNames(fC); !slices.Equal(names, []string{id(1).String()}) {
			t.Fatalf("a refused abandon (%s) changed state: %v", name, names)
		}
		if _, err := g.nodes[fC].FormationRecoveryAttest(context.Background(), bad); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("recovery attest of %s: %v", name, err)
		}
	}
	if _, err := g.nodes[fC].FormationRecoveryAttest(context.Background(), ref); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("recovery attest without an abandon: %v", err)
	}
	if err := g.nodes[fC].FormationAbandon(context.Background(), ref, AbandonPrecondition); err != nil {
		t.Fatal(err)
	}
	if _, err := g.nodes[fC].FormationRecoveryAttest(context.Background(), FormationRef{Formation: id(127), Manifest: ref.Manifest}); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("recovery attest of a formation never abandoned: %v", err)
	}
	if _, err := g.nodes[fC].FormationRecoveryAttest(context.Background(), ref); err != nil {
		t.Fatalf("recovery attest after the abandon: %v", err)
	}
}

// After the abandon, the formation is dead on that member: its announce
// and commit are refused, even on A holding every PREPARED vote.
func TestFormationAbandonedFormationNeverCommits(t *testing.T) {
	g := newFormationGroup(t, true)
	c, ref := g.halfFormed(128)
	if err := g.nodes[fA].FormationAbandon(context.Background(), ref, AbandonPrecondition); err != nil {
		t.Fatal(err)
	}
	if votes := g.nodes[fA].repl.formationVotes(g.hash); len(votes) != 2 {
		t.Fatalf("A's votes: %v", votes)
	}
	g.wantRefused(fA, c, "after A abandoned the formation")
	if err := g.nodes[fC].FormationAbandon(context.Background(), ref, AbandonPrecondition); err != nil {
		t.Fatal(err)
	}
	if err := g.nodes[fC].FormationAnnounce(context.Background()); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("C announced an abandoned formation: %v", err)
	}
}

// A member that lost its disk holds no abandoned record: it cannot attest
// a recovery, a recovery manifest is refused at its preparation, and its
// first-start attestation cannot be mixed into a recovery manifest.
func TestFormationRecoveryLostDiskMemberRefused(t *testing.T) {
	g := newFormationGroup(t, true)
	_, ref := g.halfFormed(129)
	for _, i := range []int{fA, fB} {
		if err := g.nodes[i].FormationAbandon(context.Background(), ref, AbandonPrecondition); err != nil {
			t.Fatal(err)
		}
	}
	_ = g.nodes[fC].Close()
	g.start(fC, "", true) // C's disk is lost
	g.installAll()
	if _, err := g.nodes[fC].FormationRecoveryAttest(context.Background(), ref); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("a lost disk attested a recovery: %v", err)
	}
	var atts []FormationAttestation
	for _, i := range []int{fA, fB} {
		a, err := g.nodes[i].FormationRecoveryAttest(context.Background(), ref)
		if err != nil {
			t.Fatal(err)
		}
		atts = append(atts, a)
	}
	fresh, err := g.nodes[fC].FormationAttest(context.Background())
	if err != nil {
		t.Fatalf("an empty disk attests locally: %v", err)
	}
	if _, err := NewFormationManifest(id(130), g.authority, append(atts, fresh)); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("a first-start attestation mixed into a recovery: %v", err)
	}
	forged := fresh
	forged.Supersedes = &ref
	m := g.manifest(130, append(atts, forged))
	if _, err := g.nodes[fC].FormationPrepare(context.Background(), m); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("a lost disk prepared a recovery: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(g.dirs[fC], formationRoot)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused recovery prepare wrote state: %v", err)
	}
}

// Every recorded lifetime must be accounted for: one that neither prepared
// nor abandoned the formation may have run ungated and served, so a member
// restarted twice before its abandon refuses. A restart after the abandon is
// accounted for by the abandoning launch.
func TestFormationRecoveryUnaccountedLifetimeRefused(t *testing.T) {
	g := newFormationGroup(t, true)
	_, ref := g.halfFormed(131)
	dir := g.dirs[fC]
	_ = g.nodes[fC].Close()
	g.start(fC, dir, false) // an ungated lifetime: it may have served
	_ = g.nodes[fC].Close()
	g.start(fC, dir, true)
	g.installAll()
	if err := g.nodes[fC].FormationAbandon(context.Background(), ref, AbandonPrecondition); err != nil {
		t.Fatalf("abandon: %v", err)
	}
	if _, err := g.nodes[fC].FormationRecoveryAttest(context.Background(), ref); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("recovery attest with an unaccounted lifetime: %v", err)
	}

	g2 := newFormationGroup(t, true)
	_, ref2 := g2.halfFormed(132)
	g2.restartC()
	if err := g2.nodes[fC].FormationAbandon(context.Background(), ref2, AbandonPrecondition); err != nil {
		t.Fatal(err)
	}
	dir = g2.dirs[fC]
	_ = g2.nodes[fC].Close()
	g2.start(fC, dir, true) // restarted after its abandon
	g2.installAll()
	if _, err := g2.nodes[fC].FormationRecoveryAttest(context.Background(), ref2); err != nil {
		t.Fatalf("recovery attest after a restart following the abandon: %v", err)
	}
}

// A crash between abandoned.json and the move leaves the live directory
// with both records: no recovery attests over it, and a repeated abandon
// completes the move.
func TestFormationAbandonCompletesAfterACrash(t *testing.T) {
	g := newFormationGroup(t, true)
	_, ref := g.halfFormed(133)
	n := g.nodes[fC]
	raw, err := json.Marshal(abandonedRecord{Scheme: formationScheme, Formation: ref.Formation, Manifest: ref.Manifest, By: g.launch(fC), Precondition: AbandonPrecondition})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.formation.write(context.Background(), abandonedName, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := n.FormationRecoveryAttest(context.Background(), ref); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("recovery attest over an unmoved abandon: %v", err)
	}
	if err := n.FormationAbandon(context.Background(), ref, AbandonPrecondition); err != nil {
		t.Fatalf("repeated abandon: %v", err)
	}
	if _, err := n.FormationRecoveryAttest(context.Background(), ref); err != nil {
		t.Fatalf("recovery attest after the completed abandon: %v", err)
	}
}

// Records of the z45 scheme "authenticated-v1" give no proof that the
// member never served (z45 wrote no committed.json), so the abandon is
// refused; so is any unknown entry in the formation directory.
func TestFormationAbandonNeedsTheV2Record(t *testing.T) {
	g := newFormationGroup(t, true)
	_, ref := g.halfFormed(134)
	path := filepath.Join(g.dirs[fC], formationRoot, id(1).String(), preparedName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rec preparedRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	rec.Scheme = "authenticated-v1"
	old, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := g.nodes[fC].FormationAbandon(context.Background(), ref, AbandonPrecondition); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("abandon over an authenticated-v1 record: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(g.dirs[fC], formationRoot, id(1).String(), ".authority-install-0")
	if err := os.WriteFile(stray, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := g.nodes[fC].FormationAbandon(context.Background(), ref, AbandonPrecondition); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("abandon with a stray entry: %v", err)
	}
	if err := os.Remove(stray); err != nil {
		t.Fatal(err)
	}
	if err := g.nodes[fC].FormationAbandon(context.Background(), ref, AbandonPrecondition); err != nil {
		t.Fatalf("abandon over the restored record: %v", err)
	}
}

// A commit records committed.json before SERVING; a different committed
// record refuses the commit and reports nothing.
func TestFormationCommitRecordsCommitted(t *testing.T) {
	g := newFormationGroup(t, true)
	c, _ := g.halfFormed(135)
	path := filepath.Join(g.dirs[fA], formationRoot, id(1).String(), committedName)
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	g.wantRefused(fA, c, "over a foreign committed record")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := g.nodes[fA].FormationCommit(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	var rec committedRecord
	raw, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(raw, &rec)
	}
	h, _ := c.Manifest.Hash()
	if err != nil || rec != (committedRecord{Scheme: formationScheme, Formation: c.Manifest.Formation, Manifest: h, Member: g.launch(fA)}) {
		t.Fatalf("committed record %+v: %v", rec, err)
	}
}

// Without readiness gating the recovery steps refuse and write nothing.
func TestFormationRecoveryOffWithoutReadiness(t *testing.T) {
	g := newFormationGroup(t, false)
	ref := FormationRef{Formation: id(136), Manifest: record.Hash{1}}
	for i, n := range g.nodes {
		if err := n.FormationAbandon(context.Background(), ref, AbandonPrecondition); !errors.Is(err, errReadinessOff) {
			t.Fatalf("member %d abandon without gating: %v", i, err)
		}
		if _, err := n.FormationRecoveryAttest(context.Background(), ref); !errors.Is(err, errReadinessOff) {
			t.Fatalf("member %d recovery attest without gating: %v", i, err)
		}
		if _, err := os.Lstat(filepath.Join(g.dirs[i], formationRoot)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("member %d has formation state without gating: %v", i, err)
		}
	}
}
