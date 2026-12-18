package fsservice

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestPinsLimitThroughLookupsAndOpens (m55 review B2; plan
// docs/design/Storage-core-S4-plan.md 4.3, acceptance 12 pins case): with
// no create in the serving generation, held lookups and opens of distinct
// files reach Limits.Pins and the next lookup gets NO_SPACE before any pin
// frame is journaled (newLifetime's pinRoom). More lookups and opens of a
// held file add no pin; ending one lifetime makes room again. The volume
// then reopens with the same settings and every file reads back.
func TestPinsLimitThroughLookupsAndOpens(t *testing.T) {
	const pins = 4
	f := setup(t, "sim")
	f.c.Storage.Limits.Pins = pins
	f.start()
	m := reopenModel{Files: map[string][]byte{}}
	for i := range 2 * pins {
		name := fmt.Sprintf("f%04d", i)
		r := f.ok(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		data := []byte(name)
		f.ok(fsapi.Command{Operation: fsapi.Write, Handle: r.Handle, Data: data})
		f.ok(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
		f.ok(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
		m.Files[name] = data
	}
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	if err := reopen(f); err != nil {
		t.Fatalf("reopen after the creates: %v", err)
	}
	// A new serving generation: lookups and opens only, all held.
	held := map[string]fsapi.ObjectID{}
	var handles []fsapi.OpenHandle
	codes := make([]fsapi.Errno, 0, 2*pins)
	for i := range 2 * pins {
		name := fmt.Sprintf("f%04d", i)
		l := f.try(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: name})
		codes = append(codes, l.Code)
		if l.Code != fsapi.OK {
			continue
		}
		held[name] = l.Attr.Object
		if i%2 == 0 {
			o := f.ok(fsapi.Command{Operation: fsapi.Open, Object: l.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}})
			handles = append(handles, o.Handle)
		}
	}
	for i, code := range codes {
		if want := fsapi.OK; i >= pins {
			want = fsapi.NoSpace
			if code != want {
				t.Fatalf("held lookups %v: lookup %d of %d distinct files, want NO_SPACE past Limits.Pins=%d", codes, i+1, len(codes), pins)
			}
		} else if code != want {
			t.Fatalf("held lookups %v: lookup %d refused below Limits.Pins=%d", codes, i+1, pins)
		}
	}
	// A held file: more lookups and opens take no new pin.
	again := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "f0000"})
	o := f.ok(fsapi.Command{Operation: fsapi.Open, Object: again.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}})
	handles = append(handles, o.Handle)
	// Ending one lifetime (f0001: lookup only, no open) makes room.
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: held["f0001"], Count: 1})
	f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: fmt.Sprintf("f%04d", pins)})
	if c := f.try(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: fmt.Sprintf("f%04d", pins+1)}).Code; c != fsapi.NoSpace {
		t.Fatalf("lookup past the limit after one forget and one lookup: %v, want NO_SPACE", c)
	}
	// Stop with every pin still held, reopen with the same settings.
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	if err := reopen(f); err != nil {
		t.Fatalf("reopen with %d pins held at Limits.Pins=%d: %v", pins, pins, err)
	}
	if err := m.check(f); err != nil {
		t.Fatalf("read back after the reopen: %v", err)
	}
	_ = handles // held open through the Close above, never released
}
