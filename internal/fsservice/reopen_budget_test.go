package fsservice

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Acceptance 12 of docs/design/Storage-core.md at storage step S4 (plan
// docs/design/Storage-core-S4-plan.md 4.3): a volume that acknowledged
// writes always opens again with the same settings. For each budget: fill
// with growing commands until one gets NoSpace; stop once by Close and
// once by SIGKILL of a child process; reopen with the same settings; every
// acknowledged byte and name reads back equal to the model; unlink,
// truncate to smaller, release and reclaim succeed; for the logical budget
// growth succeeds again. Journal budgets never shrink before S6 (no trim),
// so there growth stays refused, and the freeing reserve is then used up to
// its own limit (step 7). A second reopen after the freeing commands must
// succeed and read back too.

// reopenModel is the acknowledged state: file name -> content. Refusal is
// how the first refused growing command was answered (NoSpace is right).
type reopenModel struct {
	Files   map[string][]byte
	Refusal fsapi.Errno
}

type budgetCase struct {
	name      string
	configure func(*Config)
	// grow runs growing command i and returns its code; on OK it records
	// the acknowledged state in m.
	grow func(f *fixture, m *reopenModel, i int) fsapi.Errno
	// journal: the budget is journal history, which nothing frees at S4.
	journal bool
	// known is the step that fixes a red case (skip), empty when green.
	known string
}

func budgetCases() []budgetCase {
	small := func(f *fixture, m *reopenModel, i int) fsapi.Errno {
		name := fmt.Sprintf("f%04d", i)
		r := f.try(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		if r.Code != fsapi.OK {
			return r.Code
		}
		m.Files[name] = []byte{}
		return f.try(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle}).Code
	}
	// write writes data at off of f0000 (created by the first call).
	write := func(f *fixture, m *reopenModel, i int, off int64, data []byte) fsapi.Errno {
		if i == 0 {
			if c := small(f, m, 0); c != fsapi.OK {
				return c
			}
		}
		h, code := openFile(f, "f0000")
		if code != fsapi.OK {
			return code
		}
		code = f.try(fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: off, Data: data}).Code
		if code == fsapi.OK {
			old := m.Files["f0000"]
			next := make([]byte, max(int64(len(old)), off+int64(len(data))))
			copy(next, old)
			copy(next[off:], data)
			m.Files["f0000"] = next
		}
		if c := f.try(fsapi.Command{Operation: fsapi.Release, Handle: h}).Code; code == fsapi.OK {
			code = c
		}
		return code
	}
	// second creates an empty f0001 first, so the freeing commands can
	// unlink it and truncate f0000, which is then read back.
	second := func(f *fixture, m *reopenModel, i int) fsapi.Errno {
		if i == 0 {
			return small(f, m, 1)
		}
		return fsapi.OK
	}
	overwrite := func(f *fixture, m *reopenModel, i int) fsapi.Errno {
		if c := second(f, m, i); c != fsapi.OK {
			return c
		}
		return write(f, m, i, 0, bytes.Repeat([]byte{byte(i)}, 1024))
	}
	// tiny is a small metadata-sized command: one byte written in place,
	// so the read-back after reopen is two files, not one per frame.
	tiny := func(f *fixture, m *reopenModel, i int) fsapi.Errno {
		if c := second(f, m, i); c != fsapi.OK {
			return c
		}
		return write(f, m, i, 0, []byte{byte(i + 1)})
	}
	extend := func(f *fixture, m *reopenModel, i int) fsapi.Errno {
		if i == 0 {
			// A second, empty file, so the freeing commands can unlink
			// one and truncate the other.
			if c := small(f, m, 1); c != fsapi.OK {
				return c
			}
		}
		return write(f, m, i, int64(len(m.Files["f0000"])), bytes.Repeat([]byte{byte(i + 1)}, 4096))
	}
	// pinned creates file i and keeps its handle open, so this serving
	// generation's active pins grow; first it opens and releases a churn
	// file four times, so released pins pass the limit many times over.
	pinned := func(f *fixture, m *reopenModel, i int) fsapi.Errno {
		if i == 0 {
			if c := small(f, m, 9999); c != fsapi.OK {
				return c
			}
		}
		for range 4 {
			h, code := openFile(f, "f9999")
			if code != fsapi.OK {
				return code
			}
			if c := f.try(fsapi.Command{Operation: fsapi.Release, Handle: h}).Code; c != fsapi.OK {
				return c
			}
		}
		name := fmt.Sprintf("f%04d", i)
		r := f.try(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		if r.Code == fsapi.OK {
			m.Files[name] = []byte{}
		}
		return r.Code
	}
	return []budgetCase{
		{name: "logical-bytes", configure: func(c *Config) { c.Limits.LogicalBytes = 64 << 10 }, grow: extend},
		{name: "journal-frames", configure: func(c *Config) { c.Apply.MaxFrames = 200 }, grow: tiny, journal: true},
		{name: "journal-bytes", configure: func(c *Config) { c.Apply.MaxBytes = 96 << 10 }, grow: overwrite, journal: true},
		{name: "journal-segments", configure: func(c *Config) { c.Segment.MaximumBytes = 8 << 10; c.Segment.Recovery.Limits.Segments = 8 }, grow: overwrite, journal: true},
		{name: "pins", configure: func(c *Config) { c.Storage.Limits.Pins = 12 }, grow: pinned},
	}
}

// try is request without failing the test when the service refuses the
// dispatch itself (blocked or closed): that refusal is the result's code.
func (f *fixture) try(c fsapi.Command) fsapi.Result {
	f.t.Helper()
	c.Mount = f.c.Storage.Volume
	if c.Handle != 0 && !c.Generation.Valid() {
		c.Generation = f.c.Workspace.ID
	}
	r := fsapi.NewRequest(fsapi.Cred{UID: 1000, GID: 1001, Groups: []uint32{200, 300}})
	if err := f.service.Dispatch(f.t.Context(), r, c); err != nil {
		var code fsapi.Errno
		if !errors.As(err, &code) {
			f.t.Fatal(err)
		}
		return fsapi.Result{Code: code}
	}
	result, err := r.Completion().Wait(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	return result
}

// openFile opens an existing file of the root read-write.
func openFile(f *fixture, name string) (fsapi.OpenHandle, fsapi.Errno) {
	l := f.try(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: name})
	if l.Code != fsapi.OK {
		return 0, l.Code
	}
	o := f.try(fsapi.Command{Operation: fsapi.Open, Object: l.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}})
	if c := f.try(fsapi.Command{Operation: fsapi.Forget, Object: l.Attr.Object, Count: 1}).Code; o.Code == fsapi.OK && c != fsapi.OK {
		return 0, c
	}
	return o.Handle, o.Code
}

