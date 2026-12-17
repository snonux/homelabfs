package fsservice

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// TestManyRestartsManyFiles is the observer's condition for pins at storage
// step S4 (docs/design/Storage-core-S4-plan.md 4.3): 1,500 files and 20
// restarts. Every serving generation looks up and opens every file, so the
// released pins pass the old default Limits.Pins (4096) many times over;
// some files are written and some removed in between. After every restart
// every acknowledged byte and name must read back equal to the model, and
// no reopen may refuse. Before S4a A3 the count rule in Apply refused the
// replay once all pins, released ones included, passed Limits.Pins.
// Every restart replays from genesis at S4, so its cost grows with the
// square of the restarts: the normal suite runs 800 files x 5 restarts
// (released pins pass 4096 twice), -short 500 x 5, and the plan's full
// 1,500 x 20 runs with HFS_MANY_RESTARTS=1500,20.
func TestManyRestartsManyFiles(t *testing.T) {
	files, restarts := 800, 5
	if testing.Short() {
		files, restarts = 500, 5
	}
	if v := os.Getenv("HFS_MANY_RESTARTS"); v != "" {
		var err error
		if _, err = fmt.Sscanf(v, "%d,%d", &files, &restarts); err != nil {
			t.Fatalf("HFS_MANY_RESTARTS=%q: %v", v, err)
		}
	}
	f := &fixture{t: t, backend: "sim", counter: 20000}
	setupIn(t, f)
	f.c.Segment.MaximumBytes = 16 << 20
	f.c.Apply.MaxFrames = 1 << 20
	f.c.Apply.MaxBytes = 1 << 30
	f.c.Limits.Handles, f.c.Limits.Lookups = 1<<16, 1<<16
	// Pins keeps the old default: one generation never holds more than
	// files active pins, all generations together release far more.
	f.c.Storage.Limits = storage.Limits{Objects: 1 << 16, Entries: 1 << 16, Operations: 1 << 20, Pins: 4096, FileBytes: 16 << 20}
	f.start()
	m := reopenModel{Files: map[string][]byte{}}
	for i := range files {
		name := "m" + strconv.Itoa(i)
		r := f.request(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		m.Files[name] = []byte{}
		f.request(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
	}
	released := files
	for gen := range restarts {
		released += touchEvery(t, f, &m, gen)
		if err := f.service.Close(); err != nil {
			t.Fatal(err)
		}
		f.service = nil
		if err := reopen(f); err != nil {
			t.Fatalf("restart %d (%d pins released so far): reopen refused: %v", gen+1, released, err)
		}
		if err := m.check(f); err != nil {
			t.Fatalf("restart %d: %v", gen+1, err)
		}
		released += len(m.Files) // check opened and released every file
	}
	if released <= 4096 {
		t.Fatalf("only %d pins released: the test must pass the old pin limit", released)
	}
	t.Logf("%d files left, %d restarts, about %d pins released", len(m.Files), restarts, released)
}

// touchEvery looks up and opens every file of the model, holding all of
// them at once, writes to every 7th and removes every 50th, then releases
// and forgets them all. It returns the number of pins released.
func touchEvery(t *testing.T, f *fixture, m *reopenModel, gen int) int {
	t.Helper()
	type held struct {
		object fsapi.ObjectID
		handle fsapi.OpenHandle
	}
	refs := map[string]held{}
	i := 0
	for name := range m.Files {
		l := f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: name})
		o := f.request(fsapi.Command{Operation: fsapi.Open, Object: l.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}})
		refs[name] = held{l.Attr.Object, o.Handle}
		if i%7 == gen%7 {
			data := bytes.Repeat([]byte{byte(gen + 1)}, 1+i%300)
			off := int64(len(m.Files[name]))
			f.request(fsapi.Command{Operation: fsapi.Write, Handle: o.Handle, Offset: off, Data: data})
			m.Files[name] = append(m.Files[name], data...)
		}
		i++
	}
	i = 0
	for name := range refs {
		if i%50 == gen%50 && len(m.Files) > 1 {
			f.request(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: name})
			delete(m.Files, name)
		}
		i++
	}
	for _, h := range refs {
		f.request(fsapi.Command{Operation: fsapi.Release, Handle: h.handle})
		f.request(fsapi.Command{Operation: fsapi.Forget, Object: h.object, Count: 1})
	}
	return len(refs)
}
