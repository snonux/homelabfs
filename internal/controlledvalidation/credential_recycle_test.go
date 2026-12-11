package controlledvalidation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

// credentialRecycleRevisions is zq3's bridge CredentialRevisions value
// (runtimeprep testdata/zq3-spec.json).
const credentialRecycleRevisions = 128

// anyProcessAttestor admits the harness credentials of any process and
// revision: equal to the template except for those two fields.
type anyProcessAttestor struct {
	template guestbridge.Credentials
	scope    guestbridge.Context
}

func (a anyProcessAttestor) Verify(_ context.Context, scope guestbridge.Context, cred guestbridge.Credentials) error {
	expected := a.template
	expected.Process, expected.Revision = cred.Process, cred.Revision
	if scope != a.scope || !equalJSON(cred, expected) {
		return fsapi.Permission
	}
	return nil
}

// newCredentialRecycleHarness is an allocation harness whose bridge admits
// any process and keeps zq3's 128 credential revisions per session.
func newCredentialRecycleHarness(t *testing.T) *allocationHarness {
	t.Helper()
	return newAllocationHarnessConfig(t, guestbridge.ControlledProtocol(), func(c *guestbridge.Config) {
		original := c.Attestor.(allocationCredentialFacts).original
		c.Attestor = anyProcessAttestor{template: original.expected, scope: original.scope}
		c.MaxCredentialRevisions = credentialRecycleRevisions
	})
}

// callAs derives claim number as process for one intent.
func (h *allocationHarness) callAs(process string, number uint64, opcode string, args any) guestbridge.Call {
	h.f.t.Helper()
	call := h.exitedCall(number, opcode, args)
	call.Credentials.Process = process
	return call
}

// retireOne retires call's family through call's number, which must be the
// only number above the floor, with call's credentials.
func (h *allocationHarness) retireOne(call guestbridge.Call) {
	h.f.t.Helper()
	c := call.Claim
	retire := map[string]any{"realm": c.Realm, "subject": c.Subject, "anchor": c.Anchor, "nonce": c.Nonce, "through": c.Number, "result_hashes": []string{resultID(h.f.t, h, call)}, "credentials": call.Credentials}
	raw, err := h.send("RETIRE", retire)
	if err != nil || allocationPayload(h.f.t, raw)["status"] != "RETIRED" {
		h.f.t.Fatalf("RETIRE %d: %s %v", c.Number, raw, err)
	}
}

// exitAndRetire runs process's PROCESS_EXIT as claim number and retires it.
func (h *allocationHarness) exitAndRetire(process string, number uint64) {
	h.f.t.Helper()
	exit := h.callAs(process, number, "PROCESS_EXIT", map[string]any{"process": process, "exit_sequence": uint64(1)})
	requireCode(h.f.t, h.allocateAndCall(exit), "OK")
	h.retireOne(exit)
}

// snapshotState decodes the provider's protected bridge snapshot.
func snapshotState(t *testing.T, h *allocationHarness) (credentials map[string][]byte, exited map[string]uint64) {
	t.Helper()
	var state struct {
		Credentials map[string][]byte
		Exited      map[string]uint64
	}
	mustAllocation(t, json.Unmarshal(protectedSnapshot(t, h), &state))
	return state.Credentials, state.Exited
}

