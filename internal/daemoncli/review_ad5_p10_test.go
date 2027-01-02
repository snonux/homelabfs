package daemoncli

// Attacks of the review of the ordered builder (task ad5; docs/reviews/REVIEW-ad5-t10-pre.md, the cures before T10 and the
// ordered builder). A test with Shows in its name passes while the finding is there.

import (
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The setting of all_origin_nameless_end that authority-first writes is the nodes' own: the plain way takes one
// beside the kernel mount only, and --ordered one with all_origin_takeover only; the files of both have it. (Finding 1, turned round.)
func TestReviewP10OnlyOneBuilderTakesNamelessEnd(t *testing.T) {
	for name, x := range map[string]struct {
		set     func(*Config)
		ordered bool
	}{
		"takeover": {func(*Config) {}, true},
		"without":  {func(c *Config) { c.AllOriginTakeover, c.AllOriginReadiness = false, false }, false},
	} {
		c, err := loadTakeover(t, func(c *Config) {
			c.AllOriginCluster, c.AllOriginPort, c.AllOriginNamelessEnd = "/cluster", 1, true
			x.set(c)
		})
		if err != nil {
			t.Fatal(name, err)
		}
		if checkFirstMode(c, false) == nil || (checkFirstMode(c, true) == nil) != x.ordered {
			t.Errorf("%s: %v, %v", name, checkFirstMode(c, false), checkFirstMode(c, true))
		}
	}
}

// An identity file of an ordered formation carries the key, the nodes are compared on it, and the authority says what all
// three have. (Finding 1, turned round.)
func TestReviewP10AnIdentityCarriesTheSetting(t *testing.T) {
	var a, b Config
	b.AllOriginNamelessEnd = true
	if err := firstTermsOf(b).agree(firstTermsOf(a)); err == nil {
		t.Fatal("two nodes with other settings agree")
	}
	dir := freshFormationDir(t) // a private directory
	write := func(name string, i int, x firstNode) string {
		x.firstIdentity = firstIdentity{Version: 2, Retires: x.Retires, Ends: x.Ends, Cluster: uuidN(1).String(), Revision: 1, Registry: strings.Repeat("0", 64), Volume: uuidN(7).String(), Promise: uuidN(11).String(), Port: 1,
			Node: uuidN(byte(20 + i)).String(), Incarnation: uuidN(byte(30 + i)).String()}
		if err := writeNewJSON(t.Context(), dir+"/"+name+itoa(i), x.file()); err != nil {
			t.Fatal(err)
		}
		return dir + "/" + name + itoa(i)
	}
	for _, on := range []bool{false, true} {
		var plain [3]string
		for i := range plain { // format 1, for the kernel mount with retirement
			x := firstIdentity{Version: 1, Cluster: uuidN(1).String(), Revision: 1, Registry: strings.Repeat("0", 64), Volume: uuidN(7).String(), Promise: uuidN(11).String(), Port: 1,
				Ends: on, Node: uuidN(byte(20 + i)).String(), Incarnation: uuidN(byte(30 + i)).String()}
			plain[i] = dir + "/plain" + strconv.FormatBool(on) + itoa(i)
			if err := writeNewJSON(t.Context(), plain[i], x); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := identifiedAuthority(plain[:], false, spareNode{}); err != nil || got.ManifestSHA256 != record.SettingsManifest(on) {
			t.Fatal(on, got.ManifestSHA256, err)
		}
		var ids [3]string
		for i := range ids {
			ids[i] = write("same"+strconv.FormatBool(on), i, firstNode{firstIdentity: firstIdentity{Ends: on}, takeover: true, gate: on, formation: uuidN(101).String()})
		}
		got, err := identifiedAuthority(ids[:], true, spareNode{})
		if err != nil || got.ManifestSHA256 != record.SettingsManifest(on) {
			t.Fatal(on, got.ManifestSHA256, err)
		}
		for what, x := range map[string]firstNode{"all_origin_nameless_end": {firstIdentity: firstIdentity{Ends: !on}, takeover: true, gate: on}, "all_origin_takeover": {firstIdentity: firstIdentity{Ends: on}, gate: on},
			"all_origin_etcd_gate":  {firstIdentity: firstIdentity{Ends: on}, takeover: true, gate: !on},
			"all_origin_retirement": {firstIdentity: firstIdentity{Ends: on, Retires: true}, takeover: true, gate: on}} {
			x.formation = uuidN(101).String()
			other := ids
			other[1] = write(what+strconv.FormatBool(on), 1, x)
			if _, err := identifiedAuthority(other[:], true, spareNode{}); err == nil || !strings.Contains(err.Error(), what) || !strings.Contains(err.Error(), "on every node or on none") {
				t.Errorf("%s: %v", what, err)
			}
		}
	}
}
