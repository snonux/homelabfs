package record

import (
	"encoding/hex"
	"testing"
)

// The digests are a format: an authority on a disk has them.
func TestSettingsManifestIsFixed(t *testing.T) {
	for on, want := range map[bool]string{false: "a4f78aab32744b61ab92b68677d72a3c69b002076aea2e1ee7cdbf745f712c3b", true: "eaac371ab2a022bfe4496331ff39174e655d947eb32efd73d8d105524ebe545a"} {
		h := SettingsManifest(on)
		if got := hex.EncodeToString(h[:]); got != want {
			t.Errorf("%v: %s", on, got)
		}
		if got, known := (NormalAuthority{ManifestSHA256: h}).NamelessEnd(); !known || got != on {
			t.Errorf("%v is read as %v, known %v", on, got, known)
		}
	}
}

// Silence and an unknown digest are not "off".
func TestUnknownSettingsAreNotOff(t *testing.T) {
	for _, h := range []Hash{{}, {1}} {
		if _, known := (NormalAuthority{ManifestSHA256: h}).NamelessEnd(); known {
			t.Errorf("%x says a setting", h[:2])
		}
	}
	none, off, on := NormalAuthority{}, NormalAuthority{ManifestSHA256: SettingsManifest(false)}, NormalAuthority{ManifestSHA256: SettingsManifest(true)}
	for name, c := range map[string]struct {
		next, old NormalAuthority
		want      bool
	}{
		"kept": {on, on, true}, "changed": {off, on, false}, "turned on": {on, off, false}, "no longer said": {none, off, false}, "said at last": {on, none, true}, "never said": {none, none, true},
	} {
		if KeepsSettings(c.next, c.old) != c.want {
			t.Errorf("%s: not %v", name, c.want)
		}
	}
}
