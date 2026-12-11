//go:build linux || freebsd

package controlledruntime

import (
	"errors"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	"git.buetow.org/homelabfs/internal/viewcontrol"
)

// The live-mode twin of TestExitedLeaseProcessesKeepFamilyRows (task qx4,
// vv4 step S3), on the assembled runtime: real bridge, transport, provider
// and view controller, with the fixture's enrollment signed again with a
// small Bounds.LiveFamilies.

// liveModelFamilies is the twin's LiveFamilies bound (L + 1 = 6 rows). The
// only row m0 keeps for good is the acquisition family of the holder that
// keeps its lease (mount(8) exits and retires its families like any other
// process); the sweep also keeps the session's LastRetire family (rule N),
// and a lease process needs both of its families at once. With 6 rows the
// probe's extra lease process meets the bound at its VIEW_ACQUIRE, right
// after the probed process's last family stopped being LastRetire, so that
// sweep drops both of the probed process's families (see the test).
const liveModelFamilies = 5

// newLiveRecallModel is newRecallModelVirtual on an enrollment with
// LiveFamilies = live.
func newLiveRecallModel(t *testing.T, live int) *recallModel {
	return assembleRecallModelBounds(t, readZQ3Values(t), recallModelLatency(t), 0, true, nil, func(b *viewcontrol.Bounds) { b.LiveFamilies = live })
}

// TestLiveFamiliesDropExitedLeaseProcesses (task qx4): with LiveFamilies =
// L, more than L sequential lease-taking processes run on one session, in
// both orders of exit and view cleanup, and every exchange succeeds, so no
// admission met ErrFamilyBound. Along the way and at the end:
//
//   - number 1 of a dropped family is refused Stale and leaves no family
//     row, no ticket row and no identity charge. It is probed while the
//     bridge still holds the exited process's credential rows (once they are
//     recycled the bridge refuses the credentials itself). The bridge
//     refuses an exited process's VIEW_ACQUIRE as Stale on its own
//     (admitCredentials); the VIEW_RELEASE of the dropped control family is
//     what reaches the controller and its dropped-family gate;
//   - m0 holds at most L + 1 family rows, none with more than its latest
//     receipt, and the first holder's families are gone;
//   - a process that exited while holding a lease is never swept: after all
//     the sweeps its first VIEW_RELEASE is admitted and both its families
//     retire.
func TestLiveFamiliesDropExitedLeaseProcesses(t *testing.T) {
	if testing.Short() {
		t.Skip("assembles the runtime and replays two mount(8)s")
	}
	t.Parallel()
	const processes = 8
	m := newLiveRecallModel(t, liveModelFamilies)
	m.mount(0)
	m.mount(1)
	m.settle()
	mount := m.mounts[0]
	scope := mount.peer.scope

	keeper := m.startLeaseHolder(mount, "lease keeper", true)
	m.retireHolderExit(mount, keeper)
	var previous, probed *leaseHolder
	var blocked []uint64
	holders := m.runLeaseProcesses(mount, processes, func(stage string, h *leaseHolder) {
		// At the views-first holder h after the exit-first holder p: with
		// h's VIEW_RETIREs neither of p's families is LastRetire any more,
		// so the next sweep drops both; one more lease process's
		// VIEW_ACQUIRE makes it. p's credential rows stay until h's exit
		// RETIRE, so the probe still reaches the controller.
		if probed == nil && stage == stageViewsRetired && !h.exitFirst && previous != nil && previous.exitFirst {
			probed = previous
			sweeper := m.startLeaseHolder(mount, "sweeping lease process", false)
			m.retireHolderViews(mount, sweeper)
			blocked = m.requireDroppedRefused(mount, probed)
			m.retireHolderExit(mount, sweeper)
		}
		if stage == stageExitRetired && !h.exitFirst || stage == stageViewsRetired && h.exitFirst {
			previous = h
		}
	})
	if created := len(mount.families); created <= liveModelFamilies+1 {
		t.Fatalf("the workload created only %d families on m0; it must exceed the bound %d", created, liveModelFamilies+1)
	}
	if probed == nil {
		t.Fatal("no exit-first holder was probed")
	}
	m.retireHolderViews(mount, keeper)

	require(t, m.a.Close())
	requireStaleCells(t, filepath.Join(m.directory, "transport"), blocked)
	requireLiveLedgerSwept(t, readViewLedger(t, filepath.Join(m.directory, "controller")), scope.Session, holders[0], probed, processes)
}

