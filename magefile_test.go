package main

import (
	"encoding/json"
	"maps"
	"os"
	"testing"
)

// Check the complete payload of the Mage package target even on a builder
// without Mage, FreeBSD or pkg. The site supplies its own boot verifier.
func TestFreeBSDPackageInventory(t *testing.T) {
	type entry struct{ Uname, Gname, Perm string }
	var m struct {
		Prefix      string
		Files       map[string]entry
		Annotations map[string]string
		Scripts     json.RawMessage
	}
	data, err := os.ReadFile("deploy/freebsd/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m.Prefix != "/usr/local" || m.Scripts != nil {
		t.Fatalf("unexpected prefix %q or package scripts %s", m.Prefix, m.Scripts)
	}
	program := entry{"root", "wheel", "0555"}
	doc := entry{"root", "wheel", "0444"}
	want := map[string]entry{
		"/usr/local/bin/homelabfs":               program,
		"/usr/local/etc/rc.d/homelabfs":          program,
		"/usr/local/etc/rc.d/homelabfs_launch":   program,
		"/usr/local/libexec/homelabfs_supervise": program,
		"/usr/local/share/doc/homelabfs/LICENSE": doc,
		"/usr/local/share/doc/homelabfs/NOTICES": doc,
		"/usr/local/share/doc/homelabfs/BUILD":   doc,
	}
	if !maps.Equal(m.Files, want) {
		t.Fatalf("unexpected package inventory: %+v", m.Files)
	}
	for k, v := range map[string]string{
		"normal_serving": "unvalidated", "all_origin_commit": "experimental-off",
		"owner_ram_bootstrap": "unvalidated", "guest_publication": "disabled",
	} {
		if got := m.Annotations[k]; got != v {
			t.Errorf("annotation %s = %q, want %q", k, got, v)
		}
	}
}
