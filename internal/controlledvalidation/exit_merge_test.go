package controlledvalidation

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

// Branch tests of the N3 merge (mergeExited, mergedSnapshot; task qx4,
// review round 1, blockers 2 and 3). Each test protects a crafted OLDER
// snapshot through protectSnapshot against a real stored snapshot and its
// TERMINAL owner, and reads back the bridge bucket and the owner entry.

// mergeState is the bridge bucket's state of the harness session plus its
// owner entry.
type mergeState struct {
	snapshot []byte
	version  uint64
	sequence uint64
	ownerKey []byte
	owner    entry
}

// readMergeState reads the session's snapshot, version, bucket sequence
// and owner entry.
func readMergeState(t *testing.T, h *allocationHarness) mergeState {
	t.Helper()
	var s mergeState
	session := h.config.Scopes[0].Session
	mustAllocation(t, h.f.provider.db.View(func(tx *bolt.Tx) error {
		bucket := h.f.provider.bucket(tx, "bridge")
		s.snapshot = bytes.Clone(bucket.Get([]byte(session)))
		s.version = binary.BigEndian.Uint64(bucket.Get([]byte(session + "/version")))
		s.sequence = bucket.Sequence()
		if s.ownerKey = bytes.Clone(bucket.Get([]byte(session + "/owner"))); s.ownerKey == nil {
			return nil // no owner (TestMergeNeedsTheOwner)
		}
		return json.Unmarshal(h.f.provider.bucket(tx, "claims").Get(s.ownerKey), &s.owner)
	}))
	return s
}

// newMergeHarness: the original call retired, then process 1 exited and
// its exit retired, so the stored snapshot marks process 1 exited and has
// pruned its credential row.
func newMergeHarness(t *testing.T) (*allocationHarness, mergeState) {
	t.Helper()
	h := newCredentialRecycleHarness(t)
	requireCode(t, h.allocateAndCall(h.original), "OK")
	h.retireOne(h.original)
	h.exitAndRetire(processID(1), 2)
	s := readMergeState(t, h)
	if !bytes.Equal(s.owner.BridgeState, s.snapshot) {
		t.Fatal("fixture: the owner does not hold the stored snapshot")
	}
	return h, s
}

// olderSnapshot is stored with exited and credentials replaced.
func olderSnapshot(t *testing.T, stored []byte, exited map[string]uint64, credentials map[string]json.RawMessage) []byte {
	t.Helper()
	var fields map[string]json.RawMessage
	mustAllocation(t, json.Unmarshal(stored, &fields))
	var err error
	fields["Exited"], err = json.Marshal(exited)
	mustAllocation(t, err)
	fields["Credentials"], err = json.Marshal(credentials)
	mustAllocation(t, err)
	raw, err := json.Marshal(fields)
	mustAllocation(t, err)
	return raw
}

// decodedSnapshot is a snapshot's Exited markers and credential rows.
func decodedSnapshot(t *testing.T, raw []byte) (map[string]uint64, map[string]json.RawMessage) {
	t.Helper()
	var s snapshotExit
	mustAllocation(t, json.Unmarshal(raw, &s))
	return s.Exited, s.Credentials
}

// protectOlder protects an entry of the owner's claim whose snapshot is
// older (version 1) and holds older, as a resumed operation's would.
func protectOlder(h *allocationHarness, s mergeState, older []byte) error {
	e := s.owner
	e.BridgeState, e.SnapshotVersion = older, 1
	return h.f.provider.db.Update(func(tx *bolt.Tx) error { return h.f.provider.protectSnapshot(tx, e) })
}

