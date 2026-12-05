//go:build linux || freebsd

package controlledruntime

import (
	"bytes"
	"encoding/json"
	"testing"

	"git.buetow.org/homelabfs/internal/guestbridge"
)

// TestBarrieredEndpointRestartAfterExitedCredentialDrop (rt4, closing jt4's
// review gap): session 1's process closes a description, exits (jt4 drops
// its CloseSequences row), releases its last grants as exited cleanup, and a
// RETIRE through its last claim drops its credential rows (rt4). The
// bridge's session rows must equal the provider snapshot right after the
// RETIRE, and the endpoint must restore and serve afterwards.
func TestBarrieredEndpointRestartAfterExitedCredentialDrop(t *testing.T) {
	d := startRestartChild(t, buildRestartChild(t))
	d.autoReclaim = true
	d.hello()
	_, rootRaw := d.root(0)
	var root struct{ Capabilities []guestbridge.Capability }
	require(t, json.Unmarshal(rootRaw, &root))
	calls, hashes := exitAfterCleanup(t, d, 1)
	last := calls[len(calls)-1].Claim
	_, wire := d.exchange(1, "RETIRE", map[string]any{"realm": last.Realm, "subject": last.Subject, "anchor": last.Anchor, "nonce": last.Nonce, "through": last.Number, "result_hashes": hashes, "credentials": d.rig.peers[1].credentials}, nil)
	if !bytes.Contains(wire, []byte(`"status":"RETIRED"`)) {
		t.Fatalf("retirement refused: %s", wire)
	}
	var state struct {
		Credentials    map[string]json.RawMessage
		Exited         map[string]uint64
		CloseSequences map[string]uint64
	}
	require(t, json.Unmarshal(providerSnapshot(t, d, 1), &state))
	if len(state.Credentials) != 0 || len(state.Exited) != 1 || len(state.CloseSequences) != 0 {
		t.Fatalf("after the exited process retired: %d credentials, %d exited, %d close sequences, want 0, 1, 0", len(state.Credentials), len(state.Exited), len(state.CloseSequences))
	}
	assertSessionEqualsProvider(t, d, 1)
	restartAfterRetire(t, d, root.Capabilities)
}

// exitAfterCleanup runs, in session, ROOT and CREATE of one file, closes its
// description, completes the process's PROCESS_EXIT and then, as exited
// cleanup, releases the description and forgets the file. It returns the
// calls and their result ids in claim order.
func exitAfterCleanup(t *testing.T, d *restartChild, session int) ([]guestbridge.Call, []string) {
	t.Helper()
	rootCall, rootRaw := d.root(session)
	var root struct{ Capabilities []guestbridge.Capability }
	require(t, json.Unmarshal(rootRaw, &root))
	flags := map[string]any{"access": "READWRITE", "append": false, "create": true, "exclusive": true, "sync": "ORDINARY", "truncate": false}
	createCall, created := d.ordinary(session, "CREATE", map[string]any{"parent": root.Capabilities[0], "name": "657869746564", "mode": 0660, "umask": 0, "flags": flags})
	var file struct{ Capabilities []guestbridge.Capability }
	require(t, json.Unmarshal(created, &file))
	process := d.rig.peers[session].credentials.Process
	calls := []guestbridge.Call{rootCall, createCall}
	results := [][]byte{rootRaw, created}
	for _, step := range []struct {
		op   string
		args map[string]any
	}{
		{"DESCRIPTION_CLOSE", map[string]any{"description": file.Capabilities[1], "process": process, "close_sequence": 1}},
		{"PROCESS_EXIT", map[string]any{"process": process, "exit_sequence": 1}},
		{"DESCRIPTION_RELEASE", map[string]any{"description": file.Capabilities[1], "release_sequence": 1}},
		{"FORGET", map[string]any{"object": file.Capabilities[0], "count": 1}},
	} {
		call, result := d.ordinary(session, step.op, step.args)
		calls, results = append(calls, call), append(results, result)
	}
	hashes := make([]string, 0, len(results))
	for _, result := range results {
		var r struct{ ID string }
		require(t, json.Unmarshal(result, &r))
		hashes = append(hashes, r.ID)
	}
	return calls, hashes
}
