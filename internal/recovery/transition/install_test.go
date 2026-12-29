package transition

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/authz"
)

// manifestFrames returns the kind-18 frames the pair holds.
func (n *nodes) manifestFrames() map[record.UUID][][]byte {
	out := map[record.UUID][][]byte{}
	for node, refs := range n.held {
		for _, ref := range refs {
			if ref.Kind == record.NormalTransitionManifestKind {
				out[node] = append(out[node], n.frames[ref])
			}
		}
	}
	return out
}

func (n *nodes) count(node record.UUID, kind uint16) int {
	c := 0
	for _, ref := range n.held[node] {
		if ref.Kind == kind {
			c++
		}
	}
	return c
}

// checkInstalled asserts one recovery and one manifest per member, and that
// the two manifests pass the kind-18 graph rules against the successor.
func checkInstalled(t *testing.T, n *nodes) {
	t.Helper()
	for _, node := range []record.UUID{nodeA, nodeB} {
		if n.count(node, record.NormalRecoveryKind) != 1 || n.count(node, record.NormalTransitionManifestKind) != 1 {
			t.Fatalf("node %v holds %d recoveries, %d manifests", node, n.count(node, record.NormalRecoveryKind), n.count(node, record.NormalTransitionManifestKind))
		}
	}
	m := n.manifestFrames()
	g := record.ManifestGraph{A: m[nodeA][0], B: m[nodeB][0], Successor: n.succ.Authority, Predecessors: n.succ.Predecessors, Frames: n.frames}
	if err := record.VerifyTransitionManifest(g); err != nil {
		t.Fatalf("installed manifest: %v", err)
	}
	r, err := record.DecodeNormal(m[nodeA][0])
	if err != nil {
		t.Fatal(err)
	}
	mf := r.Payload.(record.TransitionManifest)
	if mf.Frontend != FrontendFor(testAttempt) || mf.ReservationRevision != 41 || mf.Sequencer != launchA || mf.Partner != launchB {
		t.Fatalf("manifest %+v", mf)
	}
	if n.activated == nil || n.activated.Owner != launchA {
		t.Fatal("activation does not name the successor A")
	}
}

func TestRC12RunsToServingWithVerifiedManifest(t *testing.T) {
	w := newRC12World(t)
	c := w.begin()
	s, err := c.Run(context.Background())
	if err != nil || c.Result() != Finished || s.State != "SERVING" {
		t.Fatalf("%v %v %+v", err, c.Result(), s)
	}
	checkInstalled(t, w.nodes)
}

// TestRC12CrashAtEveryFailpoint crashes the controller at each of the 104
// controller failpoints with the real Materialize and Install and resumes:
// no completed side effect repeats, each member holds exactly one recovery
// and one manifest, and the manifest verifies.
func TestRC12CrashAtEveryFailpoint(t *testing.T) {
	for _, p := range ControllerPoints() {
		t.Run(p, func(t *testing.T) {
			w := newRC12World(t)
			w.fail = p
			c := w.begin()
			if _, err := c.Run(context.Background()); !errors.Is(err, errCrash) {
				t.Fatalf("failpoint not reached: %v", err)
			}
			c = w.crash()
			s, err := c.Run(context.Background())
			if err != nil || c.Result() != Finished || s.State != "SERVING" {
				t.Fatalf("resume: %v %v %+v", err, c.Result(), s)
			}
			for k, n := range w.nodes.sends {
				if n > 2 {
					t.Fatalf("key %+v sent %d times", k, n)
				}
			}
			checkInstalled(t, w.nodes)
		})
	}
}

// A participant that persisted and crashed before its acknowledgement
// (<ID>.participant-after-persist) answers the resent request from persisted
// state: no second frame, no second installation.
func TestRC12ParticipantCrashAfterPersist(t *testing.T) {
	for _, k := range []Key{
		{Attempt: testAttempt, Code: codeM2, Instance: nodeA},
		{Attempt: testAttempt, Code: codeM3, Instance: nodeB},
		{Attempt: testAttempt, Code: codeI2, Instance: nodeB},
		{Attempt: testAttempt, Code: codeI3, Instance: nodeW},
		{Attempt: testAttempt, Code: codeI4},
		{Attempt: testAttempt, Code: codeV1, Instance: nodeA},
	} {
		w := newRC12World(t)
		w.nodes.crashOnce[k] = true
		c := w.begin()
		if _, err := stepUntilHold(c); !errors.Is(err, errCrash) {
			t.Fatalf("code %d: participant crash not reached: %v", k.Code, err)
		}
		c = w.crash()
		if s, err := c.Run(context.Background()); err != nil || c.Result() != Finished {
			t.Fatalf("code %d resume: %v %+v", k.Code, err, s)
		}
		checkInstalled(t, w.nodes)
	}
}

