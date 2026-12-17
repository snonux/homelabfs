package normalnode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// formationGroup is three real nodes (A = id(3), B = id(4), C = id(2)) with
// readiness gating, each on its own control directory, and the authority
// naming A's and B's actual launches installed on every node. Since z45 each
// node runs a normal Endpoint and a SessionCarrier, and A-B and C-A hold
// authenticated normal socket sessions (the serve path's topology), over
// which the formation votes travel.
type formationGroup struct {
	t         *testing.T
	dirs      [3]string
	nodes     [3]*Node
	authority record.NormalAuthority
	hash      record.Hash
	file      string
}

const fA, fB, fC = 0, 1, 2

var formationIDs = [3]fsapi.UUID{id(3), id(4), id(2)}

func formationLoader() loader {
	var nodes []cluster.Node
	for _, n := range []byte{2, 3, 4} {
		nodes = append(nodes, cluster.Node{ID: id(n), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, n})}})
	}
	return loader{cluster.Config{Cluster: id(1), Revision: 1, Nodes: nodes}}
}

// startFormationNode starts member i on dir (a fresh one if dir is "").
func (g *formationGroup) start(i int, dir string, readiness bool) {
	g.t.Helper()
	if dir == "" {
		dir = g.t.TempDir()
		if err := os.Chmod(dir, 0o700); err != nil {
			g.t.Fatal(err)
		}
	}
	node := formationIDs[i]
	if err := os.WriteFile(filepath.Join(dir, "node.json"), []byte(fmt.Sprintf(`{"format_version":1,"node_id":%q}`, node.String())), 0o600); err != nil && !errors.Is(err, os.ErrExist) {
		g.t.Fatal(err)
	}
	cfg := Config{ControlDir: dir, Node: node, Loader: formationLoader(),
		Transport: transport.Config{Local: netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, node[15]}), 0), Network: transport.TCP{}, Normal: true,
			Limits: transport.Limits{Message: 1 << 16, Queue: 4, Bytes: 1 << 20, Operations: 4}, MaxConnections: 8, Timeout: 10 * time.Second},
		Replication: ReplicationConfig{Enabled: true, AuthorityFile: g.file, Dependencies: emptyCoverage{}}}
	if readiness {
		cfg.Replication.Readiness = &ReadinessOptions{}
	}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		g.t.Fatal(err)
	}
	g.t.Cleanup(func() { _ = n.Close() })
	// Start builds a carrier only over role state, whose store needs an
	// authority of its own; formation needs none of it, so the test builds
	// the node's carrier over its Replication directly.
	carrier, err := NewSessionCarrier(CarrierConfig{Replication: n.repl})
	if err == nil {
		err = n.Attach(carrier)
	}
	if err != nil {
		g.t.Fatal(err)
	}
	n.carrier = carrier
	g.dirs[i], g.nodes[i] = dir, n
}

// emptyCoverage is a session manifest with nothing held: a fresh group.
type emptyCoverage struct{}

func (emptyCoverage) Coverage(record.Launch) (Coverage, error) { return Coverage{}, nil }

