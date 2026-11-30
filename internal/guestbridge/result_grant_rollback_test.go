package guestbridge

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/snonux/homelabfs/internal/fsapi"
)

// 8q4: result() runs on the live session's grant table outside private
// validation (finalizeResult), so a refusal returned after it issued grants
// must not leave them behind. These tests drive result() on the fixture's
// live session into each refusal that used to follow an issue and assert the
// grant table is unchanged; the last one pins the successful-path grants.

// rollbackFixture is a hello'd bridge with the root's PATH capability.
type rollbackFixture struct {
	*bridgeFixture
	cred    Credentials
	rootCap Capability
	dir     fsapi.Attr
}

func newRollbackFixture(t *testing.T) rollbackFixture {
	t.Helper()
	f := newBridge(t)
	f.hello(t)
	cred := f.cred()
	_, root := f.call(t, cred, "ROOT", map[string]any{})
	dir := fsapi.Attr{Object: f.root, Kind: fsapi.Directory, UID: 1000, GID: 777, Mode: 0777, Nlink: 2, Revision: 1}
	return rollbackFixture{bridgeFixture: f, cred: cred, rootCap: capabilityAt(t, root, 0), dir: dir}
}

// binding builds a live-session binding for op with args.
func (f rollbackFixture) binding(t *testing.T, op string, args map[string]any) Binding {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return Binding{Context: f.c, Call: Call{Claim: Claim{Number: 99}, Credentials: f.cred, Intent: Intent{Opcode: op, Args: raw}}}
}

// grants counts the live session's grant rows, tombstones included.
func (f rollbackFixture) grants() int {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	return len(f.s.sessions[f.c.Session].Grants)
}

// limitLive lets exactly n more live grants be issued, so the next issue
// after them fails NoSpace.
func (f rollbackFixture) limitLive(n int) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	f.s.config.MaxCapabilities = liveGrants(f.s.sessions[f.c.Session].Grants) + n
}

// readdirPage is a valid two-entry READDIR page of the root.
func (f rollbackFixture) readdirPage(names ...string) Outcome {
	out := Outcome{Result: fsapi.Result{Code: fsapi.OK, Attr: &f.dir}, Publication: json.RawMessage("null")}
	for i, name := range names {
		object := fsapi.ObjectID{Home: f.file.Home, Allocation: uid(byte(90 + i))}
		out.Result.Entries = append(out.Result.Entries, fsapi.DirEntry{Name: name, Object: object, Revision: 1, Kind: fsapi.Regular})
		out.EntryAttributes = append(out.EntryAttributes, fsapi.Attr{Object: object, Kind: fsapi.Regular, Mode: 0644, Nlink: 1, Revision: 1})
	}
	return out
}

// createArgs names a new file under the root, opened read-write.
func (f rollbackFixture) createArgs() map[string]any {
	return map[string]any{"parent": f.rootCap, "name": hex.EncodeToString([]byte("new")), "mode": 0o644, "umask": 0, "flags": fdAttrCreate}
}

// created is a CREATE outcome for a new regular file with handle.
func (f rollbackFixture) created(handle fsapi.OpenHandle) Outcome {
	attr := fsapi.Attr{Object: fsapi.ObjectID{Home: f.file.Home, Allocation: uid(80)}, Kind: fsapi.Regular, UID: 1000, GID: 777, Mode: 0644, Nlink: 1, Revision: 1}
	return Outcome{Result: fsapi.Result{Code: fsapi.OK, Attr: &attr, Handle: handle}, EntryRevision: 1, Publication: json.RawMessage("null")}
}

// refuseUnchanged runs result() and asserts it fails with want and leaves the
// grant table as it found it.
func (f rollbackFixture) refuseUnchanged(t *testing.T, name string, b Binding, out Outcome, want error) {
	t.Helper()
	before := f.grants()
	_, err := f.s.result(t.Context(), b, out)
	if !errors.Is(err, want) {
		t.Errorf("%s: got %v, want %v", name, err, want)
	}
	if after := f.grants(); after != before {
		t.Errorf("%s: refusal changed the grant table from %d to %d", name, before, after)
	}
}

// TestResultCapacityRefusalLeavesNoGrant is place 1: the capacity check
// refuses after ROOT (ROOT and DOMAIN), LOOKUP (PATH) or READDIR (entry
// PATHs) already issued grants.
func TestResultCapacityRefusalLeavesNoGrant(t *testing.T) {
	f := newRollbackFixture(t)
	bad := &fsapi.Capacity{Objects: 1, ObjectsFree: 2, Bytes: 1, BytesFree: 1}
	root := Outcome{Result: fsapi.Result{Code: fsapi.OK, Attr: &f.dir, Capacity: bad}, Publication: json.RawMessage("null")}
	f.refuseUnchanged(t, "ROOT", f.binding(t, "ROOT", map[string]any{}), root, fsapi.IO)
	lookup := f.created(0)
	lookup.Result.Capacity = bad
	f.refuseUnchanged(t, "LOOKUP", f.binding(t, "LOOKUP", map[string]any{"parent": f.rootCap, "name": hex.EncodeToString([]byte("new"))}), lookup, fsapi.IO)
	page := f.readdirPage("a", "b")
	page.Result.Capacity = bad
	f.refuseUnchanged(t, "READDIR", f.binding(t, "READDIR", map[string]any{"object": f.rootCap, "after": "", "revision": 0, "limit": 256}), page, fsapi.IO)
}

