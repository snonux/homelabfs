//go:build linux || freebsd

package controlledruntime

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestExitedLeaseHolderViewOpsAfterCredentialPrune (task tv4) runs, in the
// recall workload model, the guest order that the rt4 credential prune did
// not expect: a process's view cleanup arrives after its exit was retired.
//
// The guest sends a lease's VIEW_RELEASE and its families' VIEW_RETIRE with
// the credentials of the process that acquired it (the lease stores its
// issuer), from the mount's cleanup worker, so both can follow the process's
// PROCESS_EXIT; and hfs_retire_shared sends the claim RETIRE before
// hfs_view_retire. A process that holds a lease but no PATH or DESCRIPTION
// grant of its own (it works on an inherited descriptor, or the lease came
// from a page fault) had nothing that kept its credential rows once its
// PROCESS_EXIT claim was retired. Before tv4 that RETIRE dropped the rows
// and the bridge then refused the process's VIEW_RELEASE and VIEW_RETIRE
// Stale by its exited marker: the lease stayed active, its tickets stayed
// charged and their families never reached Floor == High.
//
// Now the view controller's unretired tickets keep the process busy
// (controlledvalidation viewBusy), so the rows stay until the first claim
// RETIRE after the process's last view ticket retired. A process without
// view state is still recycled by the RETIRE of its exit, as before.
func TestExitedLeaseHolderViewOpsAfterCredentialPrune(t *testing.T) {
	if testing.Short() {
		t.Skip("assembles the runtime and replays two mount(8)s")
	}
	t.Parallel()
	m := newRecallModelVirtual(t, readZQ3Values(t), recallModelLatency(t))
	m.mount(0)
	m.mount(1)
	m.settle()
	mount := m.mounts[0]

	m.begin("tv4: a lease holder's exit is retired before its lease is released")
	plain := m.process("plain child", nil)
	child := m.process("inherited-fd child", nil)
	m.enterView(mount)
	lease, acquired := m.lease(mount, child, mount.target)
	if lease == nil {
		t.FailNow()
	}
	m.exit(mount, plain)
	m.exit(mount, child)
	m.retireAllClaims(mount)
	if rows := m.credentialRows(mount, plain); rows != 0 {
		t.Errorf("a process without view state keeps %d credential rows after its exit retired, want 0", rows)
	}
	if rows := m.credentialRows(mount, child); rows != 1 {
		t.Errorf("an exited lease holder has %d credential rows after its exit retired, want 1", rows)
	}

	m.begin("tv4: the exited holder's VIEW_RELEASE and VIEW_RETIREs")
	m.queueRelease(mount, child, *lease, acquired)
	m.settle()
	m.requireRetires(t, "RETIRED")
	for _, kind := range []string{"acquire", "control"} {
		if family := mount.familyIndex[child.name+"/"+kind]; family == nil || family.floor != 1 {
			t.Fatalf("the exited holder's %s family did not retire its ticket: %+v", kind, family)
		}
	}
	if rows := m.credentialRows(mount, child); rows != 1 {
		t.Errorf("the exited holder has %d credential rows before the next claim RETIRE, want 1", rows)
	}

	m.begin("tv4: the next claim RETIRE recycles the holder's rows")
	m.exit(mount, m.process("later child", nil))
	m.retireAllClaims(mount)
	if rows := m.credentialRows(mount, child); rows != 0 {
		t.Errorf("the exited holder keeps %d credential rows after its last view ticket retired, want 0", rows)
	}
}

// exit runs p's PROCESS_EXIT on mount to TERMINAL.
func (m *recallModel) exit(mount *modelMount, p *modelProcess) {
	m.await(m.claim(mount, p, "PROCESS_EXIT", map[string]any{"process": p.cred.Process, "exit_sequence": 1}))
}

// retireAllClaims sends hfs_retire's RETIRE on mount's cleanup worker until
// every claim of the mount is retired. One RETIRE covers only the oldest
// requests that share their credentials, so each process takes its own round.
func (m *recallModel) retireAllClaims(mount *modelMount) {
	m.t.Helper()
	for mount.claimFloor < mount.peer.claims {
		before, phase := mount.claimFloor, m.phase
		mount.jobs = append(mount.jobs, func() *guestWait { return m.retireClaims(mount, phase, "tv4 exit cleanup") })
		m.dispatchCleanup()
		m.settle()
		if mount.claimFloor == before {
			m.t.Fatalf("m%d RETIRE left the claim floor at %d of %d", mount.index, before, mount.peer.claims)
		}
	}
}

// credentialRows counts p's credential rows in the provider's protected
// bridge snapshot of mount's session.
func (m *recallModel) credentialRows(mount *modelMount, p *modelProcess) int {
	m.t.Helper()
	raw, err := mount.peer.provider.Restore(m.t.Context(), mount.peer.scope)
	require(m.t, err)
	var state struct{ Credentials map[string]json.RawMessage }
	require(m.t, json.Unmarshal(raw, &state))
	rows := 0
	for key := range state.Credentials {
		if strings.HasPrefix(key, p.cred.Process+":") {
			rows++
		}
	}
	return rows
}