// connect opens an authenticated normal session from member x to member y
// (x dials control and live, y accepts) on both carriers, and waits until
// both sides hold it READY.
func (g *formationGroup) connect(x, y int) {
	g.t.Helper()
	ctx, cancel := context.WithTimeout(g.t.Context(), 10*time.Second)
	defer cancel()
	addr, err := g.nodes[y].Transport().Address()
	if err != nil {
		g.t.Fatal(err)
	}
	// A replaced session (TestFormationAuthenticatedReplayRefused) is gone
	// from y's Replication, which the caller waits on, before y's transport
	// detaches its old control socket; until then y refuses a second control
	// session and the dial reads EOF (x55). So the control dial retries,
	// bounded, until y's endpoint has let the old session go. The live dial
	// joins the new control session and needs no retry.
	dialed := map[transport.Class]*transport.Conn{}
	if dialed[transport.Control], err = g.nodes[x].Transport().Reconnect(ctx, formationIDs[y], addr, transport.Control,
		transport.Backoff{Initial: time.Millisecond, Maximum: 50 * time.Millisecond, Attempts: 100}); err != nil {
		g.t.Fatalf("dial %d -> %d control: %v", x, y, err)
	}
	if dialed[transport.Live], err = g.nodes[x].Transport().Dial(ctx, formationIDs[y], addr, transport.Live); err != nil {
		g.t.Fatalf("dial %d -> %d live: %v", x, y, err)
	}
	accepted := map[transport.Class]*transport.Conn{}
	for range 2 {
		c, err := g.nodes[y].Transport().Accept(ctx)
		if err != nil {
			g.t.Fatal(err)
		}
		accepted[c.Info().Class] = c
	}
	mine, err := NewSocketLink(dialed[transport.Control], dialed[transport.Live])
	if err != nil {
		g.t.Fatal(err)
	}
	theirs, err := NewSocketLink(accepted[transport.Control], accepted[transport.Live])
	if err != nil {
		g.t.Fatal(err)
	}
	if err := g.nodes[x].carrier.OpenSocket(ctx, id(1), mine); err != nil {
		g.t.Fatal(err)
	}
	if err := g.nodes[y].carrier.OpenSocket(ctx, id(1), theirs); err != nil {
		g.t.Fatal(err)
	}
	session := sessionOfLink(mine)
	g.await(fmt.Sprintf("session %d-%d READY", x, y), func() bool {
		return g.nodes[x].repl.SessionReady(session) && g.nodes[y].repl.SessionReady(session)
	})
}

// await polls cond for up to 10 s.
func (g *formationGroup) await(what string, cond func() bool) {
	g.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			for i, n := range g.nodes {
				g.t.Logf("member %d carrier: %v", i, n.carrier.LastError())
			}
			g.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// awaitVote waits until member i holds a vote of m and phase from launch.
func (g *formationGroup) awaitVote(i int, from record.Launch, m FormationManifest, phase uint8) {
	g.t.Helper()
	h, err := m.Hash()
	if err != nil {
		g.t.Fatal(err)
	}
	want := record.FormationVote{Formation: m.Formation, Manifest: h, Phase: phase}
	g.await(fmt.Sprintf("member %d vote %d from %v", i, phase, from.Node), func() bool {
		return g.nodes[i].repl.formationVotes(g.hash)[from] == want
	})
}

// launch is member i's current launch.
func (g *formationGroup) launch(i int) record.Launch { return g.nodes[i].repl.local }

// announce has every member in members send A its PREPARED vote of m and
// waits until A holds each.
func (g *formationGroup) announce(m FormationManifest, members ...int) {
	g.t.Helper()
	for _, i := range members {
		if err := g.nodes[i].FormationAnnounce(context.Background()); err != nil {
			g.t.Fatalf("member %d announce: %v", i, err)
		}
		g.awaitVote(fA, g.launch(i), m, record.FormationPrepared)
	}
}

func newFormationGroup(t *testing.T, readiness bool) *formationGroup {
	t.Helper()
	g := &formationGroup{t: t, file: filepath.Join(t.TempDir(), "authority")}
	for i := range g.nodes {
		g.start(i, "", readiness)
	}
	launch := func(i int) record.Launch {
		id := g.nodes[i].lifetime.Identity()
		return record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	}
	ids := []fsapi.UUID{id(2), id(3), id(4)}
	g.authority = record.NormalAuthority{Cluster: id(1), Registry: id(10), RegistryRevision: 1, RecoveryGeneration: id(11), Closure: id(12), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Replicas: ids}},
		Sequencer: launch(fA), OwnerPartner: launch(fB), FenceLineage: []record.Hash{{1}}}
	if err := InstallAuthorityFile(g.file, g.authority); err != nil {
		t.Fatal(err)
	}
	g.installAll()
	var err error
	if g.hash, err = record.NormalAuthorityHash(g.authority); err != nil {
		t.Fatal(err)
	}
	g.connect(fA, fB)
	g.connect(fC, fA)
	return g
}

