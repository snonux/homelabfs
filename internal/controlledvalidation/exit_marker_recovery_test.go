package controlledvalidation

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

// TestExitMarkerCommittedOnRecoveryPath (task vv4, design review note N3):
// a PROCESS_EXIT is left PENDING by an uncertain error after its plan (and
// its proposed bridge snapshot, which holds the Exited marker) was
// protected. A claim RETIRE then prunes an earlier exited process's
// credential rows, which writes a newer snapshot version from the previous
// owner's snapshot. The QUERY that resumes the exit (the bridge's
// recoverValidation: RecoverOutcome, then applyAndRecord) ends TERMINAL OK.
// The protected bucket must then hold the resumed process's marker, and the
// bridge, which restores from that bucket, must still refuse the process.
func TestExitMarkerCommittedOnRecoveryPath(t *testing.T) {
	h, first, exit := pendingExitBehindNewerSnapshot(t)
	resumed := exit.Credentials.Process
	raw, err := h.send("QUERY", map[string]any{"claim": exit.Claim})
	mustAllocation(t, err)
	if status := allocationPayload(t, raw)["status"]; status != "TERMINAL" {
		t.Fatalf("QUERY of the resumed exit: %s", raw)
	}
	if stored, _ := h.stored(exit); stored.Status != "TERMINAL" || stored.Outcome == nil || stored.Outcome.Result.Code != fsapi.OK {
		t.Fatalf("resumed exit did not end TERMINAL OK: %s", stored.Status)
	}
	if _, exited := snapshotState(t, h); exited[resumed] == 0 || exited[first.Credentials.Process] == 0 {
		t.Fatalf("protected snapshot after the resumed exit: exited %v, want both %s and %s", exited, first.Credentials.Process, resumed)
	}
	again := h.callAs(resumed, 4, "GETATTR", map[string]any{"object": h.rootCapability()})
	if _, err := h.send("ALLOCATE", again); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("ALLOCATE by the resumed exited process: %v, want Stale", err)
	}
	// The merged snapshot stays prunable and keeps both markers.
	h.retireOne(exit)
	if _, exited := snapshotState(t, h); exited[resumed] == 0 || exited[first.Credentials.Process] == 0 {
		t.Fatalf("markers after retiring the resumed exit: %v", exited)
	}
}

// pendingExitBehindNewerSnapshot sets up N3: process 2's PROCESS_EXIT is
// left PENDING by an uncertain error after its plan (and its proposed
// snapshot with the Exited marker) was protected, and the claim RETIRE of
// process 1's earlier exit then wrote a newer snapshot version. It returns
// process 1's exit and the pending exit.
func pendingExitBehindNewerSnapshot(t *testing.T) (*allocationHarness, guestbridge.Call, guestbridge.Call) {
	t.Helper()
	h, first, exit, _ := pendingExitWithLiveRow(t, false)
	return h, first, exit
}

// pendingExitWithLiveRow is pendingExitBehindNewerSnapshot, and with live
// set, process 3 first ALLOCATEs claim 3 (registering its credential row)
// between process 1's exit and process 2's, so the pending exit's snapshot
// holds a row of a process that has not exited and that the newer snapshot
// lacks. It returns process 3's allocated, not yet called claim (number 0
// without live).
func pendingExitWithLiveRow(t *testing.T, live bool) (*allocationHarness, guestbridge.Call, guestbridge.Call, guestbridge.Call) {
	t.Helper()
	h := newCredentialRecycleHarness(t)
	requireCode(t, h.allocateAndCall(h.original), "OK")
	h.retireOne(h.original)
	first := h.callAs(processID(1), 2, "PROCESS_EXIT", map[string]any{"process": processID(1), "exit_sequence": uint64(1)})
	requireCode(t, h.allocateAndCall(first), "OK")
	number := uint64(3)
	var other guestbridge.Call
	if live {
		other = h.callAs(processID(3), number, "GETATTR", map[string]any{"object": h.rootCapability()})
		if _, err := h.send("ALLOCATE", other); err != nil {
			t.Fatalf("ALLOCATE of the live process: %v", err)
		}
		number++
	}
	exit := h.callAs(processID(2), number, "PROCESS_EXIT", map[string]any{"process": processID(2), "exit_sequence": uint64(1)})
	if _, err := h.send("ALLOCATE", exit); err != nil {
		t.Fatalf("ALLOCATE: %v", err)
	}
	crash := errors.New("uncertain before the outcome")
	h.f.provider.config.Failpoint = func(name string) error {
		if name == "effect-before-outcome" {
			return crash
		}
		return nil
	}
	if _, err := h.send("CALL", exit); err != nil {
		t.Fatalf("CALL with the failpoint: %v", err)
	}
	h.f.provider.config.Failpoint = nil
	if stored, _ := h.stored(exit); stored.Status != "PENDING" || stored.Plan == nil || stored.SnapshotVersion == 0 {
		t.Fatalf("exit not left PENDING with a protected plan: %+v", stored.Status)
	}
	before := storedSnapshotVersion(t, h)
	h.retireOne(first)
	if after := storedSnapshotVersion(t, h); after <= before {
		t.Fatalf("the RETIRE did not write a newer snapshot (version %d, was %d)", after, before)
	}
	return h, first, exit, other
}

