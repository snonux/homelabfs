package filestore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker"
)

// copyLayout is an installed, empty tombstone copy.
func copyLayout(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "copy")
	mkdir(t, dir)
	mkdir(t, filepath.Join(dir, "guard"))
	write(t, filepath.Join(dir, "allowlist.bin"), "allow")
	return dir
}

func mustOpenCopied(t *testing.T, dir, copyDir string) *Copied {
	t.Helper()
	c, err := OpenCopiedUnprivileged(dir, copyDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func content(t *testing.T, r fencebroker.Reader) string {
	t.Helper()
	names, err := r.List("")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, n := range names {
		data, err := r.Get(n)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s=%s\n", n, data)
	}
	return b.String()
}

func script() [][2]string {
	return [][2]string{
		{request, "request"}, {state, "accepted"}, {audit, "1"}, {guard, "revision 1"}, {state, "guarded"},
		{"audit/00000000000000000002.bin", "2"}, {"ordinal", "1"}, {state, "observed"}, {attest, "signed"},
		{state, "completed"}, {guard, "revision 2"}, {"audit/00000000000000000003.bin", "3"}, {guard, "revision 3"},
	}
}

// While one process reads, the broker makes its writes at every possible
// point. The answer is always one complete state, never parts of two.
func TestReadIsOneMoment(t *testing.T) {
	steps := script()
	reads := 0
	probe := func(t *testing.T, first, count, at int) bool {
		dir, copyDir := layout(t), copyLayout(t)
		b := mustOpenCopied(t, dir, copyDir)
		for _, s := range steps[:first] {
			if err := b.Put(s[0], []byte(s[1])); err != nil {
				t.Fatal(err)
			}
		}
		allowed := []string{content(t, b)}
		n := 0
		r := reader{dir: dir, copyDir: copyDir, uid: os.Getuid(), onRead: func() {
			if n++; n > at && len(allowed) <= count {
				s := steps[first+len(allowed)-1]
				if err := b.Put(s[0], []byte(s[1])); err != nil {
					t.Fatal(err)
				}
				allowed = append(allowed, content(t, b))
			}
		}}
		got, err := r.read()
		if err != nil {
			t.Fatal(err)
		}
		if c := content(t, got); !slices.Contains(allowed, c) {
			t.Errorf("%d writes from %d at read %d: a state that never was:\n%s", count, first, at, c)
		}
		reads = max(reads, n)
		return len(allowed) > count
	}
	for _, first := range []int{2, 3, 5, 9, 10} {
		for _, count := range []int{1, 2, 3} {
			for at := 0; probe(t, first, count, at); at++ {
			}
		}
	}
	if reads < 20 {
		t.Errorf("at most %d reads", reads)
	}
}

// A broker that never pauses gives no answer rather than a mixed one.
func TestReadOfAStoreThatKeepsChanging(t *testing.T) {
	dir, copyDir := layout(t), copyLayout(t)
	b := mustOpenCopied(t, dir, copyDir)
	n := 0
	r := reader{dir: dir, copyDir: copyDir, uid: os.Getuid(), onRead: func() {
		n++
		if err := b.Put(guard, fmt.Appendf(nil, "revision %d", n)); err != nil {
			t.Fatal(err)
		}
	}}
	if got, err := r.read(); !errors.Is(err, ErrBusy) || got != nil {
		t.Errorf("read: %v", err)
	}
}

// Between the two writes of a tombstone a reader waits for the second. If it
// never comes, that is an incident.
func TestReadBetweenStoreAndCopy(t *testing.T) {
	for i := range 4 {
		finished, older := i&1 == 0, i&2 == 0 // or no copy yet
		dir, copyDir := layout(t), copyLayout(t)
		write(t, filepath.Join(dir, guard), "revision 1")
		if older {
			write(t, filepath.Join(copyDir, guard), "revision 0")
		}
		n := 0
		r := reader{dir: dir, copyDir: copyDir, uid: os.Getuid(), onRead: func() {
			if n++; finished && n == 12 {
				write(t, filepath.Join(copyDir, guard), "revision 1")
			}
		}}
		got, err := r.read()
		if !finished {
			if !errors.Is(err, fencebroker.ErrIncident) || got != nil {
				t.Errorf("unfinished: %v", err)
			}
			continue
		}
		if err != nil || !strings.Contains(content(t, got), guard+"=revision 1") {
			t.Errorf("finished: %v", err)
		}
	}
}

type entry struct {
	name       string
	mode       fs.FileMode
	size       int64
	ino        uint64
	mtim, ctim unix.Timespec
}

// tree is everything a write would change. Reading may change access times.
func tree(t *testing.T, dirs ...string) (out []entry) {
	t.Helper()
	for _, dir := range dirs {
		if err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			fi, err := os.Lstat(p)
			if err != nil {
				return err
			}
			var st unix.Stat_t
			if err := unix.Lstat(p, &st); err != nil {
				return err
			}
			out = append(out, entry{p, fi.Mode(), fi.Size(), st.Ino, st.Mtim, st.Ctim})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// Reading changes nothing, also not what a killed broker left behind, and the
// answer has no way to write.
func TestReadWritesNothing(t *testing.T) {
	dir, copyDir := layout(t), copyLayout(t)
	b := mustOpenCopied(t, dir, copyDir)
	for _, s := range script() {
		if err := b.Put(s[0], []byte(s[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{dir, copyDir} {
		write(t, filepath.Join(d, tempName), "half a rec")
	}
	before := tree(t, dir, copyDir)
	got, err := ReadUnprivileged(dir, copyDir)
	if err != nil {
		t.Fatal(err)
	}
	if after := tree(t, dir, copyDir); !slices.Equal(before, after) {
		t.Errorf("before %+v\nafter %+v", before, after)
	}
	if _, ok := got.(fencebroker.Store); ok {
		t.Error("the reader can write")
	}
}

// A reader never keeps a broker out, and a broker never a reader.
func TestReadTakesNoLock(t *testing.T) {
	dir, copyDir := layout(t), copyLayout(t)
	opened := 0
	r := reader{dir: dir, copyDir: copyDir, uid: os.Getuid(), onRead: func() {
		b, err := OpenCopiedUnprivileged(dir, copyDir)
		if err != nil {
			t.Errorf("broker start during a read: %v", err)
			return
		}
		opened++
		if err := b.Close(); err != nil {
			t.Error(err)
		}
	}}
	if _, err := r.read(); err != nil || opened == 0 {
		t.Errorf("read: %v, %d broker starts", err, opened)
	}
	mustOpenCopied(t, dir, copyDir)
	if _, err := ReadUnprivileged(dir, copyDir); err != nil {
		t.Errorf("read beside a broker: %v", err)
	}
}

// noFollow is what opening a symlink with O_NOFOLLOW returns.
var noFollow = map[bool]error{true: unix.EMLINK, false: unix.ELOOP}[runtime.GOOS == "freebsd"]

// The reader refuses what the broker refuses.
func TestReadRefusesAnUnsafeOrMissingPlace(t *testing.T) {
	for name, c := range map[string]struct {
		change func(t *testing.T, dir, copyDir string)
		want   error
	}{
		"no store":             {func(t *testing.T, dir, _ string) { move(t, dir) }, unix.ENOENT},
		"no copy":              {func(t *testing.T, _, copyDir string) { move(t, copyDir) }, unix.ENOENT},
		"unmounted copy":       {func(t *testing.T, _, copyDir string) { move(t, copyDir); mkdir(t, copyDir) }, unix.ENOENT},
		"copy without a store": {func(t *testing.T, _, copyDir string) { write(t, copyDir+"/allowlist.bin", "other") }, fencebroker.ErrConfig},
		"no guard directory":   {func(t *testing.T, dir, _ string) { move(t, dir+"/guard") }, unix.ENOENT},
		"open root":            {func(t *testing.T, dir, _ string) { chmod(t, dir, 0o755) }, ErrUnsafe},
		"open copy":            {func(t *testing.T, _, copyDir string) { chmod(t, copyDir, 0o755) }, ErrUnsafe},
		"symlinked record": {func(t *testing.T, dir, _ string) {
			move(t, dir+"/"+guard)
			if err := os.Rename(dir+"/"+guard+".away", dir+"/away"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(dir+"/away", dir+"/"+guard); err != nil {
				t.Fatal(err)
			}
		}, noFollow},
		"foreign record": {func(t *testing.T, _, copyDir string) { write(t, copyDir+"/guard/x", "x") }, ErrName},
	} {
		t.Run(name, func(t *testing.T) {
			dir, copyDir := layout(t), copyLayout(t)
			for _, d := range []string{dir, copyDir} {
				write(t, filepath.Join(d, guard), "one")
			}
			c.change(t, dir, copyDir)
			if got, err := (reader{dir: dir, copyDir: copyDir, uid: os.Getuid()}).read(); !errors.Is(err, c.want) || errors.Is(err, fencebroker.ErrNotFound) || got != nil {
				t.Errorf("read: %v, want %v", err, c.want)
			}
			b, err := OpenCopiedUnprivileged(dir, copyDir)
			if err == nil {
				_, err = b.List("guard/")
				if err == nil {
					_, err = b.Get(guard)
				}
				_ = b.Close()
			}
			if err == nil || errors.Is(err, fencebroker.ErrNotFound) {
				t.Errorf("broker: %v", err)
			}
		})
	}
}

func move(t *testing.T, path string) {
	t.Helper()
	if err := os.Rename(path, path+".away"); err != nil {
		t.Fatal(err)
	}
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// The copy holds tombstones and the allowlist, nothing else.
func TestCopyHoldsOnlyTombstones(t *testing.T) {
	dir, copyDir := layout(t), copyLayout(t)
	c := mustOpenCopied(t, dir, copyDir)
	for _, s := range script() {
		if err := c.Put(s[0], []byte(s[1])); err != nil {
			t.Fatal(err)
		}
		if err := c.copy.Put(s[0], []byte(s[1])); (s[0] == guard) == errors.Is(err, ErrName) {
			t.Errorf("copy takes %s: %v", s[0], err)
		}
	}
	names, err := c.copy.List("")
	if err != nil || !slices.Equal(names, []string{"allowlist.bin", guard}) {
		t.Errorf("copy has %q, %v", names, err)
	}
	if b, err := os.ReadFile(filepath.Join(copyDir, guard)); err != nil || string(b) != "revision 3" {
		t.Errorf("copy: %q, %v", b, err)
	}
}

// A store and a copy that a single rollback takes back together are refused.
func TestCopyIsOnAnotherFileSystem(t *testing.T) {
	if err := checkApart(t.TempDir(), t.TempDir()); !errors.Is(err, ErrUnsafe) {
		t.Errorf("same file system: %v", err)
	}
	if err := checkApart(t.TempDir(), "/dev"); err != nil {
		t.Errorf("control: %v", err)
	}
	if err := checkApart(t.TempDir(), t.TempDir()+"/missing"); !errors.Is(err, unix.ENOENT) {
		t.Errorf("missing copy: %v", err)
	}
	for name, open := range map[string]func(string, string) error{
		"Open": func(a, b string) error { _, err := Open(a, b); return err },
		"Read": func(a, b string) error { _, err := Read(a, b); return err },
	} {
		if err := open(layout(t), copyLayout(t)); !errors.Is(err, ErrUnsafe) {
			t.Errorf("%s: %v", name, err)
		}
		if err := open("relative", copyLayout(t)); !errors.Is(err, ErrUnsafe) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Only a store that was opened with its copy says so: the broker gives no recorded stop
// over any other.
func TestOnlyACopiedStoreHasACopy(t *testing.T) {
	t.Parallel()
	type copied interface{ HasCopy() bool }
	if c, ok := any(&Copied{}).(copied); !ok || !c.HasCopy() {
		t.Error("the store with a copy does not say so")
	}
	if _, ok := any(&Store{}).(copied); ok {
		t.Error("a store without a copy may say that it has one")
	}
}
