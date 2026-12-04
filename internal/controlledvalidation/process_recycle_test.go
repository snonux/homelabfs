package controlledvalidation

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

// processRecycleClaims is zq3's provider Claims value (runtimeprep
// testdata/zq3-spec.json), which also caps the processes bucket.
const processRecycleClaims = 128

// newProcessFixture reopens the fixture's provider with MaxClaims set to
// claims, the bound both the claim window and the lock-owner table use.
func newProcessFixture(t *testing.T, claims int) *fixture {
	t.Helper()
	f := newFixture(t)
	if err := f.provider.Close(); err != nil {
		t.Fatal(err)
	}
	f.provider = nil
	f.pc.MaxClaims = claims
	f.open()
	return f
}

func processID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

// processBinding allocates and reserves op with args as a call of process.
func processBinding(f *fixture, process, op string, args any) guestbridge.Binding {
	f.t.Helper()
	b := f.newBinding(op, args, false)
	b.Call.Credentials.Process = process
	raw, err := canonicalCall(b.Call)
	if err != nil {
		f.t.Fatal(err)
	}
	b.Canonical = raw
	state, err := f.provider.Reserve(f.t.Context(), b)
	if err != nil {
		f.t.Fatal(err)
	}
	return state.Binding
}

// runProcessCommand executes c for b through the private (validation) path,
// so the claim ends TERMINAL with a protected result.
func runProcessCommand(f *fixture, b guestbridge.Binding, c fsapi.Command) guestbridge.Outcome {
	f.t.Helper()
	out, err := f.provider.ExecuteValidation(f.t.Context(), b, func(cut guestbridge.Captured) (guestbridge.Prepared, error) {
		return cut.Prepare(f.t.Context(), b, c)
	}, protect)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func exitProcess(f *fixture, process string) (guestbridge.Binding, guestbridge.Outcome) {
	f.t.Helper()
	b := processBinding(f, process, "PROCESS_EXIT", map[string]any{"process": process, "exit_sequence": 1})
	return b, runProcessCommand(f, b, command(f, fsapi.ProcessExit))
}

// retireThrough retires b's family through b's number, which must be the
// only number above the floor.
func retireThrough(f *fixture, b guestbridge.Binding) {
	f.t.Helper()
	var e entry
	if err := f.provider.db.View(func(tx *bolt.Tx) error { var err error; e, _, err = f.provider.load(tx, b.Call.Claim); return err }); err != nil {
		f.t.Fatal(err)
	}
	var result struct{ ID string }
	if err := json.Unmarshal(e.Result, &result); err != nil {
		f.t.Fatal(err)
	}
	claim := b.Call.Claim
	raw, err := json.Marshal(map[string]any{"realm": claim.Realm, "subject": claim.Subject, "anchor": claim.Anchor, "nonce": claim.Nonce, "through": claim.Number, "result_hashes": []string{result.ID}})
	if err != nil {
		f.t.Fatal(err)
	}
	reply, err := f.provider.Retire(f.t.Context(), b.Context, raw)
	var status struct{ Status string }
	if err != nil || json.Unmarshal(reply, &status) != nil || status.Status != "RETIRED" {
		f.t.Fatalf("retire %d: %s %v", claim.Number, reply, err)
	}
}

// processTokens reads the processes bucket: process to lock-owner token.
func processTokens(f *fixture) map[string]uint64 {
	f.t.Helper()
	out := map[string]uint64{}
	if err := f.provider.db.View(func(tx *bolt.Tx) error {
		return f.provider.bucket(tx, "processes").ForEach(func(key, value []byte) error {
			out[string(key)] = binary.BigEndian.Uint64(value)
			return nil
		})
	}); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func requireOutcome(t *testing.T, what string, out guestbridge.Outcome, code fsapi.Errno) {
	t.Helper()
	if out.Result.Code != code {
		t.Fatalf("%s: code %v, want %v", what, out.Result.Code, code)
	}
}

// TestProcessExitRecyclesLockOwner (jt4): at zq3's Claims (128), 129
// distinct processes exit one after another, each claim retired before the
// next. Before jt4 the processes bucket kept every exited process forever,
// so the 129th PROCESS_EXIT got NoSpace and the guest blocked the mount. A
// completed PROCESS_EXIT now drops its own entry, so the table holds only
// processes that have not exited yet.
func TestProcessExitRecyclesLockOwner(t *testing.T) {
	f := newProcessFixture(t, processRecycleClaims)
	for n := 1; n <= processRecycleClaims+1; n++ {
		b, out := exitProcess(f, processID(n))
		requireOutcome(t, fmt.Sprintf("PROCESS_EXIT of process %d", n), out, fsapi.OK)
		retireThrough(f, b)
	}
	if tokens := processTokens(f); len(tokens) != 0 {
		t.Fatalf("every process exited, but the table still holds %d entries", len(tokens))
	}
}

// TestProcessLockOwnerStableUntilExit: a process that only closed keeps its
// token, its later PROCESS_EXIT uses that same token (the plan protected for
// it names the owner), and only then is the entry dropped. A token is never
// handed to a second live process; a freed token is reused.
func TestProcessLockOwnerStableUntilExit(t *testing.T) {
	f := newFixture(t)
	created := runProcessCommand(f, processBinding(f, processID(1), "CREATE", map[string]any{}), createCommand(f, "file"))
	requireOutcome(t, "CREATE", created, fsapi.OK)
	closeCommand := command(f, fsapi.DescriptorClose)
	closeCommand.Object, closeCommand.Handle = created.Result.Attr.Object, created.Result.Handle
	for _, n := range []int{1, 2} {
		b := processBinding(f, processID(n), "DESCRIPTION_CLOSE", map[string]any{"process": processID(n), "close_sequence": 1})
		requireOutcome(t, "DESCRIPTION_CLOSE", runProcessCommand(f, b, closeCommand), fsapi.OK)
	}
	before := processTokens(f)
	if len(before) != 2 || before[processID(1)] == before[processID(2)] {
		t.Fatalf("two live closing processes share or lack tokens: %v", before)
	}
	b, out := exitProcess(f, processID(1))
	requireOutcome(t, "PROCESS_EXIT", out, fsapi.OK)
	if owner := storedPlanOwner(f, b); owner != before[processID(1)] {
		t.Fatalf("exit used token %d, the process's close used %d", owner, before[processID(1)])
	}
	after := processTokens(f)
	if len(after) != 1 || after[processID(2)] != before[processID(2)] {
		t.Fatalf("exit of process 1 changed the live entries: %v -> %v", before, after)
	}
	b3 := processBinding(f, processID(3), "DESCRIPTION_CLOSE", map[string]any{"process": processID(3), "close_sequence": 1})
	requireOutcome(t, "DESCRIPTION_CLOSE", runProcessCommand(f, b3, closeCommand), fsapi.OK)
	if got := processTokens(f)[processID(3)]; got != before[processID(1)] {
		t.Fatalf("new process got token %d, want the freed %d", got, before[processID(1)])
	}
}

func storedPlanOwner(f *fixture, b guestbridge.Binding) uint64 {
	f.t.Helper()
	var e entry
	if err := f.provider.db.View(func(tx *bolt.Tx) error { var err error; e, _, err = f.provider.load(tx, b.Call.Claim); return err }); err != nil {
		f.t.Fatal(err)
	}
	if e.Plan == nil {
		f.t.Fatal("claim has no protected plan")
	}
	return e.Plan.Command.Lock.Owner.Token
}

// TestProcessExitReplayAfterRecycleKeepsAnswer: a replay of a completed
// PROCESS_EXIT whose entry was already dropped, and whose token another
// process now holds, returns the protected outcome without preparing again,
// before and after a provider restart, and leaves the other process's entry
// alone.
func TestProcessExitReplayAfterRecycleKeepsAnswer(t *testing.T) {
	f := newFixture(t)
	b, out := exitProcess(f, processID(1))
	requireOutcome(t, "PROCESS_EXIT", out, fsapi.OK)
	token := storedPlanOwner(f, b)
	stopProcessExitBeforeEffect(f, processID(2))
	if got := processTokens(f)[processID(2)]; got != token {
		t.Fatalf("second process got token %d, want the freed %d", got, token)
	}
	replay := func(stage string) {
		t.Helper()
		again, err := f.provider.ExecuteValidation(t.Context(), b, func(guestbridge.Captured) (guestbridge.Prepared, error) {
			t.Errorf("%s: replay prepared again", stage)
			return guestbridge.Prepared{}, fsapi.Stale
		}, protect)
		if err != nil || !equalJSON(again, out) {
			t.Fatalf("%s: replay %+v %v, want %+v", stage, again, err, out)
		}
		if got := processTokens(f); len(got) != 1 || got[processID(2)] != token {
			t.Fatalf("%s: replay touched the live entry: %v", stage, got)
		}
	}
	replay("live")
	if err := f.provider.Close(); err != nil {
		t.Fatal(err)
	}
	f.provider = nil
	f.open()
	replay("restarted")
}

// stopProcessExitBeforeEffect prepares and protects process's PROCESS_EXIT
// but stops at the plan-protected failpoint, before the effect, so the
// process has not exited and its entry stays live.
func stopProcessExitBeforeEffect(f *fixture, process string) {
	f.t.Helper()
	b := processBinding(f, process, "PROCESS_EXIT", map[string]any{"process": process, "exit_sequence": 1})
	stop := errors.New("stop before the effect")
	f.provider.config.Failpoint = func(name string) error {
		if name == "plan-protected" {
			return stop
		}
		return nil
	}
	defer func() { f.provider.config.Failpoint = nil }()
	c := command(f, fsapi.ProcessExit)
	if _, err := f.provider.ExecuteValidation(f.t.Context(), b, func(cut guestbridge.Captured) (guestbridge.Prepared, error) {
		return cut.Prepare(f.t.Context(), b, c)
	}, protect); !errors.Is(err, stop) {
		f.t.Fatalf("failpoint: %v", err)
	}
}

// TestFailedProcessExitKeepsLockOwner: a PROCESS_EXIT whose plan fails (here
// Stale, an owner from a foreign serving generation) did not exit the
// process, so its entry and token stay, also once the claim retires. The
// live-entry bound (MaxClaims) still refuses a new process with NoSpace while
// every slot is held, and an exit frees a slot for it.
func TestFailedProcessExitKeepsLockOwner(t *testing.T) {
	f := newProcessFixture(t, 4)
	foreign := command(f, fsapi.ProcessExit)
	foreign.Generation = id(99)
	b := processBinding(f, processID(1), "PROCESS_EXIT", map[string]any{"process": processID(1), "exit_sequence": 1})
	requireOutcome(t, "foreign-generation PROCESS_EXIT", runProcessCommand(f, b, foreign), fsapi.Stale)
	retireThrough(f, b)
	if tokens := processTokens(f); len(tokens) != 1 || tokens[processID(1)] == 0 {
		t.Fatalf("failed exit dropped or lost the entry: %v", tokens)
	}
	create := processBinding(f, processID(1), "CREATE", map[string]any{})
	created := runProcessCommand(f, create, createCommand(f, "file"))
	requireOutcome(t, "CREATE", created, fsapi.OK)
	retireThrough(f, create)
	closeCommand := command(f, fsapi.DescriptorClose)
	closeCommand.Object, closeCommand.Handle = created.Result.Attr.Object, created.Result.Handle
	for n := 2; n <= 4; n++ {
		b := processBinding(f, processID(n), "DESCRIPTION_CLOSE", map[string]any{"process": processID(n), "close_sequence": 1})
		requireOutcome(t, "DESCRIPTION_CLOSE", runProcessCommand(f, b, closeCommand), fsapi.OK)
		retireThrough(f, b)
	}
	if tokens := processTokens(f); len(tokens) != 4 {
		t.Fatalf("want 4 live entries, got %v", tokens)
	}
	full, out := exitProcess(f, processID(5))
	requireOutcome(t, "PROCESS_EXIT with a full table", out, fsapi.NoSpace)
	retireThrough(f, full)
	b, out = exitProcess(f, processID(2))
	requireOutcome(t, "PROCESS_EXIT of a live process", out, fsapi.OK)
	retireThrough(f, b)
	_, out = exitProcess(f, processID(5))
	requireOutcome(t, "PROCESS_EXIT after a slot was freed", out, fsapi.OK)
	if tokens := processTokens(f); len(tokens) != 3 || tokens[processID(2)] != 0 || tokens[processID(5)] != 0 {
		t.Fatalf("want processes 1, 3 and 4 left, got %v", tokens)
	}
}

// processCred is the fixture's credential (newBinding) of another process,
// as the harness attestor admits it.
func processCred(process string) guestbridge.Credentials {
	return guestbridge.Credentials{FSUID: 1000, FSGID: 1001, Groups: []uint32{200}, Process: process, Revision: 1, IDMapHash: hash([]byte("map")), UserNamespace: id(64).String()}
}

// requireRefused sends op as cred and requires it refused: REJECTED at CALL
// or a terminal non-OK result.
func (h *bridgeHarness) requireRefused(what string, cred guestbridge.Credentials, op string, args any) {
	h.f.t.Helper()
	b := h.f.newBinding(op, args, false)
	b.Call.Credentials = cred
	if reply := h.send("CALL", b.Call); bytes.Contains(reply, []byte(`"status":"REJECTED"`)) {
		return
	}
	if r := h.query(b); r.Code == "OK" {
		h.f.t.Fatalf("%s accepted: %+v", what, r)
	}
}

// TestBridgeExitDropsCloseSequences (jt4): CloseSequences holds one entry per
// (description, process) that closed, bounded by MaxCredentialRevisions (2
// here). A completed PROCESS_EXIT ends every later DESCRIPTION_CLOSE of that
// process (the bridge's Exited marker refuses it STALE), so the exit drops
// that process's entries. Before jt4 they stayed until the description's
// release retired, so a live process's first close of another description
// got NoSpace. The exited process's own later close stays refused, and the
// live process's recorded sequence still refuses a replay.
func TestBridgeExitDropsCloseSequences(t *testing.T) {
	h := newBridgeHarnessRevisions(t, 0, 2)
	other := id(67).String()
	_, created := h.create()
	requireCode(t, created, "OK")
	path, first := created.Capabilities[0], created.Capabilities[1]
	closeArgs := func(description guestbridge.Capability, process string, sequence uint64) map[string]any {
		return map[string]any{"description": description, "process": process, "close_sequence": sequence}
	}
	owner, live := processCred(h.process), processCred(other)
	requireCode(t, h.callAs(owner, "DESCRIPTION_CLOSE", closeArgs(first, h.process, 1)), "OK")
	requireCode(t, h.callAs(live, "DESCRIPTION_CLOSE", closeArgs(first, other, 1)), "OK")
	requireCode(t, h.callAs(owner, "PROCESS_EXIT", map[string]any{"process": h.process, "exit_sequence": 1}), "OK")
	opened := h.callAs(live, "OPEN", map[string]any{"object": path, "flags": map[string]any{"access": "READ", "append": false, "create": false, "exclusive": false, "sync": "ORDINARY", "truncate": false}})
	requireCode(t, opened, "OK")
	second := opened.Capabilities[0]
	requireCode(t, h.callAs(live, "DESCRIPTION_CLOSE", closeArgs(second, other, 1)), "OK")
	h.requireRefused("a close by the exited process", owner, "DESCRIPTION_CLOSE", closeArgs(first, h.process, 2))
	h.requireRefused("a stale close sequence of a live process", live, "DESCRIPTION_CLOSE", closeArgs(first, other, 1))
}