func TestI1RefusesEpochNotAbovePredecessor(t *testing.T) {
	w := newRC12World(t)
	// Successor == predecessor == promise epoch (7), so only the "exceeds
	// the predecessor" rule can refuse it (review round 1).
	w.nodes.succ.Authority.Volumes[0].Epoch = 7
	w.nodes.succ.Promise.Epoch = 7
	c := w.begin()
	s, err := c.Run(context.Background())
	if err != nil || s.Transition.Hold != "NEEDS_OPERATOR" || s.Transition.Step != "I1" || w.nodes.count(nodeA, record.NormalTransitionManifestKind) != 0 {
		t.Fatalf("%v %+v", err, s)
	}
}

func TestI1RefusesSuccessorNotNamingPair(t *testing.T) {
	w := newRC12World(t)
	w.nodes.succ.Authority.OwnerPartner = launchW
	c := w.begin()
	s, err := c.Run(context.Background())
	if err != nil || s.Transition.Hold != "NEEDS_OPERATOR" || s.Transition.Step != "I1" {
		t.Fatalf("%v %+v", err, s)
	}
}

// A successor without a fence of its predecessor would let recovery take a node that came back for fenced.
func TestI1RefusesASuccessorThatLostAFence(t *testing.T) {
	w := newRC12World(t)
	w.nodes.succ.Authority.FenceLineage = []record.Hash{{9}}
	s, err := w.begin().Run(context.Background())
	if err != nil || s.Transition.Hold != "NEEDS_OPERATOR" || s.Transition.Step != "I1" {
		t.Fatalf("%v %+v", err, s)
	}
}

func TestI5RefusesStaleFrontendGeneration(t *testing.T) {
	w := newRC12World(t)
	w.nodes.succ.OldFrontends = append(w.nodes.succ.OldFrontends, FrontendFor(testAttempt))
	c := w.begin()
	s, err := c.Run(context.Background())
	if err != nil || s.Transition.Hold != "QUARANTINED" || s.Transition.Step != "I5" || w.nodes.activated == nil {
		t.Fatalf("%v %+v", err, s)
	}
}

func TestM2AppliedMaximaBlocksTheController(t *testing.T) {
	w := newRC12World(t)
	w.nodes.appliedOK = true
	c := w.begin()
	s, err := stepUntilHold(c)
	if err != nil || s.Transition.Hold != "WAITING" || s.Transition.Step != "M2" || s.WaitReason != "receipt:M2" {
		t.Fatalf("%v %+v", err, s)
	}
}

// stepUntilHold steps until the controller holds or ends; Run would wait on
// the simulated clock for a WAITING hold.
func stepUntilHold(c *Controller) (Status, error) {
	for range 1000 {
		s, err := c.Step(context.Background())
		if err != nil || s.Transition == nil || s.Transition.Hold != "" || c.Result() != Active {
			return s, err
		}
	}
	return c.Status(), errors.New("no hold reached")
}

type seeder struct {
	preds   []record.NormalAuthority
	sources []record.SourceCoverage
	calls   int
}

func (s *seeder) SeedReplacedA(p []record.NormalAuthority, c []record.SourceCoverage) error {
	s.preds, s.sources, s.calls = p, c, s.calls+1
	return nil
}

type truster struct{ cuts []record.SelectedRef }

func (t *truster) Trust(c record.SelectedRef) error { t.cuts = append(t.cuts, c); return nil }

func rc12Installation(t *testing.T) Installation {
	n := newNodes(t)
	return Installation{Attempt: testAttempt, Authority: n.succ.Authority, Predecessors: n.succ.Predecessors, Promise: n.succ.Promise,
		Expected: append([]record.Launch{launchA, launchB}, n.succ.Expected...), Sources: n.graph.Recovery.Sources}
}

