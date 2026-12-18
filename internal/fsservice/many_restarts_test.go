package fsservice

import (
	"fmt"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestManyRestartsManyFiles (storage step S4a, plan
// docs/design/Storage-core-S4-plan.md 4.3, the observer's condition for
// pins): many files, many restarts, and every serving generation looks up
// and opens every file, so the released pins recorded in the journal pass
// Limits.Pins many times over while only a few are ever active. Between
// restarts some files are written, created and removed. After every
// restart every acknowledged byte and name reads back equal to the model,
// and no reopen refuses: no count limit applies on a replay or load path
// (plan P3), only at admission. (The controlled suspend needs the
// controlled profile; its image path is covered by the apply and storage
// tests, e.g. storage.TestNoCountLimitOnApplyOrLoad.)
//
// The default run uses 150 files and Limits.Pins 256 (released pins reach
// about 6,000); HFS_S4_MANY_FULL=1 runs the plan's 1,500 files with the
// default Limits.Pins (4096, passed about 15 times).
func TestManyRestartsManyFiles(t *testing.T) {
	files, restarts, pins := 150, 20, 256
	if os.Getenv("HFS_S4_MANY_FULL") != "" {
		files, pins = 1500, 0
	}
	f := &fixture{t: t, backend: "sim", counter: 40000}
	setupIn(t, f)
	f.c.Segment.MaximumBytes = 1 << 20
	f.c.Storage.Limits.Pins = pins
	f.c.Storage.Limits.Objects = 4 * files
	f.c.Storage.Limits.Entries = 4 * files
	// Journal and receipt budgets far above the test: it is about pins.
	f.c.Storage.Limits.Operations = 1 << 20
	f.c.Apply.MaxFrames = 1 << 20
	f.c.Apply.MaxBytes = 1 << 30
	f.c.Reclamation = &syntheticRetirement{allow: true, retention: f.c.Selection.Through}
	f.start()
	m := reopenModel{Files: map[string][]byte{}}
	for i := range files {
		create(t, f, &m, fmt.Sprintf("m%05d", i), nil)
	}
	next := files
	for gen := range restarts {
		// Look up and open every file: one pin and one release each.
		if err := m.check(f); err != nil {
			t.Fatalf("generation %d: %v", gen, err)
		}
		// Change a few files between restarts.
		for i := 0; i < 5; i++ {
			name := fmt.Sprintf("m%05d", (gen*37+i*11)%next)
			if _, ok := m.Files[name]; !ok {
				continue
			}
			h, code := openFile(f, name)
			if code != fsapi.OK {
				t.Fatalf("generation %d: open %s: %v", gen, name, code)
			}
			data := []byte(fmt.Sprintf("gen %d file %s", gen, name))
			if c := f.try(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: data}).Code; c != fsapi.OK {
				t.Fatalf("generation %d: write %s: %v", gen, name, c)
			}
			old := m.Files[name]
			body := make([]byte, max(len(old), len(data)))
			copy(body, old)
			copy(body, data)
			m.Files[name] = body
			if c := f.try(fsapi.Command{Operation: fsapi.Release, Handle: h}).Code; c != fsapi.OK {
				t.Fatalf("generation %d: release %s: %v", gen, name, c)
			}
		}
		if err := free(f, &m); err != nil {
			t.Fatalf("generation %d: %v", gen, err)
		}
		create(t, f, &m, fmt.Sprintf("m%05d", next), []byte(fmt.Sprintf("new in %d", gen)))
		next++
		if err := f.service.Close(); err != nil {
			t.Fatalf("generation %d: close: %v", gen, err)
		}
		f.service = nil
		if err := reopen(f); err != nil {
			t.Fatalf("generation %d: reopen with the same settings: %v", gen, err)
		}
	}
	if err := m.check(f); err != nil {
		t.Fatalf("after %d restarts: %v", restarts, err)
	}
	image, err := f.service.applied.Store.Export(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	active := 0
	for _, p := range image.Pins {
		if p.Active {
			active++
		}
	}
	limit := f.c.Storage.Limits.Pins
	if limit == 0 {
		limit = 4096 // the storage default
	}
	t.Logf("%d files, %d restarts: %d receipts, %d pins recorded (%d active), Limits.Pins %d", len(m.Files), restarts, len(image.Receipts), len(image.Pins), active, limit)
	if len(image.Pins) <= 2*limit {
		t.Fatalf("only %d pins recorded: the test must pass Limits.Pins (%d) many times over", len(image.Pins), limit)
	}
}

// create makes a new file of the root holding data and records it.
func create(t *testing.T, f *fixture, m *reopenModel, name string, data []byte) {
	t.Helper()
	r := f.try(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	if r.Code != fsapi.OK {
		t.Fatalf("create %s: %v", name, r.Code)
	}
	m.Files[name] = []byte{}
	if len(data) != 0 {
		if c := f.try(fsapi.Command{Operation: fsapi.Write, Handle: r.Handle, Data: data}).Code; c != fsapi.OK {
			t.Fatalf("write %s: %v", name, c)
		}
		m.Files[name] = data
	}
	if c := f.try(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle}).Code; c != fsapi.OK {
		t.Fatalf("release %s: %v", name, c)
	}
}
