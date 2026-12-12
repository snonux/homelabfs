package sequencer_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/authz"
	"git.buetow.org/homelabfs/internal/replication/verify"
)

// Review round 1: transition.InstallLocal re-run in-process at a replaced A
// against a real Machine (for example after a lost answer, before it was
// persisted) completes with the same digest instead of failing STALE.
func TestInstallLocalRetryAtReplacedAWithRealMachine(t *testing.T) {
	f := newFixture(t)
	pred := predecessorOf(f.authority, record.Launch{Node: uid(22), Incarnation: uid(23)})
	az, err := authz.New(launchA)
	if err != nil {
		t.Fatal(err)
	}
	ver, err := verify.New(verify.Config{Authority: f.authority, Frames: f.frames, Delegate: allow{}})
	if err != nil {
		t.Fatal(err)
	}
	inst := transition.Installation{Attempt: uid(70), Authority: f.authority, Predecessors: []record.NormalAuthority{pred},
		Promise:  record.TransitionPromise{Transition: uid(70), PredecessorAuthority: record.Hash{1}, RegistryRevision: 1, Epoch: 2, Term: 2, Exclusions: []record.NormalRef{originCoverage(f, launchO2, 4).Last}},
		Expected: []record.Launch{launchA, launchB, launchO1, launchO2},
		Sources:  []record.SourceCoverage{originCoverage(f, launchO2, 4)}}
	roles := transition.Roles{Local: launchA, Authz: az, Sequencer: f.machine, Verifier: ver}
	first, err := transition.InstallLocal(roles, inst)
	if err != nil {
		t.Fatal(err)
	}
	again, err := transition.InstallLocal(roles, inst)
	if err != nil || again != first {
		t.Fatalf("retry at a replaced A: %v", err)
	}
}
