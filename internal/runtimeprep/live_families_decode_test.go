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

// bootstrapEnrollmentBytes is the signed legacy enrollment of the zq3
// bootstrap fixture (no Bounds.LiveFamilies).
func bootstrapEnrollmentBytes(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(bootstrapFixtureDir + "/enrollment.json")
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
// with the new field. A decoder with the pre-vv4 eight-field Bounds refuses
// the field as unknown, which is how an old binary refuses a live
// enrollment before it would misread it.
func TestStrictDecoderLiveFamilies(t *testing.T) {
	legacy := bootstrapEnrollmentBytes(t)
	var e viewcontrol.Enrollment
	if err := decodeStrict(legacy, &e); err != nil {
		t.Fatalf("legacy enrollment refused: %v", err)
	}
	if again, _ := json.Marshal(e); !bytes.Equal(again, legacy) || e.Bounds.LiveFamilies != 0 {
		t.Fatalf("legacy enrollment not read unchanged (LiveFamilies %d)", e.Bounds.LiveFamilies)
	}
	e.Bounds.LiveFamilies = 92
	live, _ := json.Marshal(e)
	var decoded viewcontrol.Enrollment
	if err := decodeStrict(live, &decoded); err != nil || decoded.Bounds.LiveFamilies != 92 {
		t.Fatalf("live enrollment: %v, LiveFamilies %d", err, decoded.Bounds.LiveFamilies)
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