func (g *formationGroup) installAll() {
	g.t.Helper()
	for _, n := range g.nodes {
		if ok, err := n.InstallAuthority(); err != nil || !ok {
			g.t.Fatalf("install: %v %v", ok, err)
		}
	}
}

func (g *formationGroup) attestAll() []FormationAttestation {
	g.t.Helper()
	var atts []FormationAttestation
	for i, n := range g.nodes {
		a, err := n.FormationAttest(context.Background())
		if err != nil {
			g.t.Fatalf("member %d attest: %v", i, err)
		}
		atts = append(atts, a)
	}
	return atts
}

func (g *formationGroup) manifest(seed byte, atts []FormationAttestation) FormationManifest {
	g.t.Helper()
	m, err := NewFormationManifest(id(seed), g.authority, atts)
	if err != nil {
		g.t.Fatal(err)
	}
	return m
}

func (g *formationGroup) prepare(members []int, m FormationManifest) []FormationReceipt {
	g.t.Helper()
	var rs []FormationReceipt
	for _, i := range members {
		r, err := g.nodes[i].FormationPrepare(context.Background(), m)
		if err != nil {
			g.t.Fatalf("member %d prepare: %v", i, err)
		}
		rs = append(rs, r)
	}
	return rs
}

// form runs the whole initialisation on every member: attest, prepare, B's
// and C's PREPARED votes to A, A's commit (sending its COMMITTED votes), then
// B's and C's commits once they hold A's vote. Every member then serves.
func (g *formationGroup) form() FormationCommit {
	g.t.Helper()
	m := g.manifest(90, g.attestAll())
	c := FormationCommit{Manifest: m, Receipts: g.prepare([]int{fA, fB, fC}, m)}
	g.announce(m, fB, fC)
	for i, n := range g.nodes {
		if g.servingReady(i) {
			g.t.Fatalf("member %d ServingReady before its commit", i)
		}
		if i != fA {
			g.awaitVote(i, g.authority.Sequencer, m, record.FormationCommitted)
		}
		if err := n.FormationCommit(context.Background(), c); err != nil {
			g.t.Fatalf("member %d commit: %v", i, err)
		}
		g.wantServing(i, "after its authenticated commit")
	}
	return c
}

func (g *formationGroup) wantServing(i int, why string) {
	g.t.Helper()
	if !g.servingReady(i) {
		s, _ := g.nodes[i].readiness.Status(g.authority.Closure)
		g.t.Fatalf("member %d not ServingReady %s: %+v", i, why, s)
	}
}

func (g *formationGroup) servingReady(i int) bool {
	return g.nodes[i].readiness.ServingReady(g.authority.Closure, g.hash)
}

func (g *formationGroup) wantNotServing(i int, why string) {
	g.t.Helper()
	if g.servingReady(i) {
		g.t.Fatalf("member %d ServingReady %s", i, why)
	}
	if err := g.nodes[i].Replication().Ready(); !errors.Is(err, ErrNotServingReady) {
		g.t.Fatalf("member %d admitted %s: %v", i, why, err)
	}
}

// A fresh start of every configured member records the explicit
// initialisation on each member, but stays fail closed until the commit:
// after attesting, preparing and announcing (z45), no member serves. The
// only record is prepared.json, marked with the authenticated scheme
// ("authenticated-v2" since 055); no commit record exists before a commit
// (review round 2, B1). Until z45 this test formed the
// group completely and asserted that it stayed closed with the scheme
// "unauthenticated-v1"; an authenticated commit now serves
// (TestFormationAuthenticatedFreshGroupServes).
func TestFormationFreshStartRecordsButStaysClosed(t *testing.T) {
	g := newFormationGroup(t, true)
	for i := range g.nodes {
		g.wantNotServing(i, "on a fresh start without formation")
	}
	m := g.manifest(90, g.attestAll())
	g.prepare([]int{fA, fB, fC}, m)
	g.announce(m, fB, fC)
	for i := range g.nodes {
		g.wantNotServing(i, "before its commit")
		dir := filepath.Join(g.dirs[i], formationRoot, id(1).String())
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 || entries[0].Name() != preparedName {
			t.Fatalf("member %d formation records %v: %v", i, entries, err)
		}
		var rec map[string]json.RawMessage
		raw, err := os.ReadFile(filepath.Join(dir, preparedName))
		if err == nil {
			err = json.Unmarshal(raw, &rec)
		}
		if err != nil || string(rec["scheme"]) != `"authenticated-v2"` {
			t.Fatalf("member %d prepared.json scheme %s: %v", i, rec["scheme"], err)
		}
	}
}

