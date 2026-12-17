package normalnode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// 055 review round 1: a rolled-back control root (B1) and the surviving
// mutants (N1).

// rollBack removes committed.json on member i: its control root as restored
// from a snapshot taken between its prepare and its commit.
func (g *formationGroup) rollBack(i int) {
	g.t.Helper()
	if err := os.Remove(filepath.Join(g.dirs[i], formationRoot, id(1).String(), committedName)); err != nil {
		g.t.Fatal(err)
	}
}

// restartAll restarts every member on its own disk and installs an authority
// naming A's and B's new launches (the test installs it directly: replacing
// an installed authority is R17/R19, not implemented), then reconnects.
func (g *formationGroup) restartAll(lineage byte) {
	g.t.Helper()
	for i := range g.nodes {
		_ = g.nodes[i].Close()
	}
	for i := range g.nodes {
		g.start(i, g.dirs[i], true)
	}
	g.authority.Sequencer, g.authority.OwnerPartner = g.launch(fA), g.launch(fB)
	g.authority.FenceLineage = append(g.authority.FenceLineage, record.Hash{lineage})
	var err error
	if g.hash, err = record.NormalAuthorityHash(g.authority); err != nil {
		g.t.Fatal(err)
	}
	for i, n := range g.nodes {
		if err := n.repl.Install(g.authority); err != nil {
			g.t.Fatalf("member %d install: %v", i, err)
		}
	}
	g.connect(fA, fB)
	g.connect(fC, fA)
}

// The reviewer's probe (B1): every member's control root is rolled back to
// before its commit while A and B still serve, and C restarts. On b132e26
// the recovery re-formed this group, which had served. Now A and B refuse
// to abandon while they report SERVING, so no recovery can be prepared, and
// A and B keep serving by the original formation.
func TestFormationRecoveryReviewProbeRestoredControlRoot(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.form()
	h, err := c.Manifest.Hash()
	if err != nil {
		t.Fatal(err)
	}
	ref := FormationRef{Formation: c.Manifest.Formation, Manifest: h}
	for i := range g.nodes {
		g.rollBack(i)
	}
	g.restartC()
	for _, i := range []int{fA, fB} {
		if err := g.nodes[i].FormationAbandon(context.Background(), ref, AbandonPrecondition); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("member %d abandoned while it reports SERVING: %v", i, err)
		}
		if _, err := g.nodes[i].FormationRecoveryAttest(context.Background(), ref); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("member %d attested a recovery while it reports SERVING: %v", i, err)
		}
		g.wantServing(i, "by the original formation after refused recovery steps")
	}
	// C (rolled back and restarted) may abandon and attest locally, but its
	// recovery preparation has no partner: A cannot prepare the superseding
	// manifest, so A never holds C's vote of it nor commits it.
	if err := g.nodes[fC].FormationAbandon(context.Background(), ref, AbandonPrecondition); err != nil {
		t.Fatalf("C abandon: %v", err)
	}
	a, err := g.nodes[fC].FormationRecoveryAttest(context.Background(), ref)
	if err != nil {
		t.Fatalf("C recovery attest: %v", err)
	}
	m := FormationManifest{Formation: id(201), Cluster: id(1), Closure: g.authority.Closure, Authority: g.hash,
		Members: []record.Launch{g.launch(fC), g.launch(fA), g.launch(fB)}, Supersedes: a.Supersedes}
	if _, err := g.nodes[fA].FormationPrepare(context.Background(), m); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("serving A prepared a recovery: %v", err)
	}
}

