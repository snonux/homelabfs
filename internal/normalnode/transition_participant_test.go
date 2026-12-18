package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Participant fixture (task 255): predecessor P with A = id(3)/30 and
// B = id(4)/40, W = id(2)/20 a third member; the successor S keeps the pair
// and raises the epoch.
var (
	ptA = record.Launch{Node: id(3), Incarnation: id(30)}
	ptB = record.Launch{Node: id(4), Incarnation: id(40)}
	ptW = record.Launch{Node: id(2), Incarnation: id(20)}
)

func ptAuthority(epoch uint64, a, b record.Launch) record.NormalAuthority {
	ids := []record.UUID{id(2), id(3), id(4)}
	return record.NormalAuthority{Cluster: id(1), Registry: id(10), RegistryRevision: epoch, RecoveryGeneration: id(11), Closure: id(12), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: epoch, Replicas: ids}},
		Sequencer: a, OwnerPartner: b, FenceLineage: []record.Hash{{1}}}
}

func ptHash(t *testing.T, a record.NormalAuthority) record.Hash {
	t.Helper()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func ptManifest(creator record.Launch) record.NormalRef {
	return record.NormalRef{Stream: record.OriginStream{Cluster: id(1), Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 2, Origin: creator.Node, Journal: id(50)},
		Sequence: 1, Creator: creator, Kind: record.NormalTransitionManifestKind, SHA256: sha256.Sum256(creator.Node[:])}
}

func ptPromise(attempt record.UUID, pred record.NormalAuthority, epoch uint64) record.TransitionPromise {
	excl := record.NormalRef{Stream: record.OriginStream{Cluster: id(1), Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Origin: pred.Sequencer.Node, Journal: id(51)},
		Sequence: 9, Creator: pred.Sequencer, Kind: record.NormalCloseKind, SHA256: sha256.Sum256([]byte("excl"))}
	h, _ := record.NormalAuthorityHash(pred)
	return record.TransitionPromise{Transition: attempt, PredecessorAuthority: h, RegistryRevision: epoch, Epoch: epoch, Term: 3, Exclusions: []record.NormalRef{excl}}
}

func ptInstallation(attempt record.UUID, succ, pred record.NormalAuthority) transition.Installation {
	return transition.Installation{Attempt: attempt, Authority: succ, Predecessors: []record.NormalAuthority{pred}, Promise: ptPromise(attempt, pred, 2),
		Manifests: []record.NormalRef{ptManifest(succ.Sequencer), ptManifest(succ.OwnerPartner)}, Expected: []record.Launch{succ.Sequencer, succ.OwnerPartner, ptW}}
}

// gatedServing returns a gated Replication at local with P installed and
// SERVING under P's hash, as a node that served before the transition.
func gatedServing(t *testing.T, local record.Launch, pred record.NormalAuthority) (*Replication, *ReadinessGate) {
	t.Helper()
	r, err := NewReplication(local, nil)
	if err != nil {
		t.Fatal(err)
	}
	g := NewReadinessGate()
	if err := r.AttachReadiness(g); err != nil {
		t.Fatal(err)
	}
	if err := r.Install(pred); err != nil {
		t.Fatal(err)
	}
	if err := r.ReportReadiness(ptHash(t, pred), recovery.Status{Closure: pred.Closure, Phase: recovery.Serving}); err != nil {
		t.Fatal(err)
	}
	return r, g
}

func i3(attempt, node record.UUID) transition.Key {
	return transition.Key{Attempt: attempt, Code: 99, Instance: node}
}

func v1(attempt, node record.UUID) transition.Key {
	return transition.Key{Attempt: attempt, Code: 113, Instance: node}
}

// I3 installs the successor through Replication.Install: the installed
// authority changes, the predecessor's SERVING is forgotten and the closure
// reads INSTALLING under the successor's hash. Only V1 of this launch's own
// listed manifest reports SERVING. Red first: with transition.InstallLocal
// given the bare Authorizer (main's bypass), Replication kept P installed.
func TestTransitionParticipantDrivesReadinessThroughInstall(t *testing.T) {
	ctx := context.Background()
	pred, succ := ptAuthority(1, ptA, ptB), ptAuthority(2, ptA, ptB)
	r, g := gatedServing(t, ptB, pred)
	p, err := NewTransitionParticipant(r, TransitionParticipantConfig{})
	if err != nil {
		t.Fatal(err)
	}
	attempt := id(90)
	inst := ptInstallation(attempt, succ, pred)
	a, err := p.Send(ctx, i3(attempt, ptB.Node), ptB, transition.InstallRequest{Installation: &inst})
	if err != nil {
		t.Fatal(err)
	}
	want, _ := transition.InstallationDigest(inst)
	if a.Launch != ptB || a.Digest != want {
		t.Fatalf("I3 answer %+v", a)
	}
	if _, h, ok := r.InstalledAuthority(); !ok || h != ptHash(t, succ) {
		t.Fatalf("I3 did not install the successor through Replication: %v %v", ok, h)
	}
	if s, ok := g.Status(succ.Closure); !ok || s.Phase != recovery.Installing || g.ServingReady(succ.Closure, ptHash(t, succ)) {
		t.Fatalf("after I3: %+v %v", s, ok)
	}
	if err := r.Ready(); !errors.Is(err, ErrNotServingReady) {
		t.Fatalf("Ready after I3: %v", err)
	}
	// V1 of A's manifest at B, of a manifest not listed, or before I3 of
	// another attempt: refused, nothing reported.
	other := ptManifest(ptB)
	other.Sequence = 2
	for _, bad := range []struct {
		k   transition.Key
		ref record.NormalRef
	}{{v1(attempt, ptB.Node), ptManifest(ptA)}, {v1(attempt, ptB.Node), other}, {v1(id(91), ptB.Node), ptManifest(ptB)}} {
		ref := bad.ref
		if _, err := p.Send(ctx, bad.k, ptB, transition.InstallRequest{Serve: &ref}); !errors.Is(err, ErrTransitionRequest) {
			t.Fatalf("V1 %+v: %v", bad, err)
		}
	}
	if g.ServingReady(succ.Closure, ptHash(t, succ)) {
		t.Fatal("a refused V1 opened the gate")
	}
	ref := ptManifest(ptB)
	served, err := p.Send(ctx, v1(attempt, ptB.Node), ptB, transition.InstallRequest{Serve: &ref})
	if err != nil {
		t.Fatal(err)
	}
	if served.Launch != ptB || served.Ref == nil || *served.Ref != ref || served.Digest != transition.ServeDigest(ref, ptB) {
		t.Fatalf("V1 answer %+v", served)
	}
	if !g.ServingReady(succ.Closure, ptHash(t, succ)) {
		t.Fatal("V1 did not report SERVING")
	}
	// Resends answer from the kept answer; another request under an answered
	// key is refused; Answer reads without effect.
	if again, err := p.Send(ctx, i3(attempt, ptB.Node), ptB, transition.InstallRequest{Installation: &inst}); err != nil || again != a {
		t.Fatalf("I3 resend: %+v %v", again, err)
	}
	if !g.ServingReady(succ.Closure, ptHash(t, succ)) {
		t.Fatal("an I3 resend reinstalled")
	}
	changed := inst
	changed.Manifests = changed.Manifests[:1]
	if _, err := p.Send(ctx, i3(attempt, ptB.Node), ptB, transition.InstallRequest{Installation: &changed}); !errors.Is(err, ErrTransitionRequest) {
		t.Fatalf("changed request under an answered key: %v", err)
	}
	if _, h, _ := r.InstalledAuthority(); h != ptHash(t, succ) || !g.ServingReady(succ.Closure, ptHash(t, succ)) {
		t.Fatal("a refused changed request changed the node")
	}
	if got, ok, err := p.Answer(ctx, v1(attempt, ptB.Node), ptB); err != nil || !ok || got.Digest != served.Digest {
		t.Fatalf("Answer: %+v %v %v", got, ok, err)
	}
	if _, ok, _ := p.Answer(ctx, v1(attempt, ptB.Node), ptA); ok {
		t.Fatal("answer for another launch")
	}
}

// A V1 that arrives after another authority was installed is refused by
// ReportReadiness: it never opens the gate for the newer authority.
func TestTransitionParticipantLateServeRefused(t *testing.T) {
	ctx := context.Background()
	pred, succ, newer := ptAuthority(1, ptA, ptB), ptAuthority(2, ptA, ptB), ptAuthority(3, ptA, ptB)
	r, g := gatedServing(t, ptB, pred)
	p, err := NewTransitionParticipant(r, TransitionParticipantConfig{})
	if err != nil {
		t.Fatal(err)
	}
	attempt := id(90)
	inst := ptInstallation(attempt, succ, pred)
	if _, err := p.Send(ctx, i3(attempt, ptB.Node), ptB, transition.InstallRequest{Installation: &inst}); err != nil {
		t.Fatal(err)
	}
	if err := r.Install(newer); err != nil {
		t.Fatal(err)
	}
	ref := ptManifest(ptB)
	if _, err := p.Send(ctx, v1(attempt, ptB.Node), ptB, transition.InstallRequest{Serve: &ref}); !errors.Is(err, ErrStaleAuthority) {
		t.Fatalf("late V1: %v", err)
	}
	if g.ServingReady(newer.Closure, ptHash(t, newer)) || g.ServingReady(succ.Closure, ptHash(t, succ)) {
		t.Fatal("late V1 opened the gate")
	}
	if _, ok, _ := p.Answer(ctx, v1(attempt, ptB.Node), ptB); ok {
		t.Fatal("refused V1 kept an answer")
	}
}

// Refusals with no effect: another launch is answered with this launch (the
// Installer waits), I2 and I5 are not answered here, a replaced A without a
// sequencer and verifier installs nothing, and a W member stays INSTALLING.
func TestTransitionParticipantRefusals(t *testing.T) {
	ctx := context.Background()
	pred, succ := ptAuthority(1, ptA, ptB), ptAuthority(2, ptA, ptB)
	r, g := gatedServing(t, ptB, pred)
	p, err := NewTransitionParticipant(r, TransitionParticipantConfig{})
	if err != nil {
		t.Fatal(err)
	}
	attempt := id(90)
	inst := ptInstallation(attempt, succ, pred)
	stale := record.Launch{Node: ptB.Node, Incarnation: id(41)}
	if a, err := p.Send(ctx, i3(attempt, ptB.Node), stale, transition.InstallRequest{Installation: &inst}); err != nil || a.Launch != ptB || a.Digest != (record.Hash{}) {
		t.Fatalf("other launch: %+v %v", a, err)
	}
	front := id(77)
	manifest := record.TransitionManifest{}
	for _, req := range []transition.InstallRequest{{Frontend: &front}, {Manifest: &manifest}, {}} {
		if _, err := p.Send(ctx, transition.Key{Attempt: attempt, Code: 101, Instance: ptB.Node}, ptB, req); !errors.Is(err, ErrTransitionRequest) {
			t.Fatalf("request %+v: %v", req, err)
		}
	}
	// An installation that does not digest (a promise that does not encode)
	// is refused before InstallLocal installs it.
	broken := inst
	broken.Promise = record.TransitionPromise{}
	if _, err := p.Send(ctx, i3(attempt, ptB.Node), ptB, transition.InstallRequest{Installation: &broken}); err == nil {
		t.Fatal("installation without a promise accepted")
	}
	if _, h, _ := r.InstalledAuthority(); h != ptHash(t, pred) || !g.ServingReady(pred.Closure, ptHash(t, pred)) {
		t.Fatal("a refused request changed the node")
	}

	// Replaced A: W becomes A in the successor, no predecessor names it.
	rw, gw := gatedServing(t, ptW, pred)
	pw, err := NewTransitionParticipant(rw, TransitionParticipantConfig{})
	if err != nil {
		t.Fatal(err)
	}
	replaced := ptAuthority(2, ptW, ptB)
	ri := transition.Installation{Attempt: attempt, Authority: replaced, Predecessors: []record.NormalAuthority{pred}, Promise: ptPromise(attempt, pred, 2),
		Manifests: []record.NormalRef{ptManifest(ptW), ptManifest(ptB)}, Expected: []record.Launch{ptW, ptB, ptA}}
	if _, err := pw.Send(ctx, i3(attempt, ptW.Node), ptW, transition.InstallRequest{Installation: &ri}); !errors.Is(err, transition.ErrInstallLocal) {
		t.Fatalf("replaced A without seeder: %v", err)
	}
	if _, h, _ := rw.InstalledAuthority(); h != ptHash(t, pred) || !gw.ServingReady(pred.Closure, ptHash(t, pred)) {
		t.Fatal("a refused replaced-A installation installed something")
	}
	// The same node as a W member: installs, expects A's peers, stays
	// INSTALLING (no V1 goes to W).
	if _, err := pw.Send(ctx, i3(attempt, ptW.Node), ptW, transition.InstallRequest{Installation: &inst}); err != nil {
		t.Fatal(err)
	}
	if s, _ := gw.Status(succ.Closure); s.Phase != recovery.Installing || gw.ServingReady(succ.Closure, ptHash(t, succ)) {
		t.Fatalf("W after I3: %+v", s)
	}
}

// Replaced A with the roles supplied: the sequencer is seeded with the
// recovery's coverage after the successor is installed through Replication.
func TestTransitionParticipantSeedsReplacedA(t *testing.T) {
	pred := ptAuthority(1, ptA, ptB)
	rw, _ := gatedServing(t, ptW, pred)
	seed := &seedRecorder{}
	pw, err := NewTransitionParticipant(rw, TransitionParticipantConfig{Sequencer: seed, Verifier: seed})
	if err != nil {
		t.Fatal(err)
	}
	replaced := ptAuthority(2, ptW, ptB)
	ri := transition.Installation{Attempt: id(90), Authority: replaced, Predecessors: []record.NormalAuthority{pred}, Promise: ptPromise(id(90), pred, 2),
		Manifests: []record.NormalRef{ptManifest(ptW), ptManifest(ptB)}, Expected: []record.Launch{ptW, ptB, ptA}}
	if _, err := pw.Send(context.Background(), i3(id(90), ptW.Node), ptW, transition.InstallRequest{Installation: &ri}); err != nil {
		t.Fatal(err)
	}
	if _, h, _ := rw.InstalledAuthority(); h != ptHash(t, replaced) || seed.seeded != 1 {
		t.Fatalf("replaced A: installed %v, seeded %d", h, seed.seeded)
	}
}

type seedRecorder struct{ seeded int }

func (s *seedRecorder) SeedReplacedA([]record.NormalAuthority, []record.SourceCoverage) error {
	s.seeded++
	return nil
}

func (s *seedRecorder) Trust(record.SelectedRef) error { return nil }

// Off by default: without readiness gating no participant is built, by
// Replication or by Node; a gated node builds one once.
func TestTransitionParticipantNeedsReadiness(t *testing.T) {
	r, err := NewReplication(ptB, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewTransitionParticipant(r, TransitionParticipantConfig{}); !errors.Is(err, errReadinessOff) {
		t.Fatalf("ungated replication: %v", err)
	}
	cfg, _ := setup(t)
	off, err := enabledStart(t, writeAuthority(t, cfg, id(1), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := off.TransitionParticipant(TransitionParticipantConfig{}); !errors.Is(err, errReadinessOff) || off.participant != nil {
		t.Fatalf("node without gating: %v", err)
	}
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600), Readiness: &ReadinessOptions{}}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	if p, err := n.TransitionParticipant(TransitionParticipantConfig{}); err != nil || p == nil || n.participant != p {
		t.Fatalf("gated node: %v", err)
	}
	if _, err := n.TransitionParticipant(TransitionParticipantConfig{}); err == nil {
		t.Fatal("second participant built")
	}
}

// Default-path proof (task 255; model TestW1KeysAbsentChangeNothing): with
// the participant absent (never asked for, the only way any daemon path
// runs) Start leaves the same state, files and goroutines as
// TestW1DefaultPathUnchanged measured on main; building one on a gated node
// adds no goroutine and no file and changes neither the installed authority
// nor the gate.
func TestTransitionParticipantAbsentChangesNothing(t *testing.T) {
	cases := []struct {
		name      string
		configure func(*testing.T, *Config)
		gated     bool
	}{
		{"replication off", func(*testing.T, *Config) {}, false},
		{"R11 wiring, W1 options nil", func(t *testing.T, c *Config) {
			c.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, *c, id(1), 0o600)}
		}, false},
		{"readiness gating", func(t *testing.T, c *Config) {
			c.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, *c, id(1), 0o600), Readiness: &ReadinessOptions{}}
		}, true},
	}
	for _, c := range cases {
		cfg, _ := setup(t)
		c.configure(t, &cfg)
		before := settledGoroutines()
		n, err := Start(context.Background(), cfg)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		during := settledGoroutines()
		files := controlListing(t, cfg.ControlDir, n.lifetime.Identity().Incarnation.String())
		if n.participant != nil {
			t.Fatalf("%s: participant built at start", c.name)
		}
		if !c.gated {
			if !slices.Equal(files, listing) || during-before != 1 {
				t.Fatalf("%s: files %q, goroutines %d -> %d", c.name, files, before, during)
			}
			if _, err := n.TransitionParticipant(TransitionParticipantConfig{}); !errors.Is(err, errReadinessOff) {
				t.Fatalf("%s: %v", c.name, err)
			}
		} else {
			_, h, _ := n.Replication().InstalledAuthority()
			statuses := n.Readiness().Statuses()
			if _, err := n.TransitionParticipant(TransitionParticipantConfig{}); err != nil {
				t.Fatal(err)
			}
			_, h2, _ := n.Replication().InstalledAuthority()
			if settledGoroutines() != during || !slices.Equal(controlListing(t, cfg.ControlDir, n.lifetime.Identity().Incarnation.String()), files) ||
				h2 != h || !slices.Equal(n.Readiness().Statuses(), statuses) {
				t.Fatalf("%s: building the participant changed the node", c.name)
			}
		}
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
		if after := settledGoroutines(); after != before {
			t.Fatalf("%s: goroutines %d -> %d -> %d", c.name, before, during, after)
		}
		t.Logf("%s: goroutines %d -> %d, files %q", c.name, before, during, files)
	}
}