// Mutant MC2 (review round 2): a formed member restarted on its own disk
// must not take its formation record as proof of formation.
func TestFormationRestartAfterFormationStaysClosed(t *testing.T) {
	g := newFormationGroup(t, true)
	g.form()
	dir := g.dirs[fC]
	_ = g.nodes[fC].Close()
	g.start(fC, dir, true)
	g.installAll()
	g.wantNotServing(fC, "after a restart on a disk holding formation records")
}

// A prepared record of another scheme, without the scheme key or with an
// unknown field is never read as this scheme's (review round 3, N1 and N3).
// Since z45 the record carries an authenticated scheme ("authenticated-v2"
// since 055), and zz4's "unauthenticated-v1" and z45's "authenticated-v1"
// are among the refused schemes: such a record is never
// upgraded or trusted, for a commit or an announcement. The group is formed
// first, so only the record decides.
func TestFormationPreparedSchemeChecked(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.form()
	path := filepath.Join(g.dirs[fC], formationRoot, id(1).String(), preparedName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	scheme := []byte(`"scheme":"authenticated-v2"`)
	for name, bad := range map[string][]byte{
		"another scheme": bytes.Replace(raw, scheme, []byte(`"scheme":"authenticated-v3"`), 1),
		"the old scheme": bytes.Replace(raw, scheme, []byte(`"scheme":"unauthenticated-v1"`), 1),
		"the z45 scheme": bytes.Replace(raw, scheme, []byte(`"scheme":"authenticated-v1"`), 1),
		"empty scheme":   bytes.Replace(raw, scheme, []byte(`"scheme":""`), 1),
		"no scheme key":  bytes.Replace(raw, append(scheme, ','), nil, 1),
		"unknown field":  bytes.Replace(raw, []byte("{"), []byte(`{"authenticated":true,`), 1),
	} {
		if bytes.Equal(bad, raw) {
			t.Fatalf("%s: the record was not changed", name)
		}
		if err := os.WriteFile(path, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := g.nodes[fC].FormationCommit(context.Background(), c); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("commit over a prepared record with %s: %v", name, err)
		}
		if err := g.nodes[fC].FormationAnnounce(context.Background()); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("announce over a prepared record with %s: %v", name, err)
		}
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := g.nodes[fC].FormationCommit(context.Background(), c); err != nil {
		t.Fatalf("commit over the restored record: %v", err)
	}
}

// A commit of a manifest this node never prepared is refused, even naming
// the same members with a complete receipt set (review round 3, N2).
func TestFormationCommitNeedsThePreparedManifest(t *testing.T) {
	g := newFormationGroup(t, true)
	m := g.manifest(88, g.attestAll())
	g.prepare([]int{fA, fB, fC}, m)
	other := m
	other.Formation = id(87)
	h, err := other.Hash()
	if err != nil {
		t.Fatal(err)
	}
	c := FormationCommit{Manifest: other}
	for _, l := range other.Members {
		c.Receipts = append(c.Receipts, FormationReceipt{Formation: other.Formation, Member: l, Manifest: h})
	}
	if err := g.nodes[fC].FormationCommit(context.Background(), c); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("commit of a manifest this node never prepared: %v", err)
	}
}