// credentialRow is a credential row of process under the stored row's shape.
func credentialRow(t *testing.T, stored []byte, process string, uid int) (string, json.RawMessage) {
	t.Helper()
	_, rows := decodedSnapshot(t, stored)
	for _, row := range rows {
		var inner []byte // rows are base64 strings of the credentials' JSON
		mustAllocation(t, json.Unmarshal(row, &inner))
		var c map[string]any
		mustAllocation(t, json.Unmarshal(inner, &c))
		c["process"], c["fsuid"] = process, uid
		inner, err := json.Marshal(c)
		mustAllocation(t, err)
		raw, err := json.Marshal(inner)
		mustAllocation(t, err)
		return process + ":1", raw
	}
	t.Fatal("fixture: no credential row to copy")
	return "", nil
}

// TestMergeNothingNewWritesNothing (M4): an older snapshot whose markers the
// stored one already holds writes nothing: bytes, version, bucket sequence
// and owner entry stay as they are.
func TestMergeNothingNewWritesNothing(t *testing.T) {
	h, s := newMergeHarness(t)
	exited, rows := decodedSnapshot(t, s.snapshot)
	key, row := credentialRow(t, s.snapshot, processID(7), 1007)
	rows[key] = row // a row it would add, were anything merged
	mustAllocation(t, protectOlder(h, s, olderSnapshot(t, s.snapshot, exited, rows)))
	after := readMergeState(t, h)
	if !bytes.Equal(after.snapshot, s.snapshot) || after.version != s.version || after.sequence != s.sequence || !bytes.Equal(after.owner.BridgeState, s.owner.BridgeState) {
		t.Fatalf("nothing new was merged, yet the bucket changed: version %d -> %d, sequence %d -> %d", s.version, after.version, s.sequence, after.sequence)
	}
}

// TestMergeAddsMarkerKeepsPrunedRowsOut (M1, M3, M6, M7, M8): the older
// snapshot holds a new marker (process 2), process 1's pruned row, a
// higher exit sequence for process 1, and another value for an existing
// row. The merge adds the marker and process 2's row, keeps process 1's row
// out (the stored snapshot pruned it), keeps the higher sequence, does not
// overwrite the existing row, moves the version, and the owner entry holds
// exactly the stored bytes at that version.
func TestMergeAddsMarkerKeepsPrunedRowsOut(t *testing.T) {
	h, s := newMergeHarness(t)
	exited, rows := decodedSnapshot(t, s.snapshot)
	keep := map[string]json.RawMessage{}
	for k, v := range rows {
		keep[k] = v
	}
	older := map[string]json.RawMessage{}
	for k := range rows {
		_, older[k] = credentialRow(t, s.snapshot, processID(9), 1009) // M8: another value
	}
	pruned, prunedRow := credentialRow(t, s.snapshot, processID(1), 1001)
	resumed, resumedRow := credentialRow(t, s.snapshot, processID(2), 1002)
	older[pruned], older[resumed] = prunedRow, resumedRow
	markers := map[string]uint64{processID(1): exited[processID(1)] + 1, processID(2): 1}
	mustAllocation(t, protectOlder(h, s, olderSnapshot(t, s.snapshot, markers, older)))
	after := readMergeState(t, h)
	gotExited, gotRows := decodedSnapshot(t, after.snapshot)
	switch {
	case gotExited[processID(2)] != 1:
		t.Errorf("the older marker was not merged: %v", gotExited)
	case gotExited[processID(1)] != exited[processID(1)]+1:
		t.Errorf("M7: exit sequence of process 1 %d, want the higher %d", gotExited[processID(1)], exited[processID(1)]+1)
	case gotRows[pruned] != nil:
		t.Errorf("M1: the pruned row of exited process 1 came back")
	case !bytes.Equal(gotRows[resumed], resumedRow):
		t.Errorf("the resumed process's row was not merged")
	}
	for k, v := range keep {
		if !bytes.Equal(gotRows[k], v) {
			t.Errorf("M8: existing row %s overwritten", k)
		}
	}
	if after.version <= s.version {
		t.Errorf("M6: version %d, was %d; the exit cache would miss the marker", after.version, s.version)
	}
	if !bytes.Equal(after.owner.BridgeState, after.snapshot) || after.owner.SnapshotVersion != after.version {
		t.Errorf("M3: owner entry (version %d) does not hold the stored snapshot (version %d)", after.owner.SnapshotVersion, after.version)
	}
}

