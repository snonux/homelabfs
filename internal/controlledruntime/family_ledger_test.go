//go:build linux || freebsd

package controlledruntime

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/controlledvalidation"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	"git.buetow.org/homelabfs/internal/viewcontrol"
	bolt "go.etcd.io/bbolt"
)

// Host-side inspection for the family retirement tests (task ox4, step S1 of
// docs/design/vv4-family-retirement.md). Both the recall workload model
// (recall_workload_families_test.go) and the controlled_received harness
// (tools/integration/linux9p/tests/controlled_received/host_test.go.txt, which
// run.py overlays into this package) read the host's end state through these
// helpers, so the two sides assert the same thing.

// TestRigAttestorAdmitsAddedProcesses pins the rig's own rule for further
// guest processes (sourceRig.admitProcesses): the attestor admits exactly
// the added sets, in an enrolled scope, and nothing near them. The
// controlled_received harness relies on it (its process-families scenario),
// and a rig that admitted anything would let a wrong guest capture pass.
func TestRigAttestorAdmitsAddedProcesses(t *testing.T) {
	scope, other := guestbridge.Context{Session: testUUID(1).String()}, guestbridge.Context{Session: testUUID(2).String()}
	r := &sourceRig{t: t, processes: &processCredentials{}, credentials: guestbridge.Credentials{FSUID: 1000, FSGID: 1001, Groups: []uint32{200}, Process: testUUID(63).String(), Revision: 1, UserNamespace: testUUID(64).String()}}
	attestor := newGuestCredentialsSetPrimitive([]guestbridge.Context{scope}, []guestbridge.Credentials{r.credentials})
	attestor.processes = r.processes
	refused := func(what string, in guestbridge.Context, c guestbridge.Credentials) {
		t.Helper()
		if err := attestor.Verify(t.Context(), in, c); err != fsapi.Permission {
			t.Fatalf("%s: %v, want Permission", what, err)
		}
	}
	first := r.credentials
	first.Process = processUUID(0).String()
	refused("a process not added yet", scope, first)
	sets := r.admitProcesses(3)
	seen := map[string]bool{r.credentials.Process: true}
	for n, set := range sets {
		if seen[set.Process] {
			t.Fatalf("process %d repeats id %s", n, set.Process)
		}
		seen[set.Process] = true
		require(t, attestor.Verify(t.Context(), scope, set))
		refused("an added process in a scope that is not enrolled", other, set)
		set.Revision = 2
		refused("an added process at another revision", scope, set)
	}
	if !sameJSON(sets[0], first) {
		t.Fatalf("first added set %+v, want the fixture's identity under the first process id %+v", sets[0], first)
	}
	unknown := r.credentials
	unknown.Process = processUUID(3).String()
	refused("a process that was not added", scope, unknown)
	require(t, attestor.Verify(t.Context(), scope, r.credentials))
}

// viewLedgerRows is the part of the view controller's protected ledger the
// family retirement tests read: the family rows with their latest receipts,
// and the rows that keep a process's view state (tickets, leases).
type viewLedgerRows struct {
	Families map[string]struct {
		High, Floor uint64
		Scope       *guestbridge.Context
		Receipt     string
		Process     string // live mode only (task vv4 S2)
	}
	Retirements map[string]json.RawMessage
	Tickets     map[string]struct {
		Scope   guestbridge.Context
		Request guestbridge.Ticket
	}
	Leases map[string]struct{ Lease guestbridge.ViewLease }
	// Identities is the controller's charge for the ticket rows it keeps.
	Identities int
}

// readViewLedger decodes the committed ledger of a CLOSED view controller
// whose Config.Directory was directory. The controller holds its bbolt file
// exclusively while it is open and exports no family reader, so a test closes
// it first (Controller.Close and Assembly.Close may be called again by the
// test's cleanup). Opening read-only fails within a second if it is still
// open. S3 of the design needs a live reader for "rows never exceed the
// bound"; that is product code and not part of S1.
func readViewLedger(t *testing.T, directory string) viewLedgerRows {
	t.Helper()
	db, err := bolt.Open(filepath.Join(directory, "viewcontrol-v1.db"), 0600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		t.Fatalf("view controller ledger (is the controller closed?): %v", err)
	}
	defer func() { require(t, db.Close()) }()
	var rows viewLedgerRows
	require(t, db.View(func(tx *bolt.Tx) error {
		return json.Unmarshal(tx.Bucket([]byte(viewcontrol.EnrollmentVersion)).Get([]byte("state")), &rows)
	}))
	return rows
}

// sessionFamilies summarizes the family rows of one session.
type sessionFamilies struct {
	// Rows counts the session's family rows; Retired those with a floor at
	// their last number (Floor == High, High > 0); Receipts those whose
	// latest VIEW_RETIRE receipt is still stored.
	Rows, Retired, Receipts int
	// Tickets and Leases count the session's remaining ticket and lease rows.
	Tickets, Leases int
}

// sessionFamilies counts session's rows in the ledger.
func (l viewLedgerRows) sessionFamilies(session string) sessionFamilies {
	var s sessionFamilies
	for _, f := range l.Families {
		if f.Scope == nil || f.Scope.Session != session {
			continue
		}
		s.Rows++
		if f.High > 0 && f.Floor == f.High {
			s.Retired++
		}
		if _, kept := l.Retirements[f.Receipt]; kept && f.Receipt != "" {
			s.Receipts++
		}
	}
	for _, ticket := range l.Tickets {
		if ticket.Scope.Session == session {
			s.Tickets++
		}
	}
	for _, lease := range l.Leases {
		if lease.Lease.Scope.Session == session {
			s.Leases++
		}
	}
	return s
}

// processTickets counts the ticket rows of process in session.
func (l viewLedgerRows) processTickets(session, process string) int {
	n := 0
	for _, ticket := range l.Tickets {
		if ticket.Scope.Session == session && ticket.Request.Credentials.Process == process {
			n++
		}
	}
	return n
}

// bridgeProcessState is what the provider's protected bridge snapshot of one
// session says about a guest process: its credential rows (rt4 prunes them,
// tv4 keeps them while the process has view state) and whether its
// PROCESS_EXIT was applied (the Exited marker, which is never removed and
// which the design's sweep will read).
type bridgeProcessState struct {
	CredentialRows int
	Exited         bool
}

// bridgeProcess reads process's state from provider's committed snapshot of
// scope. No snapshot yet reads as no rows and not exited. Only a claim
// operation (ALLOCATE, CALL, QUERY, RETIRE) writes the snapshot: the row of a
// process that has sent view operations only is in the bridge's memory and
// not in these bytes yet.
func bridgeProcess(t *testing.T, provider *controlledvalidation.Provider, scope guestbridge.Context, process string) bridgeProcessState {
	t.Helper()
	raw, err := provider.Restore(t.Context(), scope)
	require(t, err)
	var snapshot struct {
		Credentials map[string]json.RawMessage
		Exited      map[string]uint64
	}
	if len(raw) > 0 {
		require(t, json.Unmarshal(raw, &snapshot))
	}
	var state bridgeProcessState
	for key := range snapshot.Credentials {
		if strings.HasPrefix(key, process+":") {
			state.CredentialRows++
		}
	}
	_, state.Exited = snapshot.Exited[process]
	return state
}