// TestExitedCredentialsRecycleAtRetirement (rt4): a session admits far more
// than CredentialRevisions (128) distinct processes over its life when they
// exit. Before rt4 every process:revision kept its row for the session, so
// the 128th distinct process got NoSpace at credential admission. Now the
// RETIRE that retires an exited process's last claim drops its rows, in the
// provider's snapshot and in the bridge, while its Exited marker stays.
func TestExitedCredentialsRecycleAtRetirement(t *testing.T) {
	h := newCredentialRecycleHarness(t)
	requireCode(t, h.allocateAndCall(h.original), "OK")
	h.retireOne(h.original)
	const processes = credentialRecycleRevisions + 2
	for n := 1; n <= processes; n++ {
		h.exitAndRetire(processID(n), uint64(n+1))
	}
	credentials, exited := snapshotState(t, h)
	if len(credentials) != 1 || len(exited) != processes {
		t.Fatalf("after %d exits: %d credential rows, %d exited, want 1 and %d", processes, len(credentials), len(exited), processes)
	}
	// The exited marker still refuses the recycled process: a fresh claim and
	// a fresh revision alike.
	again := h.callAs(processID(1), processes+2, "GETATTR", map[string]any{"object": h.rootCapability()})
	if _, err := h.send("ALLOCATE", again); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("ALLOCATE by a recycled exited process: %v", err)
	}
	again.Credentials.Revision = 2
	if _, err := h.send("ALLOCATE", again); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("ALLOCATE of a new revision by a recycled exited process: %v", err)
	}
}

// rootCapability reads the ROOT capability of the harness's first claim.
func (h *allocationHarness) rootCapability() guestbridge.Capability {
	h.f.t.Helper()
	snapshot, _ := snapshotGrants(h)
	for _, g := range snapshot {
		if g.Cap.Kind == "ROOT" {
			return g.Cap
		}
	}
	h.f.t.Fatal("no ROOT grant")
	return guestbridge.Capability{}
}

type snapshotGrant struct {
	Cap      guestbridge.Capability
	Released bool
}

func snapshotGrants(h *allocationHarness) (map[string]snapshotGrant, error) {
	var state struct{ Grants map[string]snapshotGrant }
	err := json.Unmarshal(protectedSnapshot(h.f.t, h), &state)
	return state.Grants, err
}

// TestExitedCredentialsKeptWhileUsable (rt4): an exited process's rows stay
// while anything can still use them: a live grant bound to them (its
// exited cleanup FORGET/DESCRIPTION_RELEASE) or an unretired claim of the
// process (RETIRE and GAP_RESOLVE need the exact retained bytes). They go
// at the RETIRE that ends the last such use.
func TestExitedCredentialsKeptWhileUsable(t *testing.T) {
	h := newCredentialRecycleHarness(t)
	root := h.allocateAndCall(h.original)
	requireCode(t, root, "OK")
	h.retireOne(h.original)
	owner := processID(1)
	flags := map[string]any{"access": "READWRITE", "append": false, "create": true, "exclusive": true, "sync": "ORDINARY", "truncate": false}
	create := h.callAs(owner, 2, "CREATE", map[string]any{"parent": root.Capabilities[0], "name": "66", "mode": 0600, "umask": 0, "flags": flags})
	created := h.allocateAndCall(create)
	requireCode(t, created, "OK")
	h.retireOne(create)
	exit := h.callAs(owner, 3, "PROCESS_EXIT", map[string]any{"process": owner, "exit_sequence": uint64(1)})
	requireCode(t, h.allocateAndCall(exit), "OK")
	requireRows(t, h, owner, 1, "exit not yet retired")
	h.retireOne(exit)
	requireRows(t, h, owner, 1, "live grants bound to the rows")
	forget := h.callAs(owner, 4, "FORGET", map[string]any{"object": created.Capabilities[0], "count": 1})
	requireCode(t, h.allocateAndCall(forget), "OK")
	h.retireOne(forget)
	requireRows(t, h, owner, 1, "a live DESCRIPTION grant bound to the rows")
	release := h.callAs(owner, 5, "DESCRIPTION_RELEASE", map[string]any{"description": created.Capabilities[1], "release_sequence": 1})
	requireCode(t, h.allocateAndCall(release), "OK")
	requireRows(t, h, owner, 1, "the release not yet retired")
	h.retireOne(release)
	requireRows(t, h, owner, 0, "every use ended")
}

// requireRows requires process to hold want credential rows in the
// provider's snapshot.
func requireRows(t *testing.T, h *allocationHarness, process string, want int, why string) {
	t.Helper()
	credentials, _ := snapshotState(t, h)
	got := 0
	for key := range credentials {
		if len(key) > len(process) && key[:len(process)+1] == process+":" {
			got++
		}
	}
	if got != want {
		t.Fatalf("%s: process has %d credential rows, want %d", why, got, want)
	}
}