// setOwnerCredit rewrites the owner entry's RetainedCredit.
func setOwnerCredit(t *testing.T, h *allocationHarness, s mergeState, credit uint64) {
	t.Helper()
	owner := s.owner
	owner.RetainedCredit = credit
	mustAllocation(t, h.f.provider.db.Update(func(tx *bolt.Tx) error { return h.f.provider.putClaim(tx, s.ownerKey, owner) }))
}

// ownerNeed is the RetainedCredit the owner needs to hold snapshot at the
// bucket's next version, measured as readdirOwnerFits measures it. The
// footprint includes the credit's own digits, so the need is the fixed
// point of measuring with the credit set to the need itself.
func ownerNeed(t *testing.T, s mergeState, snapshot []byte) uint64 {
	t.Helper()
	owner := s.owner
	owner.BridgeState, owner.SnapshotVersion = snapshot, s.sequence+1
	need := owner.RetainedCredit
	for range 4 {
		owner.RetainedCredit = need
		footprint, err := entryFootprint(owner)
		mustAllocation(t, err)
		need = uint64(len(footprint) + len(snapshot) + 4096 - readdirSnapshotSequenceBytes)
	}
	return need
}

// mergeCase is the older snapshot of the bound tests: a new marker for
// process 2 with its credential row, and a row of live process 3. The full
// merge carries both rows, the fallback tier only process 2's.
func mergeCase(t *testing.T, s mergeState) (older, full, fallback []byte) {
	t.Helper()
	exited, rows := decodedSnapshot(t, s.snapshot)
	withRows := map[string]json.RawMessage{}
	for k, v := range rows {
		withRows[k] = v
	}
	key, row := credentialRow(t, s.snapshot, processID(2), 1002)
	withRows[key] = row
	tierRows := map[string]json.RawMessage{}
	for k, v := range withRows {
		tierRows[k] = v
	}
	key, row = credentialRow(t, s.snapshot, processID(3), 1003)
	withRows[key] = row
	all := map[string]uint64{processID(2): 1}
	for k, v := range exited {
		all[k] = v
	}
	older = olderSnapshot(t, s.snapshot, map[string]uint64{processID(2): 1}, withRows)
	return older, olderSnapshot(t, s.snapshot, all, withRows), olderSnapshot(t, s.snapshot, all, tierRows)
}

// TestMergeStaysWithinOwnerCredit (blocker 3, review round 2): the merged
// owner rewrite must fit the owner's RetainedCredit, measured as
// readdirOwnerFits and checkPlanCredit measure it. With credit for the
// fallback tier but not the full merge, the marker and the newly exited
// process 2's row are merged and live process 3's row is not. With credit
// for less than the fallback, protectSnapshot refuses NoSpace and writes
// nothing.
func TestMergeStaysWithinOwnerCredit(t *testing.T) {
	t.Run("fallback", func(t *testing.T) {
		h, s := newMergeHarness(t)
		older, full, fallback := mergeCase(t, s)
		need := ownerNeed(t, s, fallback)
		if ownerNeed(t, s, full) <= need {
			t.Fatal("fixture: the full merge must need more credit than the fallback")
		}
		setOwnerCredit(t, h, s, need)
		s = readMergeState(t, h)
		mustAllocation(t, protectOlder(h, s, older))
		after := readMergeState(t, h)
		exited, rows := decodedSnapshot(t, after.snapshot)
		if exited[processID(2)] != 1 || rows[processID(2)+":1"] == nil || rows[processID(3)+":1"] != nil || after.version <= s.version || !bytes.Equal(after.owner.BridgeState, after.snapshot) {
			t.Fatalf("over credit for the full merge: exited %v, rows of 2 %v and 3 %v, version %d -> %d", exited, rows[processID(2)+":1"] != nil, rows[processID(3)+":1"] != nil, s.version, after.version)
		}
	})
	t.Run("nothing fits", func(t *testing.T) {
		h, s := newMergeHarness(t)
		older, _, fallback := mergeCase(t, s)
		setOwnerCredit(t, h, s, ownerNeed(t, s, fallback)-1)
		s = readMergeState(t, h)
		if err := protectOlder(h, s, older); !errors.Is(err, fsapi.NoSpace) {
			t.Fatalf("merge over credit: %v, want NoSpace", err)
		}
		if after := readMergeState(t, h); !bytes.Equal(after.snapshot, s.snapshot) || after.version != s.version {
			t.Fatal("a refused merge changed the bucket")
		}
	})
}

