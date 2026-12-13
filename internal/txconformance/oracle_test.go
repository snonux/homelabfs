package txconformance_test

import (
	"context"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// oracleFixture returns a fresh fake, its oracle and a committed rename reply.
func oracleFixture(t *testing.T) (*txconformance.Fake, *txconformance.Oracle, fsapi.OriginalRequest, fsapi.TransactionOutcome) {
	t.Helper()
	fake, oracle, original, request := oracleFixtureUncommitted(t)
	out := <-waitOutcome(fake.Execute(request))
	if out.State != fsapi.Committed {
		t.Fatalf("setup rename: %+v", out)
	}
	return fake, oracle, original, out
}

// oracleFixtureUncommitted returns a fresh fake with a registered session, its
// oracle and an unsent rename of VolumeOne d/f to VolumeTwo t/f.
func oracleFixtureUncommitted(t *testing.T) (*txconformance.Fake, *txconformance.Oracle, fsapi.OriginalRequest, fsapi.ExecuteRequest) {
	t.Helper()
	fx := txconformance.DefaultFixture()
	fake, err := txconformance.NewFake(fx, 0)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := fake.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	oracle, err := txconformance.NewOracle(fx, initial)
	if err != nil {
		t.Fatal(err)
	}
	session, _ := fsapi.NewSessionRequest(fsapi.SessionID{Principal: fsapi.Principal{Realm: txconformance.Realm, Subject: "u"}, Anchor: txconformance.AnchorVolume, Nonce: txconformance.SessionNonce}, txconformance.User)
	fake.RegisterSession(session)
	spec := fsapi.TransactionSpec{
		Version: fsapi.TransactionVersion, ID: fsapi.TransactionID{Session: session.Session(), Number: 1}, Operation: fsapi.Rename,
		Source:      fsapi.Endpoint{Volume: txconformance.VolumeOne, View: rwView(fx, txconformance.VolumeOne), Components: []string{"d", "f"}},
		Destination: fsapi.Endpoint{Volume: txconformance.VolumeTwo, View: rwView(fx, txconformance.VolumeTwo), Components: []string{"t", "f"}},
		Replacement: fsapi.NoReplace,
	}
	original, _ := fsapi.NewOriginalRequest(spec)
	request, _ := fsapi.NewExecuteRequest(original, txconformance.User)
	return fake, oracle, original, request
}

func rwView(fx txconformance.Fixture, volume fsapi.UUID) fsapi.UUID {
	spec, _ := fx.Volume(volume)
	return spec.RWView
}

func waitOutcome(c *fsapi.Completion[fsapi.TransactionOutcome]) <-chan fsapi.TransactionOutcome {
	ch := make(chan fsapi.TransactionOutcome, 1)
	out, _ := c.Wait(context.Background())
	ch <- out
	return ch
}

func requireError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v, want error containing %q", err, want)
	}
}

