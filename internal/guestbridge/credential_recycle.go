package guestbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Exited credential recycling (task rt4).
//
// A session keeps one Credentials row per process:revision, at most
// MaxCredentialRevisions (128 in zq3). Before rt4 rows were never dropped, so
// about the 128th distinct process revision of a session got NoSpace at
// credential admission, however many of those processes had exited.
//
// Rule. The rows of a process are dropped once it has exited and nothing can
// use them any more. The specs list every use of an exited issuer's retained
// credential bytes (Retained-9p-protocol.md, Retained-9p-controlled.md):
//   - FORGET count=1 or final DESCRIPTION_RELEASE "as cleanup", only by "the
//     exact retained original credential bytes/revision whose hash bound the
//     still-live grant" (originalCleanup): kept while a live PATH or
//     DESCRIPTION grant's credential_hash is one of the rows (ROOT and
//     DOMAIN grants cannot be closed that way and keep nothing);
//   - GAP_RESOLVE and RETIRE "may use an already retained exact original
//     credential snapshot after PROCESS_EXIT solely to close those protected
//     numbers/floors", an unsent CALL of an allocated cleanup, the
//     continuation of a RESERVED claim, and DRAIN_WRITE of a dirty earmark
//     the process wrote while live: kept while any unretired claim or
//     earmark carries the process's credentials. Only the provider knows
//     that, so it supplies busy;
//   - VIEW_RELEASE, VIEW_RETIRE, DIRTY_FREEZE, VIEW_QUERY and VIEW_CANCEL,
//     which exchangeView admits for an exited issuer against its retained
//     row, and which the guest sends with the credentials of the process
//     that issued the lease or ticket, also after that process exited: kept
//     while the view controller holds an unretired view ticket (every active
//     lease has one) or an open reservation of the process. The provider
//     asks its controller, so busy covers this too (tv4; rt4 missed it and
//     an exited lease holder without a grant of its own got Stale).
//
// "Every other exited-issuer ALLOCATE ... and any fresh credential revision,
// refuses STALE", and the exited marker is never removed ("never removes the
// exited marker or revives a process"). With the rows gone, admitCredentials
// still refuses every revision of the process STALE by that marker, which is
// all the rows guarded: "the same process/revision cannot name different
// bytes" cannot be violated by a process that can no longer be admitted.
// Retired claims never need the rows: a CALL replay compares the claim's
// protected binding bytes, and a retired number answers RETIRED_ID.
//
// Where. The provider drops the rows in the RETIRE transaction that retires
// the process's last claim, together with the grant tombstones it prunes
// (PruneRetiredGrants), so the protected snapshot changes exactly once and a
// RETIRE replay (which returns its receipt first) changes nothing. The bridge
// then reloads the snapshot (Service.retire). An exit's own snapshot always
// holds at least the row its PROCESS_EXIT was admitted with, so an exited
// process with no row in a snapshot is exactly a recycled one
// (recycledProcesses); restoreValidation does not merge the bridge's older
// copies of its rows back, and the provider's restore check drops them from a
// bridge row saved before the prune (RecycledCredentials).

// PruneExitedCredentials removes from snapshot the credential rows of every
// exited process that busy does not name and that no live PATH or
// DESCRIPTION grant binds (ROOT and DOMAIN grants keep no rows). It
// returns the re-encoded snapshot and the number of rows removed (0 leaves
// snapshot untouched).
func PruneExitedCredentials(scope Context, snapshot json.RawMessage, busy func(process string) bool) (json.RawMessage, int, error) {
	var state validationSnapshot
	if json.Unmarshal(snapshot, &state) != nil || state.CapabilityLifetimes != 2 || state.Context != scope {
		return nil, 0, fsapi.Stale
	}
	pruned := pruneExitedRows(state.Credentials, state.Exited, state.Grants, busy)
	if pruned == 0 {
		return snapshot, 0, nil
	}
	raw, err := json.Marshal(state)
	return raw, pruned, err
}

// pruneExitedRows deletes the droppable rows (see PruneExitedCredentials) and
// returns how many it deleted.
func pruneExitedRows(credentials map[string][]byte, exited map[string]uint64, grants map[string]*grant, busy func(string) bool) int {
	bound := map[string]bool{}
	for _, g := range grants {
		// Only a live PATH or DESCRIPTION grant can still be closed by its
		// exited issuer (originalCleanup). ROOT and DOMAIN grants are never
		// closed by FORGET or DESCRIPTION_RELEASE, and no other check reads
		// a grant's issuer row, so they keep nothing.
		if g != nil && !g.Released && (g.Cap.Kind == "PATH" || g.Cap.Kind == "DESCRIPTION") {
			bound[g.Cap.CredentialHash] = true
		}
	}
	kept := map[string]bool{}
	for key, raw := range credentials {
		if bound[digest(raw)] {
			kept[credentialProcess(key)] = true
		}
	}
	pruned := 0
	for key := range credentials {
		process := credentialProcess(key)
		if _, dead := exited[process]; dead && !kept[process] && !busy(process) {
			delete(credentials, key)
			pruned++
		}
	}
	return pruned
}