// I3 at the replaced A: authz installs the successor, the sequencer is
// seeded with the recovery coverage and no predecessor cut is trusted.
func TestInstallLocalReseedsReplacedA(t *testing.T) {
	inst := rc12Installation(t)
	az, err := authz.New(launchA)
	if err != nil {
		t.Fatal(err)
	}
	seq, ver := &seeder{}, &truster{}
	d, err := InstallLocal(Roles{Local: launchA, Authz: az, Sequencer: seq, Verifier: ver}, inst)
	want, _ := InstallationDigest(inst)
	if err != nil || d != want {
		t.Fatal(err)
	}
	if seq.calls != 1 || len(seq.preds) != 1 || len(seq.sources) != 1 || len(ver.cuts) != 0 {
		t.Fatalf("seed %+v trust %+v", seq, ver.cuts)
	}
	if got, ok := az.Expected(nodeW); !ok || got != launchW {
		t.Fatalf("W not expected: %v %v", got, ok)
	}
	// A trusted cut of a predecessor authority is refused.
	ph, _ := record.NormalAuthorityHash(inst.Predecessors[0])
	inst.Trusted = &record.SelectedRef{Slot: record.OrderedSlot{Authority: ph, Sequencer: launchOld, Serial: 3}}
	if _, err := InstallLocal(Roles{Local: launchA, Authz: az, Sequencer: &seeder{}, Verifier: ver}, inst); !errors.Is(err, ErrInstallLocal) || len(ver.cuts) != 0 {
		t.Fatalf("predecessor cut trusted: %v", err)
	}
	// A continuous A (its launch was the predecessor's sequencer) is not
	// re-seeded here.
	inst = rc12Installation(t)
	inst.Predecessors[0].Sequencer, inst.Predecessors[0].OwnerPartner = launchA, launchOld
	seq = &seeder{}
	if _, err := InstallLocal(Roles{Local: launchA, Authz: mustAuthz(t, launchA), Sequencer: seq, Verifier: ver}, inst); err != nil || seq.calls != 0 {
		t.Fatalf("continuous A re-seeded: %v %d", err, seq.calls)
	}
}

func mustAuthz(t *testing.T, l record.Launch) *authz.Authorizer {
	az, err := authz.New(l)
	if err != nil {
		t.Fatal(err)
	}
	return az
}

// I3 at W calls authz.ExpectIncarnation for the old A node's new launch; a
// node back as a new incarnation (for example a shorter disk with a new
// UUID) is not the launch the installation names and installs nothing.
func TestInstallLocalExpectsIncarnationsAndRefusesNewLaunch(t *testing.T) {
	inst := rc12Installation(t)
	az := mustAuthz(t, launchW)
	if _, err := InstallLocal(Roles{Local: launchW, Authz: az}, inst); err != nil {
		t.Fatal(err)
	}
	if got, ok := az.Expected(nodeOldA); !ok || got.Incarnation != fill[record.UUID](0x46) {
		t.Fatalf("old A node expectation %v %v", got, ok)
	}
	reborn := record.Launch{Node: nodeW, Incarnation: fill[record.UUID](0xac)}
	fresh := mustAuthz(t, reborn)
	if _, err := InstallLocal(Roles{Local: reborn, Authz: fresh}, inst); !errors.Is(err, ErrInstallLocal) {
		t.Fatalf("new launch installed: %v", err)
	}
	if _, ok := fresh.Expected(nodeA); ok {
		t.Fatal("refused installation installed an authority")
	}
	// The replaced A without its sequencer or verifier refuses.
	if _, err := InstallLocal(Roles{Local: launchA, Authz: mustAuthz(t, launchA)}, inst); !errors.Is(err, ErrInstallLocal) {
		t.Fatalf("replaced A installed without re-seed: %v", err)
	}
}

// Review round 1: an activation read naming an owner other than M1's A never
// completes I4 (Install.Verify's owner check).
func TestI4RefusesActivationOfAnotherOwner(t *testing.T) {
	w := newRC12World(t)
	w.nodes.activated = &EtcdRead{Key: []byte("/hfs/activations/x"), Revision: 7, Value: record.Hash{7}, Owner: launchB}
	c := w.begin()
	s, err := stepUntilHold(c)
	if err != nil || s.Transition.Hold != "WAITING" || s.Transition.Step != "I4" || s.WaitReason != "evidence:I4" {
		t.Fatalf("%v %+v", err, s)
	}
}

// Review round 1: InstallationDigest refuses an installation it cannot
// encode instead of binding a silent zero hash.
func TestInstallationDigestRefusesUnencodable(t *testing.T) {
	inst := rc12Installation(t)
	if _, err := InstallationDigest(inst); err != nil {
		t.Fatal(err)
	}
	inst.Authority = record.NormalAuthority{}
	if _, err := InstallationDigest(inst); err == nil {
		t.Fatal("digest of an unencodable authority")
	}
	inst = rc12Installation(t)
	inst.Promise.Exclusions = nil
	if _, err := InstallationDigest(inst); err == nil {
		t.Fatal("digest of an unencodable promise")
	}
}