// TestExitMarkerOverCreditFailsClosed (blocker 3): the N3 recovery path
// with an owner whose credit cannot take even the fallback tier (the
// resumed exit's marker and its row). The merge refuses NoSpace, so the
// resumed exit's outcome is not recorded: the QUERY answers NO_SPACE, the
// exit stays PENDING with nothing written to the bucket, and its PENDING plan
// keeps holding the session, so the exited process's next CALL is rejected
// WouldBlock and never runs. A retried QUERY refuses the same way; nothing
// frees the owner's credit, so the session has to be ended.
func TestExitMarkerOverCreditFailsClosed(t *testing.T) {
	h, _, exit := pendingExitBehindNewerSnapshot(t)
	s := readMergeState(t, h)
	older, _ := h.stored(exit)
	fallback, ok := mergedSnapshot(s.snapshot, older.BridgeState, false)
	if !ok {
		t.Fatal("fixture: the pending exit has no marker to merge")
	}
	setOwnerCredit(t, h, s, ownerNeed(t, s, fallback)-1)
	s = readMergeState(t, h)
	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := h.send("QUERY", map[string]any{"claim": exit.Claim}); !errors.Is(err, fsapi.NoSpace) {
			t.Fatalf("QUERY %d of the resumed exit: %v, want NoSpace", attempt, err)
		}
		if stored, _ := h.stored(exit); stored.Status != "PENDING" {
			t.Fatalf("QUERY %d: exit %s, want PENDING", attempt, stored.Status)
		}
		if after := readMergeState(t, h); !bytes.Equal(after.snapshot, s.snapshot) || after.version != s.version {
			t.Fatalf("QUERY %d changed the bucket", attempt)
		}
	}
	again := h.callAs(exit.Credentials.Process, 4, "GETATTR", map[string]any{"object": h.rootCapability()})
	if _, err := h.send("ALLOCATE", again); err != nil {
		t.Fatalf("ALLOCATE: %v", err)
	}
	// R34-1: held for the transport retry (WouldBlock, no answer), never a
	// REJECTED "WouldBlock" that the guest returns to user space as EAGAIN.
	if raw, err := h.send("CALL", again); !errors.Is(err, fsapi.WouldBlock) || raw != nil {
		t.Fatalf("CALL by the exited process: %s, %v; want held with WouldBlock", raw, err)
	}
	if stored, _ := h.stored(again); stored.Status == "TERMINAL" {
		t.Fatal("the exited process's CALL ran")
	}
}

// withoutRows is a snapshot with process's credential rows removed.
func withoutRows(t *testing.T, snapshot []byte, process string) []byte {
	t.Helper()
	exited, rows := decodedSnapshot(t, snapshot)
	for key := range rows {
		if p, _, _ := strings.Cut(key, ":"); p == process {
			delete(rows, key)
		}
	}
	return olderSnapshot(t, snapshot, exited, rows)
}

