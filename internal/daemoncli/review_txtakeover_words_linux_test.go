//go:build linux

package daemoncli

// An attack of the review of all_origin_takeover beside all_origin_transactions (r15): identity files that do not say the key, as of an
// older build. An authority may come of them, but it says "without", and no daemon with the key takes it.

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func TestReviewTxOldFiles(t *testing.T) {
	x := newTakeoverFirst(t, func(m int, c *Config, _ *serveOptions) { withTransactionsInstead(m, c) })
	for m, c := range x.configs {
		x.must(ordered(identify(configName(c), x.files[m])))
		raw, err := os.ReadFile(x.files[m])
		var file map[string]any
		if err = errors.Join(err, json.Unmarshal(raw, &file)); err != nil {
			t.Fatal(err)
		}
		if file["all_origin_transactions"] != true {
			t.Fatalf("%s", raw)
		}
		delete(file, "all_origin_transactions")
		raw, err = json.Marshal(file)
		if err = errors.Join(err, os.WriteFile(x.files[m], raw, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	a, err := identifiedAuthority(x.files[:], true, spareNode{})
	t.Logf("%x, %v", a.ManifestSHA256, err)
	if err != nil {
		return
	}
	if a.ManifestSHA256 == record.RunsManifest() {
		t.Fatal("it says transactions")
	}
	loaded, err := loadConfig(t.Context(), configName(x.configs[0]))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkAuthorityNode(loaded, a); err == nil {
		t.Fatal("a daemon with the key takes it")
	} else {
		t.Log(err)
	}
}