// fill runs growing commands until one is refused, and returns the
// acknowledged model and the refusal (NoSpace is the right one).
func fill(t *testing.T, f *fixture, c budgetCase) (reopenModel, fsapi.Errno) {
	t.Helper()
	m := reopenModel{Files: map[string][]byte{}}
	for i := range 4000 {
		switch code := c.grow(f, &m, i); code {
		case fsapi.OK:
		default:
			if i == 0 {
				t.Fatalf("the first growing command was refused: %v", code)
			}
			return m, code
		}
	}
	t.Fatal("4000 growing commands never filled the budget")
	return m, 0
}

// check reads every name and byte of the model back.
func (m reopenModel) check(f *fixture) error {
	var got []string
	var revision uint64
	for after := ""; ; {
		page := f.try(fsapi.Command{Operation: fsapi.Readdir, Object: f.c.Storage.Root, Limit: 64, After: after, DirectoryRevision: revision, Generation: f.c.Workspace.ID})
		if page.Code != fsapi.OK {
			return fmt.Errorf("readdir: %v", page.Code)
		}
		for _, e := range page.Entries {
			got = append(got, e.Name)
		}
		if len(page.Entries) < 64 {
			break
		}
		after = page.Entries[len(page.Entries)-1].Name
		revision = page.DirectoryRevision
	}
	var want []string
	for name := range m.Files {
		want = append(want, name)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		return fmt.Errorf("names %v, want %v", got, want)
	}
	for _, name := range want {
		h, code := openFile(f, name)
		if code != fsapi.OK {
			return fmt.Errorf("open %s: %v", name, code)
		}
		var data []byte
		for off := int64(0); ; off += 1 << 20 {
			r := f.try(fsapi.Command{Operation: fsapi.Read, Handle: h, Offset: off, Size: 1 << 20})
			if r.Code != fsapi.OK {
				return fmt.Errorf("read %s: %v", name, r.Code)
			}
			data = append(data, r.Data...)
			if len(r.Data) < 1<<20 {
				break
			}
		}
		if c := f.try(fsapi.Command{Operation: fsapi.Release, Handle: h}).Code; c != fsapi.OK {
			return fmt.Errorf("release %s: %v", name, c)
		}
		if !bytes.Equal(data, m.Files[name]) {
			return fmt.Errorf("%s: %d bytes, want the %d acknowledged", name, len(data), len(m.Files[name]))
		}
	}
	return nil
}