// storedSnapshotVersion reads the <session>/version value of the bucket.
func storedSnapshotVersion(t *testing.T, h *allocationHarness) uint64 {
	t.Helper()
	_, version, err := h.f.provider.ExitedProcesses(t.Context(), h.config.Scopes[0], 0)
	mustAllocation(t, err)
	return version
}

// TestExitedProcessesReadsCommittedSnapshot (task vv4): the exit read is
// empty without a snapshot, names a process once its PROCESS_EXIT is
// TERMINAL on the normal path (applyAndRecord), returns the stored version
// and decodes nothing again for an unchanged version. It answers while
// another goroutine holds a provider write transaction (it takes no lock),
// refuses another scope with Permission, undecodable bytes with Stale and a
// closed provider with Unavailable.
func TestExitedProcessesReadsCommittedSnapshot(t *testing.T) {
	h := newCredentialRecycleHarness(t)
	scope := h.config.Scopes[0]
	if exited, version, err := h.f.provider.ExitedProcesses(t.Context(), scope, 0); err != nil || version != 0 || exited == nil || len(exited) != 0 {
		t.Fatalf("before any snapshot: %v %d %v, want an empty set at version 0", exited, version, err)
	}
	requireCode(t, h.allocateAndCall(h.original), "OK")
	exit := h.callAs(processID(1), 2, "PROCESS_EXIT", map[string]any{"process": processID(1), "exit_sequence": uint64(1)})
	requireCode(t, h.allocateAndCall(exit), "OK")
	exited, version, err := h.f.provider.ExitedProcesses(t.Context(), scope, 0)
	if err != nil || !exited[processID(1)] || len(exited) != 1 || version == 0 {
		t.Fatalf("after the exit: %v %d %v", exited, version, err)
	}
	if again, same, err := h.f.provider.ExitedProcesses(t.Context(), scope, version); err != nil || same != version || again != nil {
		t.Fatalf("unchanged version: %v %d %v, want no set at %d", again, same, err, version)
	}
	requireExitReadDuringUpdate(t, h, version)
	other := scope
	other.Session = id(99).String()
	if _, _, err := h.f.provider.ExitedProcesses(t.Context(), other, 0); !errors.Is(err, fsapi.Permission) {
		t.Fatalf("another scope: %v, want Permission", err)
	}
	mustAllocation(t, h.f.provider.db.Update(func(tx *bolt.Tx) error {
		return h.f.provider.bucket(tx, "bridge").Put([]byte(scope.Session), []byte("not json"))
	}))
	if _, _, err := h.f.provider.ExitedProcesses(t.Context(), scope, 0); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("undecodable snapshot: %v, want Stale", err)
	}
	mustAllocation(t, h.f.provider.Close())
	h.f.provider = nil
	closed := h.config.Claims.(*Provider)
	if _, _, err := closed.ExitedProcesses(t.Context(), scope, 0); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("closed provider: %v, want Unavailable", err)
	}
}

// requireExitReadDuringUpdate holds a provider write transaction open on
// another goroutine and requires the exit read to answer meanwhile.
func requireExitReadDuringUpdate(t *testing.T, h *allocationHarness, version uint64) {
	t.Helper()
	open, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- h.f.provider.updateOpen(func(*bolt.Tx) error {
			close(open)
			<-release
			return nil
		})
	}()
	<-open
	answered := make(chan error, 1)
	go func() {
		_, got, err := h.f.provider.ExitedProcesses(t.Context(), h.config.Scopes[0], 0)
		if err == nil && got != version {
			err = fmt.Errorf("version %d, want %d", got, version)
		}
		answered <- err
	}()
	select {
	case err := <-answered:
		mustAllocation(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the exit read waited for a provider write transaction")
	}
	close(release)
	mustAllocation(t, <-done)
}