// One member that never rolled back, or one that cannot be reached, refuses
// the recovery: here only C is rolled back and every member restarted, so
// nobody reports SERVING, yet A and B hold committed.json and refuse to
// abandon, and C's local recovery reaches SERVING nowhere.
func TestFormationRecoveryOneRolledBackMemberRefused(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.form()
	h, err := c.Manifest.Hash()
	if err != nil {
		t.Fatal(err)
	}
	ref := FormationRef{Formation: c.Manifest.Formation, Manifest: h}
	g.rollBack(fC)
	g.restartAll(3)
	for _, i := range []int{fA, fB} {
		if err := g.nodes[i].FormationAbandon(context.Background(), ref, AbandonPrecondition); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("member %d abandoned a formation it committed: %v", i, err)
		}
	}
	if err := g.nodes[fC].FormationAbandon(context.Background(), ref, AbandonPrecondition); err != nil {
		t.Fatalf("C abandon: %v", err)
	}
	for i := range g.nodes {
		g.wantNotServing(i, "with a single rolled-back member")
	}
}

// A member that cannot be reached gives no vote: with every member
// recovered and prepared, A's commit of the superseding manifest is refused
// while C's session is gone, and C's vote counts only once it is sent.
func TestFormationRecoveryUnreachableMemberRefused(t *testing.T) {
	g := newFormationGroup(t, true)
	_, ref := g.halfFormed(202)
	g.restartC()
	g.abandonAll(ref)
	var atts []FormationAttestation
	for i, n := range g.nodes {
		a, err := n.FormationRecoveryAttest(context.Background(), ref)
		if err != nil {
			t.Fatalf("member %d recovery attest: %v", i, err)
		}
		atts = append(atts, a)
	}
	m := g.manifest(203, atts)
	c := FormationCommit{Manifest: m, Receipts: g.prepare([]int{fA, fB, fC}, m)}
	g.announce(m, fB)
	g.wantRefused(fA, c, "without the unreachable C's recovery vote")
	// C's vote is its authenticated attestation: it re-checks its evidence
	// when sent. With its abandoned set damaged (a committed.json appears)
	// it refuses to announce.
	stray := filepath.Join(g.nodes[fC].formation.abandonedDir(ref.Formation), committedName)
	if err := os.WriteFile(stray, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := g.nodes[fC].FormationAnnounce(context.Background()); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("C announced over a committed record: %v", err)
	}
	g.wantRefused(fA, c, "after C refused to attest")
	if err := os.Remove(stray); err != nil {
		t.Fatal(err)
	}
	g.announce(m, fC)
	if err := g.nodes[fA].FormationCommit(context.Background(), c); err != nil {
		t.Fatalf("A's commit with every recovery vote: %v", err)
	}
}

// Every member rolled back to before its commit and restarted: the
// remaining precondition (no rollback of ALL members' control roots to
// before commit; delegated, Replication-protocol-formation-recovery.md).
// While any member still reports SERVING its recovery steps are refused;
// once all restarted, nothing on any member distinguishes the state from a
// group that never committed, and the procedure re-forms the group. This
// test pins that limit so that a future restore marker or Backing-store
// reconciliation (the delegated decision) changes it on purpose.
func TestFormationRecoveryAllRolledBackPrecondition(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.form()
	h, err := c.Manifest.Hash()
	if err != nil {
		t.Fatal(err)
	}
	ref := FormationRef{Formation: c.Manifest.Formation, Manifest: h}
	for i := range g.nodes {
		g.rollBack(i)
	}
	for i, n := range g.nodes {
		if err := n.FormationAbandon(context.Background(), ref, AbandonPrecondition); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("member %d abandoned while it reports SERVING: %v", i, err)
		}
	}
	g.restartAll(4)
	g.abandonAll(ref)
	g.recover(204, ref) // undetectable without the delegated restore rule
}