// TestRestoreAfterExitedCredentialDrop (rt4, and jt4's review gap): a bridge
// row saved before the RETIRE that dropped an exited process's credential
// rows (a crash between the provider commit and the bridge persist) and the
// row saved after it both restore; a row with an extra credential row of a
// process that was not recycled, or missing a live process's row, does not.
// The recycled process's RETIRE retry returns the same receipt and changes
// nothing; its RETIRE of another process's claim retires nothing.
func TestRestoreAfterExitedCredentialDrop(t *testing.T) {
	h := newCredentialRecycleHarness(t)
	requireCode(t, h.allocateAndCall(h.original), "OK")
	h.retireOne(h.original)
	process := processID(1)
	exit := h.callAs(process, 2, "PROCESS_EXIT", map[string]any{"process": process, "exit_sequence": uint64(1)})
	requireCode(t, h.allocateAndCall(exit), "OK")
	before := protectedSnapshot(t, h)
	h.retireOne(exit)
	after := protectedSnapshot(t, h)
	requireRows(t, h, process, 0, "after the exit retired")
	h.retireOne(exit)
	if replayed := protectedSnapshot(t, h); !equalJSON(json.RawMessage(replayed), json.RawMessage(after)) {
		t.Fatal("a RETIRE replay changed the recycled snapshot")
	}
	// A recycled process's RETIRE that is not a replay retires nothing: the
	// next claim belongs to another process.
	next := h.exitedCall(3, "GETATTR", map[string]any{"object": h.rootCapability()})
	requireCode(t, h.allocateAndCall(next), "OK")
	c := next.Claim
	foreign := map[string]any{"realm": c.Realm, "subject": c.Subject, "anchor": c.Anchor, "nonce": c.Nonce, "through": c.Number, "result_hashes": []string{resultID(t, h, next)}, "credentials": exit.Credentials}
	if raw, err := h.send("RETIRE", foreign); err == nil && allocationPayload(t, raw)["status"] == "RETIRED" {
		t.Fatalf("a recycled process retired another process's claim: %s", raw)
	}
	after = protectedSnapshot(t, h)
	mustAllocation(t, h.f.provider.Close())
	h.f.provider = nil
	h.f.open()
	scope := h.config.Scopes[0]
	var owner struct{ Controller fsapi.UUID }
	mustAllocation(t, json.Unmarshal(after, &owner))
	for name, row := range map[string][]byte{"pre-drop row": before, "dropped row": after} {
		if err := h.f.provider.CheckRestoredBridge(t.Context(), scope, owner.Controller, row); err != nil {
			t.Fatalf("%s refused: %v", name, err)
		}
	}
	extra := withCredentialRow(t, after, processID(2)+":1")
	if err := h.f.provider.CheckRestoredBridge(t.Context(), scope, owner.Controller, extra); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("row with a live process's extra credential restored: %v", err)
	}
	missing := withoutCredentialRows(t, after)
	if err := h.f.provider.CheckRestoredBridge(t.Context(), scope, owner.Controller, missing); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("row missing a live process's credential restored: %v", err)
	}
}

