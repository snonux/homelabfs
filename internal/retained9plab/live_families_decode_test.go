package retained9plab

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/viewcontrol"
)

// signedEnrollment returns the signed enrollment bytes of a file shaped like
// the bootstrap fixture's enrollment.json.
func signedEnrollment(t *testing.T, path string) json.RawMessage {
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

// TestStrictReadJSONLiveFamilies (task vv4 S2): readJSON, the operator's
// strict decoder, reads a signed legacy enrollment unchanged (it re-encodes
// to its signed bytes, LiveFamilies 0) and a live one with the new field, and
// still refuses an unknown Bounds field. Since tx4 (vv4 S6) the bootstrap
// fixture is the live one (zq3, LiveFamilies 92); the legacy one is its
// pre-tx4 enrollment, kept by viewcontrol's byte-identity test.
func TestStrictReadJSONLiveFamilies(t *testing.T) {
	legacy := signedEnrollment(t, "../viewcontrol/testdata/legacy-bootstrap-enrollment.json")
	read := func(content []byte) (viewcontrol.Enrollment, error) {
		path := filepath.Join(t.TempDir(), "enrollment.json")
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		var e viewcontrol.Enrollment
		return e, readJSON(path, &e)
	}
	e, err := read(legacy)
	if again, _ := json.Marshal(e); err != nil || !bytes.Equal(again, legacy) || e.Bounds.LiveFamilies != 0 {
		t.Fatalf("legacy enrollment not read unchanged: %v", err)
	}
	live := signedEnrollment(t, "../../tools/lab/retained9p/testdata/bootstrap/enrollment.json")
	decoded, err := read(live)
	if again, _ := json.Marshal(decoded); err != nil || decoded.Bounds.LiveFamilies != 92 || !bytes.Equal(again, live) {
		t.Fatalf("live fixture enrollment not read unchanged: %v", err)
	}
	unknown := bytes.Replace(live, []byte(`"LiveFamilies":92`), []byte(`"LiveFamilies":92,"Bogus":1`), 1)
	if _, err := read(unknown); err == nil || !strings.Contains(err.Error(), "Bogus") {
		t.Fatalf("unknown Bounds field: %v", err)
	}
}