// requireLiveLedgerSwept checks the controller ledger after the lease
// workload: m0 within the bound with no tickets or leases, the first holder's
// and the probed holder's family rows dropped, no ticket left by the
// refused numbers 1 and no refused request charged.
func requireLiveLedgerSwept(t *testing.T, ledger viewLedgerRows, session string, first, probed *leaseHolder, processes int) {
	t.Helper()
	got := ledger.sessionFamilies(session)
	if got.Rows > liveModelFamilies+1 || got.Receipts > got.Rows || got.Tickets != 0 || got.Leases != 0 {
		t.Errorf("m0 after %d lease processes: %+v, want at most %d rows, no tickets and no leases", processes+1, got, liveModelFamilies+1)
	}
	if n := ledger.processFamilies(session, first.p.cred.Process); n != 0 {
		t.Errorf("%s keeps %d family rows; the sweep must have dropped them", first.p.name, n)
	}
	if n := ledger.processTickets(session, probed.p.cred.Process); n != 0 {
		t.Errorf("the refused numbers 1 of %s left %d ticket rows", probed.p.name, n)
	}
	if n := ledger.processFamilies(session, probed.p.cred.Process); n != 0 {
		t.Errorf("the refused numbers 1 of %s left %d family rows", probed.p.name, n)
	}
	if ledger.Identities != len(ledger.Tickets) {
		t.Errorf("identity charge %d for %d ticket rows: a refused request was charged", ledger.Identities, len(ledger.Tickets))
	}
}

// requireDroppedRefused sends number 1 of both of h's dropped families
// again, as a guest that ignores its own cap would: the acquisition family's
// VIEW_ACQUIRE and the control family's VIEW_RELEASE of h's released lease,
// and a replay of each family's VIEW_RETIRE through 1 (design 3.5: once its
// family was swept, such a replay is Stale). All must be refused. The mapped transport answers every Execute refusal by
// blocking the cell (the guest reads EIO) and records the refusal's class in
// its ledger; the blocked native cells are returned for requireStaleCells. A
// RETIRED_ID answer would mean the family row was still there. The requests
// go outside the model's family list and reclaim nothing, so the model's own
// lanes are untouched.
func (m *recallModel) requireDroppedRefused(mount *modelMount, h *leaseHolder) (blocked []uint64) {
	m.t.Helper()
	if rows := bridgeProcess(m.t, mount.peer.provider, mount.peer.scope, h.p.cred.Process); rows != (bridgeProcessState{CredentialRows: 1, Exited: true}) {
		m.t.Fatalf("%s before the probe: bridge snapshot %+v, want its credential row and its exit", h.p.name, rows)
	}
	families := m.families[mount.index]
	ticket := func(f viewcontrol.TicketFamily) guestbridge.Ticket {
		return guestbridge.Ticket{Anchor: f.Anchor, Nonce: f.Nonce, Number: 1, Credentials: h.p.cred}
	}
	requests := []struct {
		op    string
		value map[string]any
	}{
		{"VIEW_ACQUIRE", map[string]any{"request": ticket(families.Acquisition), "domain": mount.domain, "access": guestbridge.ViewAccess{Kind: "DOMAIN"}, "mode": "READ", "target": nil}},
		{"VIEW_RELEASE", map[string]any{"request": ticket(families.Control), "lease": *h.lease}},
	}
	for _, kind := range []string{"acquire", "control"} {
		f := mount.familyIndex[h.p.name+"/"+kind]
		replay := map[string]any{"anchor": f.anchor, "nonce": f.nonce, "credentials": f.cred, "through": 1, "result_hashes": []string{ticketID(f.tickets[0])}}
		requests = append(requests, struct {
			op    string
			value map[string]any
		}{"VIEW_RETIRE", replay})
	}
	for _, r := range requests {
		payload, _, _, _, err := mount.peer.mappedExecuteReclaim(r.op, r.value, nil, nil, nil)
		if !errors.Is(err, fsapi.IO) {
			m.t.Errorf("%s number 1 of %s's dropped family: %s, %v, want a blocked cell", r.op, h.p.name, payload, err)
			continue
		}
		blocked = append(blocked, *mount.peer.mappingNativeCell)
	}
	return blocked
}

