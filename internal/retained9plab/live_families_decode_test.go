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

// TestStrictReadJSONLiveFamilies (task vv4 S2): readJSON, the operator's
// strict decoder, reads the bootstrap fixture's signed legacy enrollment
// unchanged (it re-encodes to its signed bytes, LiveFamilies 0) and a live
// one with the new field, and still refuses an unknown Bounds field.
func TestStrictReadJSONLiveFamilies(t *testing.T) {
	raw, err := os.ReadFile("../../tools/lab/retained9p/testdata/bootstrap/enrollment.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Authorization struct{ Enrollment json.RawMessage }
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	legacy := fixture.Authorization.Enrollment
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
	e.Bounds.LiveFamilies = 92
	live, _ := json.Marshal(e)
	if decoded, err := read(live); err != nil || decoded.Bounds.LiveFamilies != 92 {
		t.Fatalf("live enrollment: %v", err)
	}
	unknown := bytes.Replace(live, []byte(`"LiveFamilies":92`), []byte(`"LiveFamilies":92,"Bogus":1`), 1)
	if _, err := read(unknown); err == nil || !strings.Contains(err.Error(), "Bogus") {
		t.Fatalf("unknown Bounds field: %v", err)
	}
}