// A member that lost its state looks empty, but cannot re-form and never
// reaches ServingReady: the others refuse to attest or prepare, an old
// commit names its lost launch, and old receipts do not match a new
// manifest. A restart on its own formed disk is no first start either.
func TestFormationLostMemberDoesNotReachServing(t *testing.T) {
	g := newFormationGroup(t, true)
	old := g.form()
	oldAtts := []FormationAttestation{}
	for _, a := range []int{fA, fB} {
		member := g.authority.Sequencer
		if a == fB {
			member = g.authority.OwnerPartner
		}
		oldAtts = append(oldAtts, FormationAttestation{Cluster: id(1), Closure: g.authority.Closure, Authority: g.hash, Member: member})
		if _, err := g.nodes[a].FormationAttest(context.Background()); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("formed member %d attested: %v", a, err)
		}
	}
	_ = g.nodes[fC].Close()
	g.start(fC, "", true) // C's disk is lost: a new lifetime on an empty directory
	g.installAll()
	g.wantNotServing(fC, "after losing its state")
	if err := g.nodes[fC].FormationCommit(context.Background(), old); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("lost member reused the old commit: %v", err)
	}
	att, err := g.nodes[fC].FormationAttest(context.Background())
	if err != nil {
		t.Fatalf("an empty disk attests locally: %v", err)
	}
	m := g.manifest(91, append(oldAtts, att))
	if _, err := g.nodes[fA].FormationPrepare(context.Background(), m); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("formed A prepared a second formation: %v", err)
	}
	mine := g.prepare([]int{fC}, m)
	forged := FormationCommit{Manifest: m, Receipts: append(old.Receipts[:2:2], mine...)}
	if err := g.nodes[fC].FormationCommit(context.Background(), forged); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("commit with the old receipts: %v", err)
	}
	g.wantNotServing(fC, "with a partial re-formation")
	dir := g.dirs[fA]
	_ = g.nodes[fA].Close()
	g.start(fA, dir, true) // a restart on A's own formed disk
	if _, err := g.nodes[fA].FormationAttest(context.Background()); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("restarted A attested: %v", err)
	}
}

// A partly initialised group reaches ServingReady nowhere: with C
// unprepared no complete receipt set exists, and a member that restarted
// after attesting cannot prepare under its new launch.
func TestFormationPartlyInitialisedGroupDoesNotReachServing(t *testing.T) {
	g := newFormationGroup(t, true)
	m := g.manifest(92, g.attestAll())
	partial := FormationCommit{Manifest: m, Receipts: g.prepare([]int{fA, fB}, m)}
	for _, i := range []int{fA, fB} {
		if err := g.nodes[i].FormationCommit(context.Background(), partial); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("member %d committed a partial group: %v", i, err)
		}
	}
	dir := g.dirs[fC]
	_ = g.nodes[fC].Close()
	g.start(fC, dir, true) // C restarts between attesting and preparing
	g.installAll()
	if _, err := g.nodes[fC].FormationPrepare(context.Background(), m); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("C prepared under a launch the manifest does not name: %v", err)
	}
	for i := range g.nodes {
		g.wantNotServing(i, "in a partly initialised group")
	}
}

// A second initialisation is refused at attestation and preparation and
// serves nothing; a repeated commit only re-checks and records nothing new.
// Since z45 the first, authenticated formation serves, so the members still
// serve by it afterwards (until z45 this asserted that nothing served); a
// second initialisation on a group that never served is
// TestFormationAuthenticatedSecondInitialisationNeverServes.
func TestFormationSecondInitialisationRefused(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.form()
	for i, n := range g.nodes {
		if _, err := n.FormationAttest(context.Background()); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("member %d attested twice: %v", i, err)
		}
		again := c.Manifest
		again.Formation = id(93)
		if _, err := n.FormationPrepare(context.Background(), again); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("member %d prepared twice: %v", i, err)
		}
		if err := n.FormationCommit(context.Background(), c); err != nil {
			t.Fatalf("member %d repeated commit check: %v", i, err)
		}
		// Since 055 a commit also records committed.json (before SERVING;
		// never evidence of formation); the repeat adds nothing.
		entries, err := os.ReadDir(filepath.Join(g.dirs[i], formationRoot, id(1).String()))
		if err != nil || len(entries) != 2 || entries[0].Name() != committedName || entries[1].Name() != preparedName {
			t.Fatalf("member %d formation records after a repeat %v: %v", i, entries, err)
		}
		g.wantServing(i, "by the first formation only, after a refused re-initialisation")
	}
}

