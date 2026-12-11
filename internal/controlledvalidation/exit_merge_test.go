package controlledvalidation

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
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
		s.ownerKey = bytes.Clone(bucket.Get([]byte(session + "/owner")))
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
// process 2 and its credential row, which only the full merge carries.
func mergeCase(t *testing.T, s mergeState) (older, full, markersOnly []byte) {
	t.Helper()
	exited, rows := decodedSnapshot(t, s.snapshot)
	markers := map[string]uint64{processID(2): 1}
	withRows := map[string]json.RawMessage{}
	for k, v := range rows {
		withRows[k] = v
	}
	key, row := credentialRow(t, s.snapshot, processID(2), 1002)
	withRows[key] = row
	all := map[string]uint64{processID(2): 1}
	for k, v := range exited {
		all[k] = v
	}
	return olderSnapshot(t, s.snapshot, markers, withRows), olderSnapshot(t, s.snapshot, all, withRows), olderSnapshot(t, s.snapshot, all, rows)
}

// TestMergeStaysWithinOwnerCredit (blocker 3): the merged owner rewrite
// must fit the owner's RetainedCredit, measured as readdirOwnerFits and
// checkPlanCredit measure it. With credit for the markers but not for the
// resumed process's row, only the marker is merged. With credit for less
// than the markers, protectSnapshot refuses NoSpace and writes nothing.
func TestMergeStaysWithinOwnerCredit(t *testing.T) {
	t.Run("markers only", func(t *testing.T) {
		h, s := newMergeHarness(t)
		older, full, markersOnly := mergeCase(t, s)
		need := ownerNeed(t, s, markersOnly)
		if ownerNeed(t, s, full) <= need {
			t.Fatal("fixture: the full merge must need more credit than the markers")
		}
		setOwnerCredit(t, h, s, need)
		s = readMergeState(t, h)
		mustAllocation(t, protectOlder(h, s, older))
		after := readMergeState(t, h)
		exited, rows := decodedSnapshot(t, after.snapshot)
		if exited[processID(2)] != 1 || rows[processID(2)+":1"] != nil || after.version <= s.version || !bytes.Equal(after.owner.BridgeState, after.snapshot) {
			t.Fatalf("over credit for the row: exited %v, row merged %v, version %d -> %d", exited, rows[processID(2)+":1"] != nil, s.version, after.version)
		}
	})
	t.Run("nothing fits", func(t *testing.T) {
		h, s := newMergeHarness(t)
		older, _, markersOnly := mergeCase(t, s)
		setOwnerCredit(t, h, s, ownerNeed(t, s, markersOnly)-1)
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
// with an owner whose credit cannot take even the resumed exit's marker.
// The merge refuses NoSpace, so the resumed exit's outcome is not recorded:
// the QUERY answers NO_SPACE, the exit stays PENDING with nothing written to
// the bucket, and its PENDING plan keeps holding the session, so the exited
// process's next CALL is rejected WouldBlock and never runs. A retried QUERY
// refuses the same way.
func TestExitMarkerOverCreditFailsClosed(t *testing.T) {
	h, _, exit := pendingExitBehindNewerSnapshot(t)
	s := readMergeState(t, h)
	older, _ := h.stored(exit)
	markersOnly, ok := mergedSnapshot(s.snapshot, older.BridgeState, false)
	if !ok {
		t.Fatal("fixture: the pending exit has no marker to merge")
	}
	setOwnerCredit(t, h, s, ownerNeed(t, s, markersOnly)-1)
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
	raw, err := h.send("CALL", again)
	mustAllocation(t, err)
	if payload := allocationPayload(t, raw); payload["status"] != "REJECTED" || payload["code"] != "WouldBlock" {
		t.Fatalf("CALL by the exited process: %s, want REJECTED WouldBlock", raw)
	}
	if stored, _ := h.stored(again); stored.Status == "TERMINAL" {
		t.Fatal("the exited process's CALL ran")
	}
}
