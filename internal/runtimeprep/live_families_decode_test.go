//go:build linux

package runtimeprep

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/viewcontrol"
)

// legacyEnrollmentFile is a signed legacy enrollment (no
// Bounds.LiveFamilies): the bootstrap fixture's enrollment as committed
// before task tx4 regenerated the fixture in live mode, kept by viewcontrol's
// byte-identity test.
const legacyEnrollmentFile = "../viewcontrol/testdata/legacy-bootstrap-enrollment.json"

// signedEnrollmentBytes returns the signed enrollment bytes of a fixture
// file shaped like the bootstrap fixture's enrollment.json.
func signedEnrollmentBytes(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Authorization struct{ Enrollment json.RawMessage }
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture.Authorization.Enrollment
}

// TestStrictDecoderLiveFamilies (task vv4 S2): decodeStrict reads a legacy
// enrollment unchanged (it re-encodes to its signed bytes) and a live one
// with the new field: since tx4 (vv4 S6) the bootstrap fixture's own signed
// zq3 enrollment, LiveFamilies 92, which must also re-encode unchanged. A
// decoder with the pre-vv4 eight-field Bounds refuses
// the field as unknown, which is how an old binary refuses a live
// enrollment before it would misread it.
func TestStrictDecoderLiveFamilies(t *testing.T) {
	legacy := signedEnrollmentBytes(t, legacyEnrollmentFile)
	var e viewcontrol.Enrollment
	if err := decodeStrict(legacy, &e); err != nil {
		t.Fatalf("legacy enrollment refused: %v", err)
	}
	if again, _ := json.Marshal(e); !bytes.Equal(again, legacy) || e.Bounds.LiveFamilies != 0 {
		t.Fatalf("legacy enrollment not read unchanged (LiveFamilies %d)", e.Bounds.LiveFamilies)
	}
	live := signedEnrollmentBytes(t, bootstrapFixtureDir+"/enrollment.json")
	var decoded viewcontrol.Enrollment
	if err := decodeStrict(live, &decoded); err != nil || decoded.Bounds.LiveFamilies != zq3LiveFamilies {
		t.Fatalf("live enrollment: %v, LiveFamilies %d", err, decoded.Bounds.LiveFamilies)
	}
	if again, _ := json.Marshal(decoded); !bytes.Equal(again, live) {
		t.Fatal("live fixture enrollment not read unchanged")
	}
	type oldBounds struct {
		WorkBytes                                                  int64
		Tickets, ControlTickets, Reservations, Identities, Sources int
		SourceBytes                                                int64
		LedgerBytes                                                int
	}
	var value map[string]any
	if err := json.Unmarshal(live, &value); err != nil {
		t.Fatal(err)
	}
	err := exactSchema(value["Bounds"], reflect.TypeOf(oldBounds{}))
	if err == nil || !strings.Contains(err.Error(), "LiveFamilies") {
		t.Fatalf("pre-vv4 Bounds schema on a live enrollment: %v, want unknown LiveFamilies", err)
	}
	if err = exactSchema(value["Bounds"], reflect.TypeOf(viewcontrol.Bounds{})); err != nil {
		t.Fatalf("vv4 Bounds schema on a live enrollment: %v", err)
	}
}