// TestRecycledRetireFreshRevisionStale (8u4): after the RETIRE that recycled
// an exited process's rows, a RETIRE carrying a fresh revision of that process
// is refused STALE ("any fresh credential revision refuses STALE",
// Retained-9p-controlled.md), not BLOCKED or Permission, and so is any other
// RETIRE of the process the provider holds no receipt for. The exact retry of
// the recycling RETIRE still returns its protected receipt.
func TestRecycledRetireFreshRevisionStale(t *testing.T) {
	h := newCredentialRecycleHarness(t)
	requireCode(t, h.allocateAndCall(h.original), "OK")
	h.retireOne(h.original)
	process := processID(1)
	exit := h.callAs(process, 2, "PROCESS_EXIT", map[string]any{"process": process, "exit_sequence": uint64(1)})
	requireCode(t, h.allocateAndCall(exit), "OK")
	c := exit.Claim
	retire := map[string]any{"realm": c.Realm, "subject": c.Subject, "anchor": c.Anchor, "nonce": c.Nonce, "through": c.Number, "result_hashes": []string{resultID(t, h, exit)}, "credentials": exit.Credentials}
	receipt, err := h.send("RETIRE", retire)
	if err != nil || allocationPayload(t, receipt)["status"] != "RETIRED" {
		t.Fatalf("RETIRE: %s %v", receipt, err)
	}
	requireRows(t, h, process, 0, "after the exit retired")
	fresh := exit.Credentials
	fresh.Revision = 2
	retire["credentials"] = fresh
	if raw, err := h.send("RETIRE", retire); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("RETIRE with a fresh revision of a recycled process: %s %v, want STALE", raw, err)
	}
	retire["credentials"] = exit.Credentials
	retire["through"] = c.Number + 1
	if raw, err := h.send("RETIRE", retire); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("unprotected RETIRE of a recycled process: %s %v, want STALE", raw, err)
	}
	retire["through"] = c.Number
	replayed, err := h.send("RETIRE", retire)
	// The envelopes differ (cell); the receipt payload is pinned byte for byte.
	if err != nil || !bytes.Equal(rawPayload(t, replayed), rawPayload(t, receipt)) {
		t.Fatalf("RETIRE replay: %s %v, want %s", replayed, err, receipt)
	}
}

// TestBusyProcessesKeepUnretiredUses (8u4) pins the keep conditions of
// busyProcesses on seeded ledger records: an exited process stays busy, so
// PruneExitedCredentials keeps its rows, while a dirty earmark it wrote (the
// DRAIN_WRITE case, busyEarmarks) or a claim of it in a family other than the
// one being retired is unretired. Retiring that number's own family through
// it frees the process. Seeded records cannot run DRAIN_WRITE itself; the
// C/Go dirty test covers that path.
func TestBusyProcessesKeepUnretiredUses(t *testing.T) {
	for _, name := range []string{"dirty-earmark", "other-family-claim"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			b := f.binding("DRAIN_WRITE", map[string]any{})
			c := b.Call.Claim
			process := b.Call.Credentials.Process
			mustAllocation(t, f.provider.db.Update(func(tx *bolt.Tx) error {
				if err := f.provider.putPrincipal(tx, c, principal{High: c.Number, Floor: c.Number - 1}); err != nil {
					return err
				}
				if name == "other-family-claim" {
					return f.provider.putClaim(tx, claimKey(c), entry{Version: ledgerVersion, Claim: c, Binding: b, Status: "TERMINAL", Result: json.RawMessage(`{"publication":null}`)})
				}
				// Only the earmark carries the process: drop the claim entry
				// the fixture reserved.
				if err := f.provider.deleteClaim(tx, claimKey(c)); err != nil {
					return err
				}
				n := guestbridge.ClaimNumber{Realm: c.Realm, Subject: c.Subject, Anchor: c.Anchor, Nonce: c.Nonce, Number: c.Number}
				return put(f.provider.bucket(tx, "earmarks"), claimKey(c), Earmark{Scope: b.Context, Number: n, Credentials: b.Call.Credentials, Bound: &b.Call})
			}))
			other := c
			other.Nonce = id(77).String()
			for _, retiring := range []struct {
				claim guestbridge.Claim
				busy  bool
			}{{other, true}, {c, false}} {
				var busy map[string]bool
				mustAllocation(t, f.provider.db.View(func(tx *bolt.Tx) error {
					var err error
					busy, err = f.provider.busyProcesses(tx, retiring.claim, c.Number)
					return err
				}))
				if busy[process] != retiring.busy {
					t.Fatalf("retiring nonce %s through %d: process busy=%t, want %t", retiring.claim.Nonce, c.Number, busy[process], retiring.busy)
				}
			}
		})
	}
}