// credentialProcess is the process of a Credentials key "process:revision".
func credentialProcess(key string) string {
	process, _, _ := strings.Cut(key, ":")
	return process
}

// recycledProcesses lists the exited processes that hold no credential row:
// their rows were dropped by PruneExitedCredentials.
func recycledProcesses(credentials map[string][]byte, exited map[string]uint64) map[string]bool {
	recycled := make(map[string]bool, len(exited))
	for process := range exited {
		recycled[process] = true
	}
	for key := range credentials {
		delete(recycled, credentialProcess(key))
	}
	return recycled
}

// mergeCredentials adds to the restored snapshot rows the bridge's own rows
// that are not in it yet (admitted after the snapshot was taken), except the
// rows of processes the snapshot recycled. A row naming different bytes for
// the same key is Stale.
//
// A recycled process cannot have a row the snapshot is missing for another
// reason: a new row is admitted only while the bridge has no Exited marker
// for its process, and every snapshot taken after the bridge learnt of the
// exit copies the bridge's rows. (A new revision admitted at ALLOCATE between
// the exit's snapshot copy and its reload would belong to an unretired claim,
// which keeps the process busy, so the provider does not recycle it.)
func mergeCredentials(restored map[string][]byte, exited map[string]uint64, current map[string][]byte) (map[string][]byte, error) {
	recycled := recycledProcesses(restored, exited)
	for key, value := range current {
		if old, ok := restored[key]; ok && !bytes.Equal(old, value) {
			return nil, fsapi.Stale
		}
		if recycled[credentialProcess(key)] {
			continue
		}
		if restored == nil {
			restored = make(map[string][]byte)
		}
		restored[key] = bytes.Clone(value)
	}
	return restored, nil
}

// retirementCredentials checks a RETIRE's credentials. A recycled process's
// RETIRE (its rows are gone) is still attested but not admitted, and it is
// accepted only as the retry of a RETIRE the provider already holds a
// receipt for ("the exact extended request is the protected retirement retry
// key"), which must still return that receipt. Any other RETIRE of a
// recycled process, a fresh revision included, refuses STALE, as admission
// would by the exited marker: RETIRE "cannot admit a fresh revision" and
// "any fresh credential revision refuses STALE" (Retained-9p-controlled.md).
// It could not retire anything anyway: the process has no unretired number
// or earmark left (that is why it was recycled) and a floor never moves
// back. (rt4 passed every recycled RETIRE on unadmitted, so a fresh revision
// answered BLOCKED or Permission instead of STALE; 8u4.) Every other RETIRE
// admits its credentials as before.
func (s *Service) retirementCredentials(ctx context.Context, c Context, cred Credentials, provider ControlledRetirement, raw json.RawMessage) error {
	s.mu.Lock()
	ss := s.sessions[c.Session]
	_, recycled := ss.Exited[cred.Process]
	for key := range ss.Credentials {
		recycled = recycled && credentialProcess(key) != cred.Process
	}
	s.mu.Unlock()
	if !recycled {
		return s.credentials(ctx, c, cred, true)
	}
	if err := s.config.Attestor.Verify(ctx, c, cred); err != nil {
		return err
	}
	replay, err := provider.HasRetirementReceipt(ctx, c, raw)
	if err != nil {
		return err
	}
	if !replay {
		return fsapi.Stale
	}
	return nil
}

// RecycledCredentials returns the Credentials of a persisted bridge session
// row without the rows of processes that the protected snapshot recycled, so
// a row saved before the pruning RETIRE's bridge persist compares equal.
// Every other row, and every row of a process the snapshot did not recycle,
// is kept, so a missing, extra or changed row still differs.
func RecycledCredentials(row, snapshot json.RawMessage) (json.RawMessage, error) {
	var saved, state struct {
		Credentials map[string][]byte
		Exited      map[string]uint64
	}
	if err := json.Unmarshal(snapshot, &saved); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(row, &state); err != nil {
		return nil, err
	}
	recycled := recycledProcesses(saved.Credentials, saved.Exited)
	for key := range state.Credentials {
		if recycled[credentialProcess(key)] {
			delete(state.Credentials, key)
		}
	}
	return json.Marshal(state.Credentials)
}
