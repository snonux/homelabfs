//go:build linux || freebsd

package controlledruntime

import (
	"fmt"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Lease-taking processes that come and go, in the recall workload model
// (task ox4, step S1 of docs/design/vv4-family-retirement.md).
//
// A process that takes a lease creates two view ticket families on the host,
// one per lane. The design lets the host drop them once the process exited
// and has no view state left. Before that change can be tested, something has
// to drive whole process lifetimes against the real bridge, controller and
// provider and say what the host keeps today. runLeaseProcesses is that
// driver; TestExitedLeaseProcessesKeepFamilyRows pins today's (legacy) end
// state. Step S3 reuses the driver with a signed LiveFamilies bound.

// leaseHolder is one process of runLeaseProcesses.
type leaseHolder struct {
	p *modelProcess
	// exitFirst says in which order the process's two ends reached the
	// host (see runLeaseProcesses).
	exitFirst bool
	lease     *guestbridge.ViewLease
	acquired  *ticketRec
}

// Stages of a leaseHolder's life that runLeaseProcesses reports.
const (
	// stageExitRetired: the PROCESS_EXIT is TERMINAL and a claim RETIRE
	// covered it.
	stageExitRetired = "exit retired"
	// stageViewsRetired: the lease is RELEASED and the VIEW_RETIREs of both
	// families answered RETIRED.
	stageViewsRetired = "views retired"
)

// runLeaseProcesses runs k new processes on mount, one after another. Each
// takes one DOMAIN READ lease of the installed view (an observation lease:
// its release needs no recall, je4) and goes through both ends of its life:
//
//   - views: the mount's cleanup worker sends the lease's VIEW_RELEASE and,
//     once RELEASED, the VIEW_RETIRE of the process's acquisition and control
//     family (hfs_mmap_cleanup);
//   - exit: PROCESS_EXIT, then the claim RETIRE that covers it.
//
// Processes with an even index end their views first, as an lstat child
// does. Those with an odd index exit first, so their view cleanup arrives
// with the credentials of a process whose exit is already retired (tv4's
// order: a lease held on an inherited descriptor or taken by a page fault).
// observe, when not nil, runs after each stage, so a test can read what the
// host keeps at that point. Every exchange must end in time and every
// VIEW_RETIRE must answer RETIRED at the family's one ticket.
func (m *recallModel) runLeaseProcesses(mount *modelMount, k int, observe func(stage string, h *leaseHolder)) []*leaseHolder {
	m.t.Helper()
	holders := make([]*leaseHolder, 0, k)
	for i := range k {
		h := m.startLeaseHolder(mount, fmt.Sprintf("lease process %d", i), i%2 == 1)
		ends := []func(*modelMount, *leaseHolder){m.retireHolderViews, m.retireHolderExit}
		stages := []string{stageViewsRetired, stageExitRetired}
		if h.exitFirst {
			ends[0], ends[1] = ends[1], ends[0]
			stages[0], stages[1] = stages[1], stages[0]
		}
		for n, end := range ends {
			end(mount, h)
			if observe != nil {
				observe(stages[n], h)
			}
		}
		holders = append(holders, h)
	}
	return holders
}

// startLeaseHolder starts a process and takes its lease.
func (m *recallModel) startLeaseHolder(mount *modelMount, name string, exitFirst bool) *leaseHolder {
	m.t.Helper()
	m.begin(name + ": VIEW_ACQUIRE")
	h := &leaseHolder{p: m.process(name, nil), exitFirst: exitFirst}
	m.enterView(mount)
	h.lease, h.acquired = m.lease(mount, h.p, mount.target)
	if h.lease == nil {
		m.t.Fatalf("%s: lease refused", name)
	}
	return h
}

// retireHolderViews releases h's lease on the cleanup worker and requires
// both of its families to retire their one ticket.
func (m *recallModel) retireHolderViews(mount *modelMount, h *leaseHolder) {
	m.t.Helper()
	m.begin(h.p.name + ": VIEW_RELEASE and VIEW_RETIREs")
	m.queueRelease(mount, h.p, *h.lease, h.acquired)
	m.settle()
	m.requireRetires(m.t, "RETIRED")
	for _, kind := range []string{"acquire", "control"} {
		if family := mount.familyIndex[h.p.name+"/"+kind]; family == nil || family.floor != 1 {
			m.t.Fatalf("%s: the %s family did not retire its ticket: %+v", h.p.name, kind, family)
		}
	}
}

// retireHolderExit runs h's PROCESS_EXIT and the claim RETIREs that cover it.
func (m *recallModel) retireHolderExit(mount *modelMount, h *leaseHolder) {
	m.t.Helper()
	m.begin(h.p.name + ": PROCESS_EXIT and RETIRE")
	m.exit(mount, h.p)
	m.retireAllClaims(mount)
}

// TestExitedLeaseProcessesKeepFamilyRows (task ox4) pins what the host keeps
// today of lease-taking processes that have exited, on the assembled runtime
// (real bridge, transport, provider and view controller):
//
//   - a process's credential rows go only once it has no view ticket left
//     (tv4): at the RETIRE of its own exit if its views were retired first,
//     else at the first claim RETIRE after its last VIEW_RETIRE;
//   - its Exited marker stays in the provider's bridge snapshot;
//   - the view controller lists it no longer and keeps no ticket or lease
//     row of it;
//   - **its two family rows stay, each retired (Floor == High) and with its
//     latest receipt.** Nothing deletes a family row today, so a session's
//     rows only grow (the lifetime bound of 4096). This is the baseline that
//     host-side family retirement changes for an enrollment with a
//     LiveFamilies bound; without one it must keep holding.
func TestExitedLeaseProcessesKeepFamilyRows(t *testing.T) {
	if testing.Short() {
		t.Skip("assembles the runtime and replays two mount(8)s")
	}
	t.Parallel()
	const processes = 6
	m := newRecallModelVirtual(t, readZQ3Values(t), recallModelLatency(t))
	m.mount(0)
	m.mount(1)
	m.settle()
	mount := m.mounts[0]
	scope := mount.peer.scope
	bridge := func(p *modelProcess) bridgeProcessState {
		return bridgeProcess(t, mount.peer.provider, scope, p.cred.Process)
	}

	holders := m.runLeaseProcesses(mount, processes, tv4BridgeRows(t, mount))

	m.begin("the next claim RETIRE recycles the last exit-first holder's rows")
	m.exit(mount, m.process("later child", nil))
	m.retireAllClaims(mount)
	listed, err := m.a.Controller.ViewProcesses(t.Context(), scope)
	require(t, err)
	for _, h := range holders {
		if got, want := bridge(h.p), (bridgeProcessState{Exited: true}); got != want {
			t.Errorf("%s at the end: bridge snapshot %+v, want %+v", h.p.name, got, want)
		}
		if listed[h.p.cred.Process] {
			t.Errorf("%s still has view state on the host", h.p.name)
		}
	}

	// The family rows, from the committed ledger (readViewLedger needs the
	// controller closed; the cleanup's second Close is a no-op).
	require(t, m.a.Close())
	ledger := readViewLedger(t, filepath.Join(m.directory, "controller"))
	for _, h := range holders {
		if n := ledger.processTickets(scope.Session, h.p.cred.Process); n != 0 {
			t.Errorf("%s keeps %d ticket rows", h.p.name, n)
		}
	}
	// The model's own family list is the guest's: mount(8)'s two families and
	// two per holder. Every one of them was retired through its last number.
	rows := len(mount.families)
	if rows != 2+2*processes {
		t.Fatalf("the model created %d families on m0, want %d", rows, 2+2*processes)
	}
	want := sessionFamilies{Rows: rows, Retired: rows, Receipts: rows}
	if got := ledger.sessionFamilies(scope.Session); got != want {
		t.Errorf("m0's rows after %d exited lease processes: %+v, want %+v (legacy mode keeps every family row)", processes, got, want)
	}
}

// tv4BridgeRows returns runLeaseProcesses' observe function that checks
// tv4's rule on mount's bridge snapshot at every stage: a process's
// credential rows go with the exit's RETIRE only if the process has no view
// ticket then, and no VIEW_RETIRE drops them; its Exited marker stays.
func tv4BridgeRows(t *testing.T, mount *modelMount) func(string, *leaseHolder) {
	return func(stage string, h *leaseHolder) {
		want := bridgeProcessState{CredentialRows: 1, Exited: stage == stageExitRetired || h.exitFirst}
		got := bridgeProcess(t, mount.peer.provider, mount.peer.scope, h.p.cred.Process)
		if !h.exitFirst {
			// Views first: the exit's own RETIRE finds no view ticket and
			// recycles the rows. Before the exit the process has sent no
			// claim, and only a claim operation writes the provider's
			// snapshot, so its row is not in the committed bytes yet: the
			// count says nothing at that stage.
			want.CredentialRows = 0
			if stage == stageViewsRetired {
				got.CredentialRows = 0
			}
		}
		if got != want {
			t.Errorf("%s (exit first %v) at %q: bridge snapshot %+v, want %+v", h.p.name, h.exitFirst, stage, got, want)
		}
	}
}