// reopen starts the service again from the same source, in a fresh
// workspace, with the same settings.
func reopen(f *fixture) error {
	f.workspace()
	s, err := New(f.t.Context(), f.c)
	f.service = s
	return err
}

// free runs the freeing commands: open the last file, unlink it and
// release the handle (the release lets the reclaim policy retire it), and
// truncate the first non-empty file to half its size.
func free(f *fixture, m *reopenModel) error {
	var names []string
	for name := range m.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	victim := names[len(names)-1]
	h, code := openFile(f, victim)
	if code != fsapi.OK {
		return fmt.Errorf("open %s to unlink: %v", victim, code)
	}
	if c := f.try(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: victim}).Code; c != fsapi.OK {
		return fmt.Errorf("unlink %s: %v", victim, c)
	}
	delete(m.Files, victim)
	if c := f.try(fsapi.Command{Operation: fsapi.Release, Handle: h}).Code; c != fsapi.OK {
		return fmt.Errorf("release unlinked %s: %v", victim, c)
	}
	for _, name := range names[:len(names)-1] {
		if len(m.Files[name]) == 0 {
			continue
		}
		h, code := openFile(f, name)
		if code != fsapi.OK {
			return fmt.Errorf("open %s to truncate: %v", name, code)
		}
		if c := f.try(fsapi.Command{Operation: fsapi.Truncate, Handle: h, Size: int64(len(m.Files[name]) / 2)}).Code; c != fsapi.OK {
			return fmt.Errorf("truncate %s to smaller: %v", name, c)
		}
		m.Files[name] = m.Files[name][:len(m.Files[name])/2]
		if c := f.try(fsapi.Command{Operation: fsapi.Release, Handle: h}).Code; c != fsapi.OK {
			return fmt.Errorf("release %s: %v", name, c)
		}
		break
	}
	return nil
}

// growAgain is a growing command after the freeing ones: a new file with
// 4 KiB in it.
func growAgain(f *fixture, m *reopenModel) fsapi.Errno {
	r := f.try(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: "again", Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	if r.Code != fsapi.OK {
		return r.Code
	}
	m.Files["again"] = []byte{}
	data := bytes.Repeat([]byte("g"), 4096)
	code := f.try(fsapi.Command{Operation: fsapi.Write, Handle: r.Handle, Data: data}).Code
	if code == fsapi.OK {
		m.Files["again"] = data
	}
	if c := f.try(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle}).Code; code == fsapi.OK {
		code = c
	}
	return code
}

// exhaustFreeing holds a lookup of f0000 and changes its mode (a freeing
// command) until one is refused, the end of the freeing reserve, and
// returns that refusal.
func exhaustFreeing(f *fixture) fsapi.Errno {
	l := f.try(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "f0000"})
	if l.Code != fsapi.OK {
		return l.Code
	}
	code := fsapi.OK
	for i := 0; i < 4000 && code == fsapi.OK; i++ {
		mode := uint16(0o600 + i%2)
		code = f.try(fsapi.Command{Operation: fsapi.Setattr, Object: l.Attr.Object, Attributes: fsapi.Attributes{Mode: &mode}}).Code
	}
	if c := f.try(fsapi.Command{Operation: fsapi.Forget, Object: l.Attr.Object, Count: 1}).Code; c != fsapi.OK {
		return c
	}
	return code
}

const (
	budgetChildEnv = "HFS_S4_BUDGET_CHILD"
)

// budgetChild is what the parent hands the child process.
type budgetChild struct {
	Case, Base, Source, Reservations string
	Selection                        apply.Selection
}

