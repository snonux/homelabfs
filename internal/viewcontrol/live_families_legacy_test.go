package viewcontrol

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Task vv4 step S2 (docs/design/vv4-family-retirement.md, 3.0): an
// enrollment without Bounds.LiveFamilies is legacy mode and must stay
// byte-identical to what main wrote before S2. The digests below were
// computed on origin/main 3be6b8d, before any S2 code change, and are
// hard-coded: a change to Bounds, Enrollment, family, leaseState or ledger
// that alters a legacy encoding fails here.

// bootstrapEnrollment is a real operator-signed legacy enrollment (no
// LiveFamilies): the zq3 bootstrap fixture's enrollment.json as committed
// before task tx4 (vv4 S6) regenerated that fixture in live mode, copied
// byte for byte so the digests below keep their origin on main 3be6b8d.
const bootstrapEnrollment = "testdata/legacy-bootstrap-enrollment.json"

const (
	// legacyEnrollmentHash is hash(json.Marshal(Enrollment)), the bytes the
	// operator, host and guest sign and the ledger is bound to.
	legacyEnrollmentHash = "c95417b36099cf6d71fb399c8eba4da0f6384d5e55add91fd47ef9c87532cd69"
	// legacyProfileHash is the profile digest New derives (profileDigest).
	legacyProfileHash = "72e10d17ceaaf6fefcbb9cb62f94203e00ec8e828e04b9bc8dc0eb8cd343d5b2"
	// legacyLedgerHash is hash(encodeLedger) of legacyLedger, the protected
	// value save writes. Task c45 changed it on purpose (it was
	// 5895b3c6d43067cdf8d2053fd8145feb5edea563187a774b4a2af95afac56df8 with
	// json.Marshal): the value names the cuts in Cuts instead of holding
	// Sources (cut_store.go) and Schema is 4; every other field keeps its
	// bytes.
	legacyLedgerHash = "c58c88b8f753802e4cd7b6f50fee25885017628a4ba7deafd9e0ab04c456f9e5"
)

// legacyFixtureEnrollment decodes the pre-tx4 bootstrap fixture's signed
// enrollment and returns it with its raw bytes as stored in the fixture.
func legacyFixtureEnrollment(t *testing.T) (Enrollment, json.RawMessage) {
	t.Helper()
	raw, err := os.ReadFile(bootstrapEnrollment)
	must(t, err)
	var fixture struct {
		Authorization struct{ Enrollment json.RawMessage }
	}
	must(t, json.Unmarshal(raw, &fixture))
	var e Enrollment
	must(t, json.Unmarshal(fixture.Authorization.Enrollment, &e))
	return e, fixture.Authorization.Enrollment
}

// legacyLedger is a fixed legacy-mode ledger with one family row, its
// receipt, a lease row and the session's other maps, as main writes them.
func legacyLedger() ledger {
	owner := guestbridge.Context{Session: uid(40).String(), Volume: uid(1).String()}
	lease := guestbridge.ViewLease{ID: digest("lease"), Scope: owner, CredentialHash: digest("credentials"), Mode: "READ", Revision: 1, Fence: 2}
	return ledger{
		UUIDs: map[string]bool{}, Revisions: map[string]uint64{"lineage": 1}, AckArchive: map[string]string{},
		Retirements: map[string]json.RawMessage{digest("receipt"): json.RawMessage(`{"floor":3,"proof_hash":"p","status":"RETIRED"}`)},
		Version:     version, EnrollmentHash: legacyEnrollmentHash, Sources: map[string]fsservice.ControlledViewSource{},
		Tickets:      map[string]ticketState{},
		Families:     map[string]family{digest("family"): {High: 3, Floor: 3, Scope: &owner, Receipt: digest("receipt")}},
		Leases:       map[string]leaseState{lease.ID: {Lease: lease, Active: true, ReleaseCredit: true}},
		Reservations: map[string]reservationState{}, Domains: map[string]domainState{}, Schema: LedgerSchema,
		Fences: map[string]uint64{owner.Session: 2}, LineageFences: map[string]lineageFence{},
	}
}

// TestLegacyEnrollmentByteIdentical pins the signed bytes, enrollment hash,
// profile hash and a legacy ledger's encoding to main's values.
func TestLegacyEnrollmentByteIdentical(t *testing.T) {
	e, stored := legacyFixtureEnrollment(t)
	raw, err := json.Marshal(e)
	must(t, err)
	if !bytes.Equal(raw, stored) {
		t.Fatalf("re-encoded legacy enrollment differs from the signed fixture bytes:\n%s\n%s", raw, stored)
	}
	enrollmentHash, profileHash := hash(raw), profileDigest(e)
	if enrollmentHash != legacyEnrollmentHash || profileHash != legacyProfileHash {
		t.Fatalf("legacy digests changed: enrollment %s profile %s", enrollmentHash, profileHash)
	}
	ledgerRaw, err := encodeLedger(legacyLedger())
	must(t, err)
	if got := hash(ledgerRaw); got != legacyLedgerHash {
		t.Fatalf("legacy ledger encoding changed: %s\n%s", got, ledgerRaw)
	}
}
