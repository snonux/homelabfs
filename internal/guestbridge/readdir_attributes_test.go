package guestbridge

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/snonux/homelabfs/internal/fsapi"
)

// TestReaddirResultCarriesDirectoryAttributes pins zp4 (R26-1) at the wire
// encoder: a READDIR page names the listed directory in its top-level
// attributes, which the guest's hfs_iterate decodes before any entry.
func TestReaddirResultCarriesDirectoryAttributes(t *testing.T) {
	f := newBridge(t)
	f.hello(t)
	cred := f.cred()
	_, root := f.call(t, cred, "ROOT", map[string]any{})
	cap := capabilityAt(t, root, 0)
	_, page := f.call(t, cred, "READDIR", map[string]any{"object": cap, "after": "", "revision": 0, "limit": 256})
	if page["code"] != "OK" {
		t.Fatalf("READDIR: %v", page)
	}
	attr, ok := page["attributes"].(map[string]any)
	if !ok || attr["kind"] != "DIRECTORY" || attr["object_home"] != cap.Home || attr["object_allocation"] != cap.Allocation {
		t.Fatalf("page attributes %v do not describe the listed directory", page["attributes"])
	}
}

// TestReaddirResultRefusesPageWithoutDirectoryAttributes is the negative
// case: an outcome without the directory's attributes, or with another
// object's, is refused (IO) instead of encoded as the "attributes":null page
// zq3-r26 claim #166 sent, which the guest blocked on as malformed (-71).
// Since 1q4 the refusal is a definite ResultRefusal.
func TestReaddirResultRefusesPageWithoutDirectoryAttributes(t *testing.T) {
	f := newBridge(t)
	f.hello(t)
	cred := f.cred()
	_, root := f.call(t, cred, "ROOT", map[string]any{})
	cap := capabilityAt(t, root, 0)
	args, err := json.Marshal(map[string]any{"object": cap, "after": "", "revision": 0, "limit": 256})
	if err != nil {
		t.Fatal(err)
	}
	b := Binding{Context: f.c, Call: Call{Claim: Claim{Number: 99}, Credentials: cred, Intent: Intent{Opcode: "READDIR", Args: args}}}
	file := fsapi.Attr{Object: f.file, Kind: fsapi.Regular, UID: 999, GID: 42, Mode: 0004, Size: 4, Nlink: 1, Revision: 1}
	// A directory that is not the listed one: only the object-identity
	// clause catches it, the kind check passes.
	otherDirectory := fsapi.Attr{Object: fsapi.ObjectID{Home: f.root.Home, Allocation: uid(99)}, Kind: fsapi.Directory, UID: 1000, GID: 777, Mode: 0777, Nlink: 2, Revision: 1}
	for name, attr := range map[string]*fsapi.Attr{"null": nil, "regular file": &file, "other directory": &otherDirectory} {
		out := Outcome{Result: fsapi.Result{Code: fsapi.OK, Attr: attr}, Publication: json.RawMessage("null")}
		_, err := f.s.result(t.Context(), b, out)
		if !errors.Is(err, fsapi.IO) {
			t.Fatalf("%s directory attributes: got %v, want IO", name, err)
		}
		// 1q4: definite, so the private provider ends the claim TERMINAL/IO.
		if code, ok := DefiniteResultRefusal(err); !ok || code != fsapi.IO {
			t.Fatalf("%s directory attributes: %v is not a definite IO refusal", name, err)
		}
	}
}

// TestReaddirResultRefusesMalformedEntriesDefinitely is 7q4 at the wire
// encoder: an entry-count mismatch, an out-of-order or control name, and an
// entry object or attribute mismatch are definite IO ResultRefusals, and
// readdirEntries checks the whole page before it issues any entry grant, so
// a refusal leaves the session's grant table exactly as it was.
func TestReaddirResultRefusesMalformedEntriesDefinitely(t *testing.T) {
	f := newBridge(t)
	f.hello(t)
	cred := f.cred()
	_, root := f.call(t, cred, "ROOT", map[string]any{})
	cap := capabilityAt(t, root, 0)
	args, err := json.Marshal(map[string]any{"object": cap, "after": "", "revision": 0, "limit": 256})
	if err != nil {
		t.Fatal(err)
	}
	b := Binding{Context: f.c, Call: Call{Claim: Claim{Number: 99}, Credentials: cred, Intent: Intent{Opcode: "READDIR", Args: args}}}
	dir := fsapi.Attr{Object: f.root, Kind: fsapi.Directory, UID: 1000, GID: 777, Mode: 0777, Nlink: 2, Revision: 1}
	other := fsapi.ObjectID{Home: f.root.Home, Allocation: uid(98)}
	page := func() Outcome {
		return Outcome{
			Result:          fsapi.Result{Code: fsapi.OK, Attr: &dir, Entries: []fsapi.DirEntry{{Name: "a", Object: f.file, Revision: 1, Kind: fsapi.Regular}, {Name: "b", Object: other, Revision: 1, Kind: fsapi.Regular}}},
			Publication:     json.RawMessage("null"),
			EntryAttributes: []fsapi.Attr{{Object: f.file, Kind: fsapi.Regular, Mode: 0644, Nlink: 1, Revision: 1}, {Object: other, Kind: fsapi.Regular, Mode: 0644, Nlink: 1, Revision: 1}},
		}
	}
	grants := func() int {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		return len(f.s.sessions[f.c.Session].Grants)
	}
	for name, mutate := range map[string]func(*Outcome){
		"count":     func(o *Outcome) { o.EntryAttributes = o.EntryAttributes[:1] },
		"order":     func(o *Outcome) { o.Result.Entries[1].Name = "a" },
		"control":   func(o *Outcome) { o.Result.Entries[0].Name = ControlName }, // sorts first, so only the control-name check refuses
		"object":    func(o *Outcome) { o.Result.Entries[1].Object = f.file },
		"attribute": func(o *Outcome) { o.EntryAttributes[1].Revision = 0 },
	} {
		before := grants()
		out := page()
		mutate(&out)
		_, err := f.s.result(t.Context(), b, out)
		if code, ok := DefiniteResultRefusal(err); !ok || code != fsapi.IO {
			t.Errorf("%s: %v is not a definite IO refusal", name, err)
		}
		if after := grants(); after != before {
			t.Errorf("%s: refusal changed the grant table from %d to %d", name, before, after)
		}
	}
}
