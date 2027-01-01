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

// An authority with transactions says all_origin_nameless_end too, and no other one says that it has them.
func TestTheManifestOfTransactions(t *testing.T) {
	ends := RunsNamelessManifest()
	if got := hex.EncodeToString(ends[:]); got != "7e8c415975ff711df5241a0a5ae738bca10a7573f585ee293b3214c2df869422" {
		t.Error(got)
	}
	both := NormalAuthority{ManifestSHA256: ends}
	if on, known := both.Runs(); !on || !known || !both.NamesObjects() {
		t.Error("it does not say that it has transactions")
	}
	if on, known := both.NamelessEnd(); !on || !known {
		t.Error("it does not say that files end with their last name")
	}
	h := RunsManifest()
	if got := hex.EncodeToString(h[:]); got != "a97c5a588be2596bdc23e1cc7b3dba0f092c143de03096851b33511ed4f8adf6" {
		t.Error(got)
	}
	runs := NormalAuthority{ManifestSHA256: h}
	if on, known := runs.Runs(); !on || !known {
		t.Error("it does not say so")
	}
	if on, known := runs.NamelessEnd(); on || !known {
		t.Error("the other setting is not off")
	}
	for _, c := range []struct {
		h     Hash
		known bool
	}{{SettingsManifest(false), true}, {SettingsManifest(true), true}, {Hash{}, false}, {Hash{1}, false}} {
		a := NormalAuthority{ManifestSHA256: c.h}
		if c.known && (KeepsSettings(a, both) || KeepsSettings(both, a)) {
			t.Errorf("%x: a successor may change it from or to both", c.h[:2])
		}
		if on, known := a.Runs(); on || known != c.known || a.NamesObjects() {
			t.Errorf("%x: %v, known %v", c.h[:2], on, known)
		}
		if c.known && (KeepsSettings(a, runs) || KeepsSettings(runs, a)) {
			t.Errorf("%x: a successor may change it", c.h[:2])
		}
	}
	if KeepsSettings(runs, both) || KeepsSettings(both, runs) || runs.NamesObjects() {
		t.Error("the two with transactions are one")
	}
	if !KeepsSettings(both, both) || !KeepsSettings(runs, runs) {
		t.Error("kept")
	}
}