func TestOracleAcceptsCommitOnce(t *testing.T) {
	fake, oracle, original, out := oracleFixture(t)
	for range 2 {
		if err := oracle.Observe(original, out); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, _ := fake.Snapshot()
	if err := oracle.Check(snapshot); err != nil {
		t.Fatal(err)
	}
}

func TestOracleRejectsChangedTerminalOutcome(t *testing.T) {
	_, oracle, original, out := oracleFixture(t)
	if err := oracle.Observe(original, out); err != nil {
		t.Fatal(err)
	}
	rejected := fsapi.TransactionOutcome{ID: out.ID, Claimed: true, RequestDigest: out.RequestDigest, State: fsapi.Rejected, Code: fsapi.MissingObject}
	requireError(t, oracle.Observe(original, rejected), "terminal outcome changed")
	pending := fsapi.TransactionOutcome{ID: out.ID, Claimed: true, RequestDigest: out.RequestDigest, State: fsapi.Pending, Stage: fsapi.Preparing}
	requireError(t, oracle.Observe(original, pending), "PENDING after terminal")
}

func TestOracleRejectsSecondDigestAndMisplacedConflict(t *testing.T) {
	_, oracle, original, out := oracleFixture(t)
	if err := oracle.Observe(original, out); err != nil {
		t.Fatal(err)
	}
	other := out
	other.RequestDigest = fsapi.Digest{7}
	requireError(t, oracle.Observe(original, other), "two protected digests")
	conflict := fsapi.TransactionOutcome{ID: out.ID, Claimed: true, RequestDigest: out.RequestDigest, State: fsapi.Rejected, Code: fsapi.IDConflict}
	requireError(t, oracle.Observe(original, conflict), "ID_CONFLICT")
}

func TestOracleRejectsWrongReceiptObject(t *testing.T) {
	_, oracle, original, out := oracleFixture(t)
	wrong := out
	result := *out.Result
	result.Object.Allocation[1] ^= 0xff
	wrong.Result = &result
	requireError(t, oracle.Observe(original, wrong), "oracle expects")
}

func TestOracleRejectsPartialLeakedAndRegressedSnapshots(t *testing.T) {
	fake, oracle, original, out := oracleFixture(t)
	if err := oracle.Observe(original, out); err != nil {
		t.Fatal(err)
	}
	good, _ := fake.Snapshot()
	partial := cloneSnapshot(good)
	delete(partial.Entries, txconformance.Path(txconformance.VolumeTwo, "t/f"))
	requireError(t, oracle.Check(partial), "t/f")
	extra := cloneSnapshot(good)
	extra.Entries[txconformance.Path(txconformance.VolumeOne, "d/f")] = out.Result.Object
	requireError(t, oracle.Check(extra), "unexpected entry")
	leaked := cloneSnapshot(good)
	leaked.Objects[fsapi.ObjectID{Home: txconformance.VolumeOne, Allocation: fsapi.UUID{9}}] = txconformance.ObjectState{Kind: fsapi.Regular}
	requireError(t, oracle.Check(leaked), "leak")
	if err := oracle.Check(good); err != nil {
		t.Fatal(err)
	}
	regressed := cloneSnapshot(good)
	regressed.Generation--
	requireError(t, oracle.Check(regressed), "generation went back")
}

func TestOracleRejectsMismatchedSeed(t *testing.T) {
	fx := txconformance.DefaultFixture()
	fake, _ := txconformance.NewFake(fx, 0)
	initial, _ := fake.Snapshot()
	fx.Volumes[1].Nodes[1].Data = "changed"
	if _, err := txconformance.NewOracle(fx, initial); err == nil {
		t.Fatal("oracle adopted a snapshot that differs from its fixture")
	}
}

func cloneSnapshot(s txconformance.State) txconformance.State {
	c := txconformance.State{Entries: map[txconformance.VolumePath]fsapi.ObjectID{}, Objects: map[fsapi.ObjectID]txconformance.ObjectState{}, Generation: s.Generation}
	for k, v := range s.Entries {
		c.Entries[k] = v
	}
	for k, v := range s.Objects {
		c.Objects[k] = v
	}
	return c
}

// TestOracleAppliesTheWinningOriginal submits A before B for one ID, but B
// reaches the anchor first and wins. The oracle must apply B's destination.
func TestOracleAppliesTheWinningOriginal(t *testing.T) {
	fake, oracle, a, _ := oracleFixtureUncommitted(t)
	spec := a.Spec()
	spec.Destination.Components = []string{"t", "b"}
	b, _ := fsapi.NewOriginalRequest(spec)
	oracle.Submitted(a)
	oracle.Submitted(b)
	requestB, _ := fsapi.NewExecuteRequest(b, txconformance.User)
	requestA, _ := fsapi.NewExecuteRequest(a, txconformance.User)
	outB := <-waitOutcome(fake.Execute(requestB))
	outA := <-waitOutcome(fake.Execute(requestA))
	if outB.State != fsapi.Committed || outA.Code != fsapi.IDConflict {
		t.Fatalf("setup: B %+v, A %+v", outB, outA)
	}
	if err := oracle.Observe(a, outA); err != nil {
		t.Fatal(err)
	}
	if err := oracle.Observe(b, outB); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := fake.Snapshot()
	if err := oracle.Check(snapshot); err != nil {
		t.Fatalf("oracle applied the losing original: %v", err)
	}
}

func TestOracleRejectsWrongReplacedID(t *testing.T) {
	_, oracle, original, out := oracleFixture(t)
	wrong := out
	result := *out.Result
	replaced := fsapi.ObjectID{Home: txconformance.VolumeTwo, Allocation: fsapi.UUID{9}}
	result.Replaced = &replaced
	wrong.Result = &result
	requireError(t, oracle.Observe(original, wrong), "replacement mismatch")
}

func TestOracleRejectsChangedDecisionOrVisibility(t *testing.T) {
	for name, mutate := range map[string]func(*fsapi.CommittedResult){
		"decision":   func(r *fsapi.CommittedResult) { r.Decision.Digest[0] ^= 0xff },
		"visibility": func(r *fsapi.CommittedResult) { r.Visibility.Generation++ },
	} {
		_, oracle, original, out := oracleFixture(t)
		if err := oracle.Observe(original, out); err != nil {
			t.Fatal(err)
		}
		retry := out
		result := *out.Result
		mutate(&result)
		retry.Result = &result
		if err := oracle.Observe(original, retry); err == nil || !strings.Contains(err.Error(), "terminal outcome changed") {
			t.Errorf("%s change on retry: got %v", name, err)
		}
	}
}

func TestOracleRejectsUnknownIDForProtectedClaim(t *testing.T) {
	_, oracle, original, out := oracleFixture(t)
	if err := oracle.Observe(original, out); err != nil {
		t.Fatal(err)
	}
	unknown := fsapi.TransactionOutcome{ID: out.ID, State: fsapi.Rejected, Code: fsapi.UnknownID}
	requireError(t, oracle.Observe(original, unknown), "UNKNOWN_ID for a protected claim")
}
