package emergency

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestGolden21Manifest checks the nine 2.1 generator vectors in testdata/v21
// against their manifest.
func TestGolden21Manifest(t *testing.T) {
	raw, err := os.ReadFile("testdata/v21/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]vectorInfo
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest) != 9 {
		t.Fatalf("2.1 manifest has %d vectors, want 9", len(manifest))
	}
	for name, info := range manifest {
		b := golden(t, "v21/"+name)
		sum := sha256.Sum256(b)
		if len(b) != info.Bytes || hex.EncodeToString(sum[:]) != info.SHA256 {
			t.Errorf("%s: fixture bytes do not match manifest", name)
		}
	}
}

// TestGolden21SpecTable checks the 2.1 fixtures against the pinned table of
// the EM01 addendum, independent of the manifest.
func TestGolden21SpecTable(t *testing.T) {
	spec, err := os.ReadFile("../../../docs/spec/Emergency-format.md")
	if err != nil {
		t.Fatal(err)
	}
	_, text, ok := strings.Cut(string(spec), "\n## Normal3 composition")
	if !ok {
		t.Fatal("EM01 addendum not found")
	}
	rows := specTableRow.FindAllStringSubmatch(text, -1)
	if len(rows) != 9 {
		t.Fatalf("2.1 spec table has %d vector rows, want 9", len(rows))
	}
	for _, row := range rows {
		want, _ := strconv.Atoi(row[2])
		b := golden(t, "v21/"+row[1])
		sum := sha256.Sum256(b)
		if len(b) != want || hex.EncodeToString(sum[:]) != row[3] {
			t.Errorf("%s: fixture differs from the spec table", row[1])
		}
	}
}
