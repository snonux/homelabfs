package daemoncli

// Attacks of the review of the ordered builder (task ad5; docs/reviews/REVIEW-ad5-t10-pre.md, the cures before T10 and the
// ordered builder). A test with Shows in its name passes while the finding is there.

import (
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The setting of all_origin_nameless_end that authority-first writes is true today only since no node that it takes can
// have the key: it needs checkpoints, which every way into the builder refuses. Once --ordered takes a daemon with
// all_origin_takeover, this test has to go, and the one below has to be turned round first.
func TestReviewP10NoBuilderTakesNamelessEnd(t *testing.T) {
	for name, set := range map[string]func(*Config){
		"takeover": func(*Config) {},
		"without":  func(c *Config) { c.AllOriginTakeover, c.AllOriginReadiness = false, false },
	} {
		c, err := loadTakeover(t, func(c *Config) {
			c.AllOriginCluster, c.AllOriginPort, c.AllOriginNamelessEnd = "/cluster", 1, true
			set(c)
		})
		if err != nil {
			t.Fatal(name, err)
		}
		if checkFirstMode(c, false) == nil || checkFirstMode(c, true) == nil {
			t.Errorf("%s: a builder takes a node with all_origin_nameless_end", name)
		}
	}
}

// Neither an identity file nor the comparison of the nodes knows the key, so an authority from identity files always says
// "off", and one from three configs what the first has.
func TestReviewP10ShowsAnIdentityDoesNotCarryTheSetting(t *testing.T) {
	var a, b Config
	b.AllOriginNamelessEnd = true
	if err := firstTermsOf(b).agree(firstTermsOf(a)); err != nil {
		t.Fatal("cured:", err)
	}
	for f := range reflect.TypeFor[firstIdentity]().Fields() {
		if strings.Contains(strings.ToLower(f.Name), "nameless") {
			t.Fatal("cured: ", f.Name)
		}
	}
	var ids [3]string
	dir := freshFormationDir(t) // a private directory
	for i := range ids {
		ids[i] = dir + "/" + itoa(i)
		x := firstIdentity{Version: 2, Cluster: uuidN(1).String(), Revision: 1, Registry: strings.Repeat("0", 64), Volume: uuidN(7).String(), Promise: uuidN(11).String(), Port: 1,
			Node: uuidN(byte(20 + i)).String(), Incarnation: uuidN(byte(30 + i)).String()}
		if err := writeNewJSON(t.Context(), ids[i], x); err != nil {
			t.Fatal(err)
		}
	}
	got, err := identifiedAuthority(ids, true)
	if err != nil || got.ManifestSHA256 != record.SettingsManifest(false) {
		t.Fatal(got.ManifestSHA256, err)
	}
}
