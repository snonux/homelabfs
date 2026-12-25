package admin

import (
	"encoding/json"
	"strings"
	"testing"
)

// Without all_origin_takeover the reply has no word of it; with it, what is not known is left
// out, and the reason and the floor never are.
func TestNotInstalledInTheReply(t *testing.T) {
	raw := func(l ReplicationLag) string {
		t.Helper()
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := raw(ReplicationLag{}); strings.Contains(got, "not_installed") {
		t.Fatal(got)
	}
	got := raw(ReplicationLag{NotInstalled: &NotInstalled{Reason: "CLOSED", Since: "x", Floor: "COMPLETE"}})
	if !strings.HasSuffix(got, `"not_installed":{"reason":"CLOSED","since":"x","floor":"COMPLETE"}}`) {
		t.Fatal(got)
	}
}