// TestReopenAfterEveryBudget: see the comment at the top of this file.
func TestReopenAfterEveryBudget(t *testing.T) {
	for _, c := range budgetCases() {
		for _, stop := range []string{"close", "kill"} {
			t.Run(c.name+"/"+stop, func(t *testing.T) {
				f := &fixture{t: t, backend: "os", counter: 20000, base: t.TempDir()}
				setupIn(t, f)
				f.c.Segment.MaximumBytes = 64 << 10
				c.configure(&f.c)
				retire := &syntheticRetirement{allow: true, retention: f.c.Selection.Through}
				f.c.Reclamation = retire
				red := func(format string, args ...any) {
					t.Helper()
					if c.known != "" {
						t.Skipf("known failure (%s): "+format, append([]any{c.known}, args...)...)
					}
					t.Fatalf(format, args...)
				}
				var m reopenModel
				if stop == "close" {
					f.start()
					m, m.Refusal = fill(t, f, c)
					if err := f.service.Close(); err != nil && m.Refusal == fsapi.NoSpace {
						t.Fatal(err)
					}
					f.service = nil
				} else {
					m = runBudgetChild(t, f, c)
				}
				t.Logf("%s: %d files, %d bytes acknowledged before %v", c.name, len(m.Files), len(m.Files["f0000"]), m.Refusal)
				if m.Refusal != fsapi.NoSpace {
					red("the full %s budget answered %v, want NO_SPACE", c.name, m.Refusal)
				}
				if err := reopen(f); err != nil {
					red("reopen with the same settings after the %s budget filled: %v", c.name, err)
				}
				if err := m.check(f); err != nil {
					red("acknowledged state after reopen: %v", err)
				}
				if err := free(f, &m); err != nil {
					red("freeing command after reopen: %v", err)
				}
				if retire.calls == 0 {
					red("no reclaim was authorized after the unlink and release")
				}
				growth := growAgain(f, &m)
				switch {
				case c.journal && growth == fsapi.OK:
					t.Fatalf("growth after the journal budget filled was accepted (no trim before S6)")
				case !c.journal && growth != fsapi.OK:
					red("growth after freeing: %v", growth)
				}
				if c.journal {
					// Step 7: use the freeing reserve to its limit.
					if code := exhaustFreeing(f); code != fsapi.NoSpace {
						t.Fatalf("freeing commands up to the reserve's limit ended with %v, want NO_SPACE", code)
					}
				}
				if err := f.service.Close(); err != nil {
					t.Fatal(err)
				}
				f.service = nil
				if err := reopen(f); err != nil {
					red("second reopen after the freeing commands: %v", err)
				}
				if err := m.check(f); err != nil {
					red("acknowledged state after the second reopen: %v", err)
				}
				if c.known != "" {
					t.Fatalf("%s passes: remove its known mark (%s)", c.name, c.known)
				}
			})
		}
	}
}

// runBudgetChild fills the volume in a child process that kills itself
// with SIGKILL after the first NoSpace, and returns its acknowledged model.
func runBudgetChild(t *testing.T, f *fixture, c budgetCase) reopenModel {
	t.Helper()
	spec := budgetChild{Case: c.name, Base: f.base, Source: f.paths[0], Reservations: f.paths[1], Selection: f.c.Selection}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestReopenAfterEveryBudgetChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), budgetChildEnv+"="+string(raw))
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("child did not die by SIGKILL: %v\n%s", err, out)
	}
	raw, err = os.ReadFile(filepath.Join(f.base, "model.json"))
	if err != nil {
		t.Fatalf("child model: %v\n%s", err, out)
	}
	var m reopenModel
	if err = json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestReopenAfterEveryBudgetChild is the child process of the kill cases.
// It does nothing in a normal run.
func TestReopenAfterEveryBudgetChild(t *testing.T) {
	raw := os.Getenv(budgetChildEnv)
	if raw == "" {
		t.Skip("budget child: run only by TestReopenAfterEveryBudget")
	}
	var spec budgetChild
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	var c budgetCase
	for _, k := range budgetCases() {
		if k.name == spec.Case {
			c = k
		}
	}
	f := &fixture{t: t, backend: "os", counter: 30000, base: spec.Base}
	f.c = fixtureConfig("os")
	for _, dir := range []string{spec.Source, spec.Reservations} {
		root, err := vfs.NewOS(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		f.roots = append(f.roots, root)
	}
	f.c.Source, f.c.Reservations = f.roots[0].(storage.Filesystem), f.roots[1].(storage.Filesystem)
	f.c.Selection = spec.Selection
	f.c.Segment.MaximumBytes = 64 << 10
	c.configure(&f.c)
	f.c.Reclamation = &syntheticRetirement{allow: true, retention: f.c.Selection.Through}
	f.workspace()
	f.start()
	var m reopenModel
	m, m.Refusal = fill(t, f, c)
	encoded, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(spec.Base, "model.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write(encoded); err != nil {
		t.Fatal(err)
	}
	if err = file.Sync(); err != nil {
		t.Fatal(err)
	}
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	select {}
}
