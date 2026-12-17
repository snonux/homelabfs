package inventory_test

import (
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/compat/inventory"
	"git.buetow.org/homelabfs/internal/compat/simtest"
)

// TestStoreMarker3 (task g55): a store with marker 3.0 in both roles (block
// checksums in data/index.db) is supported by a reader with Store3 and
// refused, without change, by one without it. Catalog 3.0 is not defined
// before S6 and stays refused.
func TestStoreMarker3(t *testing.T) {
	id, dir := simtest.NewIdentity(1), t.TempDir()
	for role, raw := range map[string][]byte{
		"data/format.json":    simtest.StoreMarker(id, "data", 3, 0),
		"journal/format.json": simtest.StoreMarker(id, "journal", 3, 0),
		"data/index.db":       []byte("not classified: a derived cache"),
		"data/checkpoints/" + id.Volume.String() + "/catalog.json": []byte(`{"magic":"HOMELABFS-CATALOG","major":3,"minor":0}` + "\n"),
	} {
		p := filepath.Join(dir, role)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	with := walk(t, dir, reader(id, allCaps|inventory.Store3))
	for _, p := range []string{"data/format.json", "journal/format.json"} {
		if f := find(with, p); f.Outcome != compat.OutcomeSupported || f.Family != compat.FamilyLegacy || f.Major != 3 {
			t.Fatalf("%s with Store3: %+v", p, f)
		}
	}
	if f := find(with, "data/checkpoints/"+id.Volume.String()+"/catalog.json"); f.Outcome != compat.OutcomeUnsupportedVersion {
		t.Fatalf("catalog 3.0 before S6: %+v", f)
	}
	without := walk(t, dir, reader(id, allCaps))
	if f := find(without, "data/format.json"); f.Outcome != compat.OutcomeUnsupportedVersion {
		t.Fatalf("store 3.0 without Store3: %+v", f)
	}
}