// ABA (review round 1, BLOCKING 1): X's I3 installs S, then T and S again
// are installed outside the participant. X's V1 must not reopen the gate:
// it is bound to the install X's I3 made, not to S's hash.
func TestTransitionParticipantABAExternalReinstall(t *testing.T) {
	ctx := context.Background()
	pred, succ, other := ptAuthority(1, ptA, ptB), ptAuthority(2, ptA, ptB), ptAuthority(3, ptA, ptB)
	r, g := gatedServing(t, ptB, pred)
	p, err := NewTransitionParticipant(r, TransitionParticipantConfig{})
	if err != nil {
		t.Fatal(err)
	}
	x := id(90)
	inst := ptInstallation(x, succ, pred)
	if _, err := p.Send(ctx, i3(x, ptB.Node), ptB, transition.InstallRequest{Installation: &inst}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []record.NormalAuthority{other, succ} {
		if err := r.Install(a); err != nil {
			t.Fatal(err)
		}
	}
	ref := ptManifest(ptB)
	if _, err := p.Send(ctx, v1(x, ptB.Node), ptB, transition.InstallRequest{Serve: &ref}); !errors.Is(err, ErrStaleAuthority) || g.ServingReady(succ.Closure, ptHash(t, succ)) {
		t.Fatalf("ABA: stale V1 after a re-install of the same hash: %v", err)
	}
}

// ABA through the participant: I3 of X installs S, of Y installs T, of Z
// installs S again. Only Z's V1 may open the gate; X's is refused.
func TestTransitionParticipantABAThroughParticipant(t *testing.T) {
	ctx := context.Background()
	pred, succ, other := ptAuthority(1, ptA, ptB), ptAuthority(2, ptA, ptB), ptAuthority(3, ptA, ptB)
	r, g := gatedServing(t, ptB, pred)
	p, err := NewTransitionParticipant(r, TransitionParticipantConfig{})
	if err != nil {
		t.Fatal(err)
	}
	x, y, z := id(90), id(91), id(92)
	for _, inst := range []transition.Installation{ptInstallation(x, succ, pred), ptInstallation(y, other, pred), ptInstallation(z, succ, pred)} {
		if _, err := p.Send(ctx, i3(inst.Attempt, ptB.Node), ptB, transition.InstallRequest{Installation: &inst}); err != nil {
			t.Fatal(err)
		}
	}
	ref := ptManifest(ptB)
	if _, err := p.Send(ctx, v1(x, ptB.Node), ptB, transition.InstallRequest{Serve: &ref}); err == nil || g.ServingReady(succ.Closure, ptHash(t, succ)) {
		t.Fatalf("ABA: X's stale V1 opened the gate for Z's installation: %v", err)
	}
	if _, err := p.Send(ctx, v1(z, ptB.Node), ptB, transition.InstallRequest{Serve: &ref}); err != nil || !g.ServingReady(succ.Closure, ptHash(t, succ)) {
		t.Fatalf("Z's V1: %v", err)
	}
}

// An installation sent under another attempt's key (review round 1,
// BLOCKING 2, mutant M8) is refused and leaves Replication untouched.
func TestTransitionParticipantAttemptMismatchNoEffect(t *testing.T) {
	ctx := context.Background()
	pred, succ := ptAuthority(1, ptA, ptB), ptAuthority(2, ptA, ptB)
	r, g := gatedServing(t, ptB, pred)
	p, err := NewTransitionParticipant(r, TransitionParticipantConfig{})
	if err != nil {
		t.Fatal(err)
	}
	inst := ptInstallation(id(90), succ, pred)
	if _, err := p.Send(ctx, i3(id(91), ptB.Node), ptB, transition.InstallRequest{Installation: &inst}); !errors.Is(err, ErrTransitionRequest) {
		t.Fatalf("installation under another attempt's key: %v", err)
	}
	if _, h, _ := r.InstalledAuthority(); h != ptHash(t, pred) || !g.ServingReady(pred.Closure, ptHash(t, pred)) {
		t.Fatal("a refused installation changed the node")
	}
	if _, ok, _ := p.Answer(ctx, i3(id(91), ptB.Node), ptB); ok {
		t.Fatal("a refused installation kept an answer")
	}
}