// requireStaleCells requires every one of cells to be blocked in the closed
// transport's ledger under root with the class STALE: the dropped-family
// gate's refusal, not the bridge's credential check (PERMISSION) or any
// other failure.
func requireStaleCells(t *testing.T, root string, cells []uint64) {
	t.Helper()
	want := map[uint64]bool{}
	for _, c := range cells {
		want[c] = true
	}
	_, err := guestbridge.InspectTransport(root, func(c guestbridge.ProtectedTransportCell) error {
		if !want[c.Header.Cell] {
			return nil
		}
		delete(want, c.Header.Cell)
		if c.JobPhase != "blocked" || c.BlockedError != fsapi.Stale.Error() {
			t.Errorf("probe cell %d: phase %q, class %q, want blocked by %s", c.Header.Cell, c.JobPhase, c.BlockedError, fsapi.Stale.Error())
		}
		return nil
	})
	require(t, err)
	if len(want) != 0 {
		t.Errorf("probe cells %v are not in the transport ledger", want)
	}
}

// processFamilies counts session's family rows that record process (live
// mode writes family.Process).
func (l viewLedgerRows) processFamilies(session, process string) int {
	n := 0
	for _, f := range l.Families {
		if f.Scope != nil && f.Scope.Session == session && f.Process == process {
			n++
		}
	}
	return n
}

// TestManyExitedLeaseProcessesBeyondLiveBound (task qx4, design 5.1): L = 8;
// twenty processes in turn take a lease, release it, retire both families,
// send PROCESS_EXIT and a claim RETIRE, in both orders. All succeed, m0
// never needs more than L + 1 rows, and the bridge recycles credential rows
// as tv4 says (tv4BridgeRows), as in legacy mode.
func TestManyExitedLeaseProcessesBeyondLiveBound(t *testing.T) {
	if testing.Short() {
		t.Skip("assembles the runtime and replays two mount(8)s")
	}
	t.Parallel()
	const live, processes = 8, 20
	m := newLiveRecallModel(t, live)
	m.mount(0)
	m.mount(1)
	m.settle()
	mount := m.mounts[0]
	m.runLeaseProcesses(mount, processes, tv4BridgeRows(t, mount))
	require(t, m.a.Close())
	got := readViewLedger(t, filepath.Join(m.directory, "controller")).sessionFamilies(mount.peer.scope.Session)
	if got.Rows > live+1 || got.Receipts > got.Rows || got.Tickets != 0 || got.Leases != 0 {
		t.Errorf("m0 after %d lease processes (%d families created): %+v, want at most %d rows, no tickets and no leases", processes, len(mount.families), got, live+1)
	}
}

// TestExitMarkerCommittedBeforeReply (task qx4, design 3.3 and 5.1): once
// the guest has read a PROCESS_EXIT's OK reply, the provider's protected
// snapshot already holds the process's Exited marker, and the exit read the
// view controller sweeps by reports it, before any later claim (a RETIRE)
// could write the snapshot again.
func TestExitMarkerCommittedBeforeReply(t *testing.T) {
	if testing.Short() {
		t.Skip("assembles the runtime and replays two mount(8)s")
	}
	t.Parallel()
	m := newLiveRecallModel(t, liveModelFamilies)
	m.mount(0)
	m.mount(1)
	m.settle()
	mount := m.mounts[0]
	p := m.process("exiting child", nil)
	m.begin("PROCESS_EXIT without a RETIRE")
	m.exit(mount, p)
	if got := bridgeProcess(t, mount.peer.provider, mount.peer.scope, p.cred.Process); !got.Exited {
		t.Errorf("after the PROCESS_EXIT reply: bridge snapshot %+v, want the Exited marker", got)
	}
	exited, _, err := mount.peer.provider.ExitedProcesses(t.Context(), mount.peer.scope, 0)
	require(t, err)
	if !exited[p.cred.Process] {
		t.Errorf("after the PROCESS_EXIT reply the exit read lists %v, want %s", exited, p.cred.Process)
	}
}