// Without readiness gating every formation step refuses and writes nothing.
func TestFormationOffWithoutReadiness(t *testing.T) {
	g := newFormationGroup(t, false)
	n := g.nodes[fC]
	if _, err := n.FormationAttest(context.Background()); !errors.Is(err, errReadinessOff) {
		t.Fatalf("attest without gating: %v", err)
	}
	m := FormationManifest{Formation: id(94), Cluster: id(1), Closure: g.authority.Closure, Authority: g.hash}
	if _, err := n.FormationPrepare(context.Background(), m); !errors.Is(err, errReadinessOff) {
		t.Fatalf("prepare without gating: %v", err)
	}
	if err := n.FormationCommit(context.Background(), FormationCommit{Manifest: m}); !errors.Is(err, errReadinessOff) {
		t.Fatalf("commit without gating: %v", err)
	}
	for i, dir := range g.dirs {
		if _, err := os.Lstat(filepath.Join(dir, formationRoot)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("member %d has formation state without gating: %v", i, err)
		}
	}
}

// The manifest is exactly the admitted set with A's and B's launches.
func TestFormationManifestChecks(t *testing.T) {
	g := newFormationGroup(t, true)
	atts := g.attestAll()
	wrongA := append([]FormationAttestation{}, atts...)
	wrongA[fA].Member.Incarnation = id(99)
	foreign := append([]FormationAttestation{}, atts...)
	foreign[fC].Authority = record.Hash{9}
	for name, bad := range map[string][]FormationAttestation{
		"missing member": atts[:2], "extra member": append(append([]FormationAttestation{}, atts...), atts[fC]),
		"A not as installed": wrongA, "another authority": foreign,
	} {
		if _, err := NewFormationManifest(id(95), g.authority, bad); !errors.Is(err, ErrNotFormable) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := NewFormationManifest(record.UUID{}, g.authority, atts); !errors.Is(err, ErrNotFormable) {
		t.Fatal(fmt.Errorf("no formation UUID: %w", err))
	}
}

// Mutant M3 (review round 1): a node with an earlier lifetime and no
// formation root is not empty. Only the one-lifetime check refuses it.
func TestFormationEarlierLifetimeIsNotEmpty(t *testing.T) {
	g := newFormationGroup(t, true)
	dir := g.dirs[fC]
	_ = g.nodes[fC].Close()
	g.start(fC, dir, true) // ran unformed, restarted: two lifetimes
	g.installAll()
	if _, err := os.Lstat(filepath.Join(dir, formationRoot)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("formation root present: %v", err)
	}
	if _, err := g.nodes[fC].FormationAttest(context.Background()); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("a node with an earlier lifetime attested: %v", err)
	}
}

// Mutant M4 (review round 1): on an empty node, a manifest valid for the
// authority but naming another launch of this node is refused.
func TestFormationPrepareNeedsThisLifetime(t *testing.T) {
	g := newFormationGroup(t, true)
	atts := g.attestAll()
	atts[fC].Member.Incarnation = id(98)
	m := g.manifest(96, atts)
	if _, err := g.nodes[fC].FormationPrepare(context.Background(), m); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("prepared a manifest naming another lifetime: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(g.dirs[fC], formationRoot)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused prepare wrote state: %v", err)
	}
}

// Mutant M8 (review round 1): a commit with an extra receipt is refused.
func TestFormationCommitNeedsExactReceipts(t *testing.T) {
	g := newFormationGroup(t, true)
	m := g.manifest(97, g.attestAll())
	receipts := g.prepare([]int{fA, fB, fC}, m)
	extra := FormationCommit{Manifest: m, Receipts: append(receipts, receipts[0])}
	if err := g.nodes[fC].FormationCommit(context.Background(), extra); !errors.Is(err, ErrNotFormable) {
		t.Fatalf("commit with a duplicate receipt: %v", err)
	}
}