// viewHolders is an Admission that answers ViewProcesses from a fixed set.
// The tests bind it only around a RETIRE, so Admit is never asked.
type viewHolders struct {
	busy  map[string]bool
	err   error
	calls int
}

func (v *viewHolders) Admit(context.Context, guestbridge.Binding) (Admitted, error) {
	return nil, fsapi.Permission
}

func (v *viewHolders) ViewProcesses(context.Context, guestbridge.Context) (map[string]bool, error) {
	v.calls++
	return v.busy, v.err
}

// TestExitedCredentialsKeptWhileViewState (tv4): an exited process that the
// view controller still lists (an unretired view ticket or open reservation)
// keeps its credential rows through the RETIRE of its exit, so the bridge can
// still admit its VIEW_RELEASE and VIEW_RETIRE. A process without view state
// is recycled by that RETIRE as before. A controller that cannot answer keeps
// every exited process's rows, and the first RETIRE after the view state
// ended drops them all. The controller is not asked while no exited process
// would be recycled.
func TestExitedCredentialsKeptWhileViewState(t *testing.T) {
	h := newCredentialRecycleHarness(t)
	holder, plain, unknown, last := processID(1), processID(2), processID(3), processID(4)
	views := &viewHolders{busy: map[string]bool{holder: true}}
	exitAndRetire := func(process string, number uint64) {
		t.Helper()
		exit := h.callAs(process, number, "PROCESS_EXIT", map[string]any{"process": process, "exit_sequence": uint64(1)})
		requireCode(t, h.allocateAndCall(exit), "OK")
		h.f.provider.admission = views
		defer func() { h.f.provider.admission = nil }()
		h.retireOne(exit)
	}
	requireCode(t, h.allocateAndCall(h.original), "OK")
	h.f.provider.admission = views
	h.retireOne(h.original)
	h.f.provider.admission = nil
	if views.calls != 0 {
		t.Fatalf("the controller was asked %d times by a RETIRE with no exited process", views.calls)
	}
	exitAndRetire(holder, 2)
	requireRows(t, h, holder, 1, "the holder's exit retired while it has view state")
	exitAndRetire(plain, 3)
	requireRows(t, h, plain, 0, "a process without view state")
	requireRows(t, h, holder, 1, "another process's RETIRE while the holder has view state")
	views.busy, views.err = nil, fsapi.Unavailable
	exitAndRetire(unknown, 4)
	requireRows(t, h, unknown, 1, "the controller could not answer")
	requireRows(t, h, holder, 1, "the controller could not answer")
	views.err = nil
	exitAndRetire(last, 5)
	for _, process := range []string{holder, unknown, last} {
		requireRows(t, h, process, 0, "the first RETIRE after the view state ended")
	}
	if views.calls != 4 {
		t.Fatalf("the controller was asked %d times by 4 RETIREs with an exited process, want 4", views.calls)
	}
}

// rawPayload returns a reply envelope's payload bytes as sent.
func rawPayload(t *testing.T, raw []byte) []byte {
	t.Helper()
	var envelope struct{ Payload json.RawMessage }
	mustAllocation(t, json.Unmarshal(raw, &envelope))
	return envelope.Payload
}

func withCredentialRow(t *testing.T, snapshot []byte, key string) []byte {
	t.Helper()
	var state map[string]any
	mustAllocation(t, json.Unmarshal(snapshot, &state))
	state["Credentials"].(map[string]any)[key] = []byte(fmt.Sprintf("%q", key))
	raw, err := json.Marshal(state)
	mustAllocation(t, err)
	return raw
}

func withoutCredentialRows(t *testing.T, snapshot []byte) []byte {
	t.Helper()
	var state map[string]any
	mustAllocation(t, json.Unmarshal(snapshot, &state))
	state["Credentials"] = map[string]any{}
	raw, err := json.Marshal(state)
	mustAllocation(t, err)
	return raw
}