// TestReaddirIssueErrorLeavesNoEntryGrant is place 2: issue fails at entry
// 1 (its ancestry names exceed 16 KiB), after entry 0's grant was issued.
func TestReaddirIssueErrorLeavesNoEntryGrant(t *testing.T) {
	f := newRollbackFixture(t)
	page := f.readdirPage("a", strings.Repeat("b", 16385))
	f.refuseUnchanged(t, "long name", f.binding(t, "READDIR", map[string]any{"object": f.rootCap, "after": "", "revision": 0, "limit": 256}), page, fsapi.NameTooLong)
}

// TestCreateRefusalAfterPathLeavesNoGrant is place 3: CREATE's OPEN checks
// and its DESCRIPTION issue run after its PATH grant was issued. ROOT's
// DOMAIN issue after its ROOT grant is the same shape.
func TestCreateRefusalAfterPathLeavesNoGrant(t *testing.T) {
	f := newRollbackFixture(t)
	create := f.binding(t, "CREATE", f.createArgs())
	f.refuseUnchanged(t, "CREATE without handle", create, f.created(0), fsapi.IO)
	f.limitLive(1)
	f.refuseUnchanged(t, "CREATE description NoSpace", create, f.created(7), fsapi.NoSpace)
	f.limitLive(1)
	root := Outcome{Result: fsapi.Result{Code: fsapi.OK, Attr: &f.dir}, Publication: json.RawMessage("null")}
	f.refuseUnchanged(t, "ROOT domain NoSpace", f.binding(t, "ROOT", map[string]any{}), root, fsapi.NoSpace)
}

// TestResultSuccessStillIssuesGrants is the negative case: successful CREATE
// and READDIR calls keep issuing their grants, in order, and keep them.
func TestResultSuccessStillIssuesGrants(t *testing.T) {
	f := newRollbackFixture(t)
	before := f.grants()
	raw, err := f.s.result(t.Context(), f.binding(t, "CREATE", f.createArgs()), f.created(7))
	if err != nil {
		t.Fatalf("CREATE: %v", err)
	}
	var r map[string]any
	if err = json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	if path, description := capabilityAt(t, r, 0), capabilityAt(t, r, 1); path.Kind != "PATH" || description.Kind != "DESCRIPTION" || description.Rights != 35 {
		t.Fatalf("CREATE capabilities %v, %v: want PATH then read-write DESCRIPTION", path, description)
	}
	if after := f.grants(); after != before+2 {
		t.Fatalf("CREATE grew the grant table from %d to %d, want +2", before, after)
	}
	before = f.grants()
	if _, err = f.s.result(t.Context(), f.binding(t, "READDIR", map[string]any{"object": f.rootCap, "after": "", "revision": 0, "limit": 256}), f.readdirPage("a", "b")); err != nil {
		t.Fatalf("READDIR: %v", err)
	}
	if after := f.grants(); after != before+2 {
		t.Fatalf("READDIR grew the grant table from %d to %d, want +2", before, after)
	}
}

// TestCheckPublication pins the publication check 8q4 moved out of result()
// unchanged: under validation only a null publication passes; outside it a
// valid publication under the binding's authority passes, a foreign
// authority is Stale, and a protected mutation needs a result reference and
// a nonzero serial.
func TestCheckPublication(t *testing.T) {
	f := newBridge(t)
	publication := func(serial int, ref bool) json.RawMessage {
		p := map[string]any{"authority_hash": f.c.AuthorityHash, "sequencer_node": uid(20).String(), "sequencer_incarnation": uid(23).String(), "serial": serial, "selection_hash": digest([]byte("baseline")), "result_ref": nil, "source_manifest_hash": digest([]byte("sources")), "visibility_generation": uid(30).String()}
		if ref {
			p["result_ref"] = map[string]any{"cluster": f.c.Cluster, "volume": f.c.Volume, "generation": f.c.Generation, "configuration": f.c.Configuration, "epoch": 1, "origin_node": f.c.OriginNode, "journal_incarnation": f.c.OriginJournal, "sequence": 1, "frame_hash": digest([]byte("result")), "creator_node": f.c.OriginNode, "creator_incarnation": f.c.OriginIncarnation, "kind": 1}
		}
		raw, err := marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	binding := func(op, authority string) Binding {
		c := f.c
		c.AuthorityHash = authority
		return Binding{Context: c, Call: Call{Intent: Intent{Opcode: op}}}
	}
	open := &Service{} // no validation configured
	for _, tc := range []struct {
		name string
		s    *Service
		b    Binding
		pub  json.RawMessage
		want error
	}{
		{"validation null", f.s, binding("READ", f.c.AuthorityHash), json.RawMessage("null"), nil},
		{"validation publication", f.s, binding("READ", f.c.AuthorityHash), publication(0, false), fsapi.Unavailable},
		{"null", open, binding("READ", f.c.AuthorityHash), json.RawMessage("null"), fsapi.Unavailable},
		{"read", open, binding("READ", f.c.AuthorityHash), publication(0, false), nil},
		{"foreign authority", open, binding("READ", digest([]byte("other"))), publication(0, false), fsapi.Stale},
		{"mutation without ref", open, binding("CREATE", f.c.AuthorityHash), publication(0, false), fsapi.Unavailable},
		{"mutation", open, binding("CREATE", f.c.AuthorityHash), publication(1, true), nil},
	} {
		if err := tc.s.checkPublication(tc.b, Outcome{Publication: tc.pub}); !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
}
