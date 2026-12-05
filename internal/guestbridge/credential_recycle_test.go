package guestbridge

import (
	"encoding/json"
	"errors"
	"maps"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestPruneExitedCredentials (rt4): only rows of exited processes go, and
// only when the provider names the process idle and no live PATH or
// DESCRIPTION grant is bound to any of its rows (live ROOT and DOMAIN grants
// do not keep rows); the Exited markers stay, and a second prune changes
// nothing.
func TestPruneExitedCredentials(t *testing.T) {
	scope := Context{Session: "s"}
	row := func(s string) []byte { return []byte(`{"p":"` + s + `"}`) }
	snapshot := validationSnapshot{CapabilityLifetimes: 2, Context: scope,
		Credentials: map[string][]byte{"done:1": row("d1"), "done:2": row("d2"), "busy:1": row("b"), "bound:1": row("g1"), "bound:2": row("g2"), "released:1": row("r"), "live:1": row("l")},
		Exited:      map[string]uint64{"done": 1, "busy": 1, "bound": 1, "released": 1},
		Grants: map[string]*grant{
			"live-grant": {Cap: Capability{Kind: "DESCRIPTION", CredentialHash: digest(row("g1"))}},
			"tombstone":  {Cap: Capability{Kind: "PATH", CredentialHash: digest(row("r"))}, Released: true},
			"root":       {Cap: Capability{Kind: "ROOT", CredentialHash: digest(row("d1"))}},
			"domain":     {Cap: Capability{Kind: "DOMAIN", CredentialHash: digest(row("d2"))}},
		}}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	busy := func(process string) bool { return process == "busy" }
	pruned, n, err := PruneExitedCredentials(scope, raw, busy)
	if err != nil || n != 3 {
		t.Fatalf("pruned %d rows: %v", n, err)
	}
	var out validationSnapshot
	if err = json.Unmarshal(pruned, &out); err != nil {
		t.Fatal(err)
	}
	want := []string{"busy:1", "bound:1", "bound:2", "live:1"}
	if len(out.Credentials) != len(want) {
		t.Fatalf("kept %d rows, want %v", len(out.Credentials), want)
	}
	for _, key := range want {
		if out.Credentials[key] == nil {
			t.Fatalf("row %q was pruned", key)
		}
	}
	if !maps.Equal(out.Exited, snapshot.Exited) {
		t.Fatalf("exited markers changed: %v", out.Exited)
	}
	if same, n, _ := PruneExitedCredentials(scope, pruned, busy); n != 0 || string(same) != string(pruned) {
		t.Fatal("a second prune changed the snapshot")
	}
	if _, _, err = PruneExitedCredentials(Context{Session: "x"}, raw, busy); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("foreign scope: %v", err)
	}
}

// TestMergeCredentialsSkipsRecycled (rt4): the bridge's own rows are merged
// into a restored snapshot except those of a process the snapshot recycled
// (exited, no row); a conflicting row is Stale.
func TestMergeCredentialsSkipsRecycled(t *testing.T) {
	restored := map[string][]byte{"exiting:1": []byte("e")}
	exited := map[string]uint64{"recycled": 1, "exiting": 1}
	current := map[string][]byte{"recycled:1": []byte("r"), "exiting:1": []byte("e"), "exiting:2": []byte("e2"), "live:1": []byte("l")}
	merged, err := mergeCredentials(restored, exited, current)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 3 || merged["recycled:1"] != nil || string(merged["exiting:2"]) != "e2" || string(merged["live:1"]) != "l" {
		t.Fatalf("merged %v", merged)
	}
	if _, err = mergeCredentials(map[string][]byte{"live:1": []byte("other")}, nil, current); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("conflicting row: %v", err)
	}
	if merged, err = mergeCredentials(nil, nil, map[string][]byte{"live:1": []byte("l")}); err != nil || len(merged) != 1 {
		t.Fatalf("merge into an empty snapshot: %v %v", merged, err)
	}
}

// TestRecycledCredentials (rt4): a bridge row loses only the rows of the
// processes the snapshot recycled.
func TestRecycledCredentials(t *testing.T) {
	snapshot := []byte(`{"Credentials":{"live:1":"bA=="},"Exited":{"gone":1}}`)
	row := []byte(`{"Credentials":{"live:1":"bA==","gone:1":"Zw==","extra:1":"eA=="},"Exited":{"gone":1}}`)
	got, err := RecycledCredentials(row, snapshot)
	if err != nil || string(got) != `{"extra:1":"eA==","live:1":"bA=="}` {
		t.Fatalf("got %s %v", got, err)
	}
}

// TestExitReserveIgnoresRecycledMarkers (rt4): markers of recycled
// processes (no credential row) do not use up the exit reserve of the
// admitted processes.
func TestExitReserveIgnoresRecycledMarkers(t *testing.T) {
	processes := map[string]bool{"live": true}
	exited := map[string]uint64{}
	for _, p := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		exited[p+"00000000-0000-4000-8000-000000000000"] = 1
	}
	got, err := exitReserve(exited, processes)
	if err != nil || got != 128 {
		t.Fatalf("reserve %d %v, want 128", got, err)
	}
	exited["live"] = 1
	if got, _ = exitReserve(exited, processes); got != 128-len(`"live":1`) {
		t.Fatalf("reserve with live's own marker %d", got)
	}
}