// TestMergeFallbackKeepsClaimsRetirable (review round 2, blocker): the N3
// recovery path, where process 3 registered its row before process 2's
// exit, so the full merge adds two rows (process 2's and live process 3's).
// With the owner's credit set to the fallback tier's need (the markers plus
// the rows of the processes it newly marks exited), the resumed exit ends
// TERMINAL with process 2's row kept and process 3's left out. Process 3's
// claim 3, the resumed exit 4 and a later claim 5 of process 3 then all
// RETIRE, so the claim family's floor keeps moving; and the RETIRE of the
// exit drops process 2's merged row again (rt4 prune). The control runs the
// same with the default credit, where the full merge keeps both rows.
func TestMergeFallbackKeepsClaimsRetirable(t *testing.T) {
	for _, fallback := range []bool{true, false} {
		h, _, exit, live := pendingExitWithLiveRow(t, true)
		if fallback {
			s := readMergeState(t, h)
			older, _ := h.stored(exit)
			full, _ := mergedSnapshot(s.snapshot, older.BridgeState, true)
			tier := withoutRows(t, full, processID(3))
			if ownerNeed(t, s, full) <= ownerNeed(t, s, tier) {
				t.Fatal("fixture: the full merge must need more credit than the fallback")
			}
			setOwnerCredit(t, h, s, ownerNeed(t, s, tier))
		}
		raw, err := h.send("QUERY", map[string]any{"claim": exit.Claim})
		if err != nil || allocationPayload(t, raw)["status"] != "TERMINAL" {
			t.Fatalf("fallback %v: QUERY of the resumed exit: %s %v", fallback, raw, err)
		}
		rows, exited := snapshotState(t, h)
		if exited[processID(2)] == 0 || rows[processID(2)+":1"] == nil || (rows[processID(3)+":1"] != nil) == fallback {
			t.Fatalf("fallback %v: exited %v, row of 2 %v, row of 3 %v", fallback, exited, rows[processID(2)+":1"] != nil, rows[processID(3)+":1"] != nil)
		}
		requireRetirable(t, h, live, exit)
	}
}

// requireRetirable calls live's allocated claim, then RETIREs it, the
// resumed exit and a later claim of live's process, each RETIRED, and
// requires the exited process's rows pruned after its exit's RETIRE.
func requireRetirable(t *testing.T, h *allocationHarness, live, exit guestbridge.Call) {
	t.Helper()
	raw, err := h.send("CALL", live)
	if err != nil || allocationPayload(t, raw)["status"] != "ADMITTED" {
		t.Fatalf("CALL of live claim 3: %s %v", raw, err)
	}
	h.retireOne(live)
	h.retireOne(exit)
	if rows, _ := snapshotState(t, h); rows[processID(2)+":1"] != nil {
		t.Fatal("the exited process's merged row was not pruned at its exit's RETIRE")
	}
	later := h.callAs(processID(3), exit.Claim.Number+1, "GETATTR", map[string]any{"object": h.rootCapability()})
	requireCode(t, h.allocateAndCall(later), "OK")
	h.retireOne(later)
}

// TestMergeNeedsTheOwner (review round 2, N1): a merge whose owner entry
// does not hold the stored snapshot, or whose owner key is missing, refuses
// Stale and writes nothing.
func TestMergeNeedsTheOwner(t *testing.T) {
	for _, missing := range []bool{false, true} {
		h, s := newMergeHarness(t)
		older, _, _ := mergeCase(t, s)
		mustAllocation(t, h.f.provider.db.Update(func(tx *bolt.Tx) error {
			if missing {
				return h.f.provider.bucket(tx, "bridge").Delete([]byte(h.config.Scopes[0].Session + "/owner"))
			}
			owner := s.owner
			owner.BridgeState = older
			return h.f.provider.putClaim(tx, s.ownerKey, owner)
		}))
		if err := protectOlder(h, s, older); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("owner missing %v: merge %v, want Stale", missing, err)
		}
		if after := readMergeState(t, h); !bytes.Equal(after.snapshot, s.snapshot) || after.version != s.version || after.sequence != s.sequence {
			t.Fatalf("owner missing %v: a refused merge changed the bucket", missing)
		}
	}
}