// craftAbandoned writes an abandoned formation directory on member i by
// hand: prepared.json of m, abandoned.json naming by, plus extra files.
func (g *formationGroup) craftAbandoned(i int, m FormationManifest, by record.Launch, extra ...string) FormationRef {
	g.t.Helper()
	h, err := m.Hash()
	if err != nil {
		g.t.Fatal(err)
	}
	dir := g.nodes[i].formation.abandonedDir(m.Formation)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		g.t.Fatal(err)
	}
	prep, err := json.Marshal(preparedRecord{Scheme: formationScheme, Manifest: m})
	if err != nil {
		g.t.Fatal(err)
	}
	ab, err := json.Marshal(abandonedRecord{Scheme: formationScheme, Formation: m.Formation, Manifest: h, By: by, Precondition: AbandonPrecondition})
	if err != nil {
		g.t.Fatal(err)
	}
	files := map[string][]byte{preparedName: prep, abandonedName: ab}
	for _, name := range extra {
		files[name] = []byte(`{}`)
	}
	for name, raw := range files {
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			g.t.Fatal(err)
		}
	}
	return FormationRef{Formation: m.Formation, Manifest: h}
}

// The checks the reviewers' surviving mutants dropped (N1), each on a
// hand-made abandoned set of a fresh C (one lifetime, accounted as current):
// M1 members not the installed Admitted set, M2 an abandoned record from
// another node, M4 an extra file in the abandoned set. A well-formed set
// is accepted, so each refusal is that check's.
func TestFormationRecoveryAbandonedSetChecks(t *testing.T) {
	for _, tc := range []struct {
		name    string
		members []int
		by      int
		extra   []string
		ok      bool
	}{
		{"well formed", []int{fC, fA, fB}, fC, nil, true},
		{"M1 members not the admitted set", []int{fC, fA}, fC, nil, false},
		{"M2 abandoned by another node", []int{fC, fA, fB}, fB, nil, false},
		{"M4 an extra committed record", []int{fC, fA, fB}, fC, []string{committedName}, false},
	} {
		g := newFormationGroup(t, true)
		m := FormationManifest{Formation: id(210), Cluster: id(1), Closure: g.authority.Closure, Authority: g.hash}
		for _, i := range tc.members {
			m.Members = append(m.Members, g.launch(i))
		}
		ref := g.craftAbandoned(fC, m, g.launch(tc.by), tc.extra...)
		_, err := g.nodes[fC].FormationRecoveryAttest(context.Background(), ref)
		if tc.ok != (err == nil) || !tc.ok && !errors.Is(err, ErrNotFormable) {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
}

// M6: the live directory must be exactly an uncommitted preparation; a
// committed record beside a leftover abandoned record refuses. M12: an
// existing abandoned directory of the same formation refuses the move and
// leaves the live directory intact.
func TestFormationAbandonLiveDirectoryChecks(t *testing.T) {
	g := newFormationGroup(t, true)
	_, ref := g.halfFormed(214)
	n := g.nodes[fC]
	raw, err := json.Marshal(abandonedRecord{Scheme: formationScheme, Formation: ref.Formation, Manifest: ref.Manifest, By: g.launch(fC), Precondition: AbandonPrecondition})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.formation.write(context.Background(), abandonedName, raw); err != nil {
		t.Fatal(err)
	}
	if err := n.formation.write(context.Background(), committedName, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := n.FormationAbandon(context.Background(), ref, AbandonPrecondition); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("M6: abandon beside a committed record: %v", err)
	}
	if err := os.Remove(filepath.Join(n.formation.dir, committedName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(n.formation.abandonedDir(ref.Formation), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := n.FormationAbandon(context.Background(), ref, AbandonPrecondition); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("M12: abandon onto an existing directory: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(n.formation.dir, preparedName)); err != nil {
		t.Fatalf("the live directory was not left intact: %v", err)
	}
}

// M9: attestations of different recoveries are never mixed in a manifest.
func TestFormationManifestRefusesMixedRecoveries(t *testing.T) {
	g := newFormationGroup(t, true)
	atts := g.attestAll()
	one, two := FormationRef{Formation: id(215), Manifest: record.Hash{1}}, FormationRef{Formation: id(216), Manifest: record.Hash{2}}
	for i := range atts {
		atts[i].Supersedes = &one
	}
	if _, err := NewFormationManifest(id(217), g.authority, atts); err != nil {
		t.Fatalf("one recovery: %v", err)
	}
	atts[fC].Supersedes = &two
	if _, err := NewFormationManifest(id(217), g.authority, atts); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("different recoveries mixed: %v", err)
	}
}

// The operator confirms the precondition explicitly (observer addition to
// B1): without AbandonPrecondition verbatim the abandon refuses and writes
// nothing; with it, abandoned.json records the confirmation, and a record
// without it is no evidence of a recovery.
func TestFormationAbandonNeedsTheConfirmedPrecondition(t *testing.T) {
	g := newFormationGroup(t, true)
	_, ref := g.halfFormed(218)
	n := g.nodes[fC]
	for _, confirm := range []string{"", "yes", AbandonPrecondition + " "} {
		if err := n.FormationAbandon(context.Background(), ref, confirm); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("abandon confirming %q: %v", confirm, err)
		}
		if names := g.formationNames(fC); len(names) != 1 || names[0] != id(1).String() {
			t.Fatalf("an unconfirmed abandon changed state: %v", names)
		}
	}
	if err := n.FormationAbandon(context.Background(), ref, AbandonPrecondition); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(n.formation.abandonedDir(ref.Formation), abandonedName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rec abandonedRecord
	if err := json.Unmarshal(raw, &rec); err != nil || rec.Precondition != AbandonPrecondition {
		t.Fatalf("abandoned.json %s: %v", raw, err)
	}
	rec.Precondition = ""
	unconfirmed, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, unconfirmed, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := n.FormationRecoveryAttest(context.Background(), ref); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("recovery attest over an unconfirmed abandon: %v", err)
	}
}

// Defence in depth: a recovery attestation refuses while this lifetime
// reports SERVING (here reported directly, after the abandon), and A
// re-checks its own evidence at commit: a committed record appearing in its
// abandoned set refuses the commit though every vote is held.
func TestFormationRecoveryRechecksAtAttestAndCommit(t *testing.T) {
	g := newFormationGroup(t, true)
	_, ref := g.halfFormed(219)
	g.abandonAll(ref)
	var atts []FormationAttestation
	for i, n := range g.nodes {
		a, err := n.FormationRecoveryAttest(context.Background(), ref)
		if err != nil {
			t.Fatalf("member %d recovery attest: %v", i, err)
		}
		atts = append(atts, a)
	}
	m := g.manifest(220, atts)
	c := FormationCommit{Manifest: m, Receipts: g.prepare([]int{fA, fB, fC}, m)}
	g.announce(m, fB, fC)
	stray := filepath.Join(g.nodes[fA].formation.abandonedDir(ref.Formation), committedName)
	if err := os.WriteFile(stray, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	g.wantRefused(fA, c, "with a committed record in its abandoned set")
	if err := os.Remove(stray); err != nil {
		t.Fatal(err)
	}
	if err := g.nodes[fA].FormationCommit(context.Background(), c); err != nil {
		t.Fatalf("A's commit with intact evidence: %v", err)
	}
	if _, err := g.nodes[fA].FormationRecoveryAttest(context.Background(), ref); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("serving A attested a recovery: %v", err)
	}

	g2 := newFormationGroup(t, true)
	_, ref2 := g2.halfFormed(221)
	if err := g2.nodes[fC].FormationAbandon(context.Background(), ref2, AbandonPrecondition); err != nil {
		t.Fatal(err)
	}
	serving := recovery.Status{Closure: g2.authority.Closure, Phase: recovery.Serving, Hold: recovery.Running, RecoveryReady: true}
	if err := g2.nodes[fC].repl.ReportReadiness(g2.hash, serving); err != nil {
		t.Fatal(err)
	}
	if _, err := g2.nodes[fC].FormationRecoveryAttest(context.Background(), ref2); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("a member reporting SERVING attested a recovery: %v", err)
	}
}
