package filestore

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker"
)

var (
	opHex   = strings.Repeat("ab", 32)
	request = "ops/" + opHex + "/request.bin"
	state   = "ops/" + opHex + "/state"
	guard   = "guard/" + strings.Repeat("cd", 16)
	attest  = "attest/" + strings.Repeat("ef", 32) + ".bin"
	audit   = "audit/00000000000000000001.bin"
)

// layout is an installed, empty store.
func layout(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "store")
	for _, d := range []string{"", "ops", "guard", "attest", "audit", "bin", "launch", "key"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(dir, "allowlist.bin"), "allow")
	return dir
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustOpen(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := open(dir, os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func mustPut(t *testing.T, s *Store, name, text string) {
	t.Helper()
	if err := s.Put(name, []byte(text)); err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, s *Store, name, text string) {
	t.Helper()
	if b, err := s.Get(name); err != nil || string(b) != text {
		t.Fatalf("%s: %q %v, want %q", name, b, err, text)
	}
}

func TestPutGetListSurviveReopen(t *testing.T) {
	dir := layout(t)
	s := mustOpen(t, dir)
	for _, name := range []string{request, state, guard, attest, audit, "ordinal"} {
		if _, err := s.Get(name); !errors.Is(err, fencebroker.ErrNotFound) {
			t.Fatalf("%s before it exists: %v", name, err)
		}
		mustPut(t, s, name, "one "+name)
	}
	for _, name := range []string{state, guard, "ordinal"} {
		mustPut(t, s, name, "two "+name)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = mustOpen(t, dir)
	want(t, s, "allowlist.bin", "allow")
	want(t, s, request, "one "+request)
	want(t, s, state, "two "+state)
	want(t, s, guard, "two "+guard)
	for prefix, names := range map[string][]string{
		"ops/": {request, state}, "audit/": {audit}, "attest/": {attest}, "guard/": {guard}, "ops/zz": nil,
		"": {"allowlist.bin", attest, audit, guard, request, state, "ordinal"},
	} {
		if got, err := s.List(prefix); err != nil || !slices.Equal(got, names) {
			t.Errorf("List(%q) = %q %v, want %q", prefix, got, err, names)
		}
	}
	for _, name := range []string{request, guard} {
		if fi, err := os.Stat(filepath.Join(dir, name)); err != nil || fi.Mode() != 0o600 {
			t.Errorf("%s: %v %v", name, fi.Mode(), err)
		}
	}
}

// Only the pinned layout is reachable: never the key, the helper's files or
// anything outside the store. The allowlist is read-only.
func TestNamesOutsideTheLayoutAreRefused(t *testing.T) {
	dir := layout(t)
	write(t, filepath.Join(dir, "key/attest.ed25519"), "secret")
	s := mustOpen(t, dir)
	for _, name := range []string{
		"", ".", "/", "../x", "ops", "ops/", "guard/", "lock", "key/attest.ed25519", "bin/hfs-fence-host", "launch/x", ".put.tmp",
		"ops/../ordinal", "guard/../key/attest.ed25519", "/ordinal", "ordinal/", "ops/" + opHex, "ops/" + opHex + "/other",
		"ops/" + opHex + "/state/x", "ops/" + strings.ToUpper(opHex) + "/state", "ops/" + opHex[2:] + "/state",
		guard + "0", guard + ".bin", strings.TrimSuffix(attest, ".bin"), "audit/1.bin", audit + "\n", "x/" + guard,
	} {
		if b, err := s.Get(name); !errors.Is(err, ErrName) {
			t.Errorf("Get(%q) = %q, %v", name, b, err)
		}
		if err := s.Put(name, []byte("x")); !errors.Is(err, ErrName) {
			t.Errorf("Put(%q): %v", name, err)
		}
	}
	for _, text := range []string{"x", "allow"} {
		if err := s.Put("allowlist.bin", []byte(text)); !errors.Is(err, ErrImmutable) {
			t.Errorf("allowlist %q: %v", text, err)
		}
	}
	// A refused name is no storage failure: the store stays usable.
	want(t, s, "allowlist.bin", "allow")
}

// Requests, attestations and audit records never change once stored; the
// same bytes again are a resumed write.
func TestStoredEvidenceIsImmutable(t *testing.T) {
	s := mustOpen(t, layout(t))
	for _, name := range []string{request, attest, audit} {
		mustPut(t, s, name, "one")
		mustPut(t, s, name, "one")
		if err := s.Put(name, []byte("two")); !errors.Is(err, ErrImmutable) {
			t.Errorf("%s replaced: %v", name, err)
		}
		want(t, s, name, "one")
	}
}

func TestOpenRefusesAnUnsafeStore(t *testing.T) {
	remove := func(name string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	chmod := func(name string, mode os.FileMode) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			if err := os.Chmod(filepath.Join(dir, name), mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, change := range map[string]func(*testing.T, string){
		"no ops": remove("ops"), "no guard": remove("guard"), "no attest": remove("attest"), "no audit": remove("audit"),
		"root mode": chmod("", 0o750), "guard writable": chmod("guard", 0o770), "ops writable": chmod("ops", 0o702),
		"root symlink": func(t *testing.T, dir string) { link(t, dir) },
		"guard symlink": func(t *testing.T, dir string) {
			link(t, filepath.Join(dir, "guard"))
		},
		"operation is a file":  func(t *testing.T, dir string) { write(t, filepath.Join(dir, "ops", opHex), "") },
		"operation is unnamed": func(t *testing.T, dir string) { mkdir(t, filepath.Join(dir, "ops/other")) },
		"operation is writable": func(t *testing.T, dir string) {
			mkdir(t, filepath.Join(dir, "ops", opHex))
			chmod("ops/"+opHex, 0o770)(t, dir)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := layout(t)
			change(t, dir)
			if s, err := open(dir, os.Getuid()); err == nil {
				_ = s.Close()
				t.Fatal("opened")
			}
		})
	}
	dir := layout(t)
	if s, err := open(dir, os.Getuid()+1); err == nil {
		_ = s.Close()
		t.Error("foreign owner accepted")
	}
	for _, path := range []string{"relative", dir + "/../store", dir + "/"} {
		if _, err := open(path, os.Getuid()); err == nil {
			t.Errorf("%q accepted", path)
		}
	}
}

// Whoever can change a directory above the store can replace the store.
func TestOpenChecksTheParents(t *testing.T) {
	dir := t.TempDir()
	if err := checkParent(dir, os.Getuid()); err != nil {
		t.Fatalf("control: %v", err)
	}
	if err := checkParent(dir, os.Getuid()+1); !errors.Is(err, ErrUnsafe) {
		t.Errorf("foreign parent: %v", err)
	}
	if err := os.Symlink(dir, dir+"/link"); err != nil {
		t.Fatal(err)
	}
	if err := checkParent(dir+"/link", os.Getuid()); !errors.Is(err, ErrUnsafe) {
		t.Errorf("symlinked parent: %v", err)
	}
	installed := layout(t)
	if err := os.Chmod(filepath.Dir(installed), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := checkParent(filepath.Dir(installed), os.Getuid()); !errors.Is(err, ErrUnsafe) {
		t.Errorf("world-writable parent: %v", err)
	}
	s, err := Open(installed, layout(t))
	if err == nil {
		_ = s.Close()
	}
	if !errors.Is(err, ErrUnsafe) || !strings.Contains(err.Error(), "parent ") {
		t.Errorf("Open below a world-writable directory: %v", err)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

// link moves path away and leaves a symlink to it.
func link(t *testing.T, path string) {
	t.Helper()
	if err := os.Rename(path, path+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".real", path); err != nil {
		t.Fatal(err)
	}
}

// A record that is not the broker's own private regular file is an error,
// never "not found": a missing guard and an unreadable one differ.
func TestUnsafeRecordIsNeitherReadNorMissing(t *testing.T) {
	for name, change := range map[string]func(*testing.T, string){
		"symlink":  link,
		"dangling": func(t *testing.T, p string) { link(t, p); _ = os.Remove(p + ".real") },
		"hardlink": func(t *testing.T, p string) {
			if err := os.Link(p, filepath.Join(filepath.Dir(filepath.Dir(p)), "elsewhere")); err != nil {
				t.Fatal(err)
			}
		},
		"writable": func(t *testing.T, p string) {
			if err := os.Chmod(p, 0o620); err != nil {
				t.Fatal(err)
			}
		},
		"directory": func(t *testing.T, p string) { _ = os.Remove(p); mkdir(t, p) },
		"fifo": func(t *testing.T, p string) {
			if err := errors.Join(os.Remove(p), unix.Mkfifo(p, 0o600)); err != nil {
				t.Fatal(err)
			}
		},
		"oversized": func(t *testing.T, p string) {
			if err := os.Truncate(p, maxFile+1); err != nil {
				t.Fatal(err)
			}
		},
		"guard directory gone": func(t *testing.T, p string) {
			if err := os.Rename(filepath.Dir(p), filepath.Dir(p)+".gone"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := layout(t)
			s := mustOpen(t, dir)
			mustPut(t, s, guard, "one")
			change(t, filepath.Join(dir, guard))
			if b, err := s.Get(guard); err == nil || errors.Is(err, fencebroker.ErrNotFound) {
				t.Fatalf("Get = %q, %v", b, err)
			}
		})
	}
	s := mustOpen(t, layout(t))
	if err := s.Put(guard, make([]byte, maxFile+1)); !errors.Is(err, ErrSize) {
		t.Errorf("oversized Put: %v", err)
	}
}

func TestListRefusesForeignEntries(t *testing.T) {
	for _, name := range []string{"ops/" + opHex + "/other", "audit/2.bin", "guard/notes", "attest/x.bin"} {
		dir := layout(t)
		s := mustOpen(t, dir)
		mustPut(t, s, request, "one")
		write(t, filepath.Join(dir, name), "")
		top, _, _ := strings.Cut(name, "/")
		if got, err := s.List(top + "/"); !errors.Is(err, ErrName) {
			t.Errorf("%s listed: %q %v", name, got, err)
		}
	}
	// A crash between the directory and its first record is no operation yet.
	dir := layout(t)
	s := mustOpen(t, dir)
	mkdir(t, filepath.Join(dir, "ops", opHex))
	if got, err := s.List("ops/"); err != nil || len(got) != 0 {
		t.Errorf("empty operation: %q %v", got, err)
	}
	mustPut(t, s, request, "one")
}

// The inhibition lock is inside one broker process, so a second one over the
// same store is refused until the first is gone.
func TestOneBrokerPerStore(t *testing.T) {
	dir := layout(t)
	s := mustOpen(t, dir)
	if _, err := open(dir, os.Getuid()); !errors.Is(err, ErrLocked) {
		t.Fatalf("second open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("allowlist.bin"); !errors.Is(err, ErrClosed) {
		t.Errorf("Get after Close: %v", err)
	}
	if err := s.Put(guard, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("Put after Close: %v", err)
	}
	if _, err := s.List("ops/"); !errors.Is(err, ErrClosed) {
		t.Errorf("List after Close: %v", err)
	}
	mustOpen(t, dir)
}

// trace records the store's durability calls and can fail one of them.
type trace struct {
	log  []string
	fail string
}

var errDisk = errors.New("disk failed")

func (tr *trace) install(s *Store) {
	step := func(name string) error {
		tr.log = append(tr.log, name)
		if tr.fail != "" && name == tr.fail {
			return errDisk
		}
		return nil
	}
	s.sync = func(f *os.File) error {
		return errors.Join(step("sync "+f.Name()), f.Sync())
	}
	s.rename = func(from int, old string, to int, name string) error {
		if err := step("rename " + name); err != nil {
			return err
		}
		return unix.Renameat(from, old, to, name)
	}
}

// Put returns only after the bytes, then the name, then every directory up
// to the store's root are synced, so a new operation directory is durable.
func TestPutOrdersItsSyncs(t *testing.T) {
	s := mustOpen(t, layout(t))
	tr := &trace{}
	tr.install(s)
	mustPut(t, s, state, "one")
	wantLog := []string{"sync .put.tmp", "rename state", "sync ops/" + opHex, "sync ops", "sync ."}
	if !slices.Equal(tr.log, wantLog) {
		t.Fatalf("log %q, want %q", tr.log, wantLog)
	}
	tr.log = nil
	mustPut(t, s, "ordinal", "one")
	if wantLog = []string{"sync .put.tmp", "rename ordinal", "sync ."}; !slices.Equal(tr.log, wantLog) {
		t.Fatalf("log %q, want %q", tr.log, wantLog)
	}
	// The same immutable bytes again: maybe never synced, so synced now.
	mustPut(t, s, attest, "one")
	tr.log = nil
	mustPut(t, s, attest, "one")
	if wantLog = []string{"sync attest", "sync ."}; !slices.Equal(tr.log, wantLog) {
		t.Fatalf("log %q, want %q", tr.log, wantLog)
	}
}

// Before the rename a failure changes nothing. From the rename on nobody
// knows what is durable, so the store answers nothing more until reopened.
func TestFailedPut(t *testing.T) {
	for step, poisoned := range map[string]bool{
		"sync .put.tmp": false, "rename " + filepath.Base(guard): true, "sync guard": true, "sync .": true,
	} {
		t.Run(step, func(t *testing.T) {
			dir := layout(t)
			s := mustOpen(t, dir)
			mustPut(t, s, guard, "one")
			tr := &trace{fail: step}
			tr.install(s)
			if err := s.Put(guard, []byte("two")); !errors.Is(err, errDisk) {
				t.Fatalf("Put: %v", err)
			}
			tr.fail = ""
			b, err := s.Get(guard)
			if !poisoned {
				if err != nil || string(b) != "one" {
					t.Fatalf("Get = %q, %v", b, err)
				}
				mustPut(t, s, guard, "three")
				return
			}
			_, listErr := s.List("guard/")
			putErr := s.Put(guard, []byte("three"))
			for _, err := range []error{err, listErr, putErr} {
				if !errors.Is(err, ErrBroken) {
					t.Errorf("answered after a failed write: %v", err)
				}
			}
			_ = s.Close()
			if b, err := mustOpen(t, dir).Get(guard); err != nil || string(b) != "one" && string(b) != "two" {
				t.Fatalf("after reopen: %q %v", b, err)
			}
		})
	}
}

// A killed broker can leave a renamed record whose directory was never
// synced. Open syncs every directory before anything is read.
func TestOpenSyncsWhatAKilledBrokerLeft(t *testing.T) {
	dir := layout(t)
	s := mustOpen(t, dir)
	mustPut(t, s, request, "one")
	_ = s.Close()
	write(t, filepath.Join(dir, tempName), "half a rec")
	var log []string
	s, err := openWith(dir, os.Getuid(), layoutDirs, func(f *os.File) error { log = append(log, f.Name()); return f.Sync() })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	slices.Sort(log)
	if wantLog := []string{".", "attest", "audit", "guard", "ops", "ops/" + opHex}; !slices.Equal(log, wantLog) {
		t.Fatalf("synced %q, want %q", log, wantLog)
	}
	mustPut(t, s, guard, "one") // over the leftover temporary file
	if _, err := os.Lstat(filepath.Join(dir, tempName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temporary file: %v", err)
	}
	_ = s.Close()
	if _, err := openWith(dir, os.Getuid(), layoutDirs, func(*os.File) error { return errDisk }); !errors.Is(err, errDisk) {
		t.Fatalf("unsynced store opened: %v", err)
	}
}

func TestConcurrentUse(t *testing.T) {
	s := mustOpen(t, layout(t))
	mustPut(t, s, guard, strings.Repeat("a", 4096))
	done := make(chan error, 8)
	for i := range 8 {
		go func() {
			var err error
			for n := range 40 {
				if i%2 == 0 {
					err = errors.Join(err, s.Put(guard, bytes.Repeat([]byte{'a' + byte(n%26)}, 4096)))
					continue
				}
				b, gerr := s.Get(guard)
				if gerr != nil || len(b) != 4096 || bytes.Count(b, b[:1]) != 4096 {
					err = errors.Join(err, fmt.Errorf("torn read of %d bytes: %w", len(b), gerr))
				}
			}
			done <- err
		}()
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

// N1: a write-once record that cannot be read is refused, not replaced.
func TestUnreadableEvidenceIsNotReplaced(t *testing.T) {
	for _, name := range []string{request, attest, audit} {
		dir := layout(t)
		s := mustOpen(t, dir)
		mustPut(t, s, name, "one")
		path := filepath.Join(dir, name)
		if err := os.Link(path, filepath.Join(dir, "second")); err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"one", "two"} {
			if err := s.Put(name, []byte(text)); !errors.Is(err, ErrUnsafe) {
				t.Errorf("%s = %q: %v", name, text, err)
			}
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != "one" {
			t.Errorf("%s now %q %v", name, b, err)
		}
	}
}

// N1: every directory above the store counts, not only the nearest.
func TestOpenChecksEveryParent(t *testing.T) {
	if got, want := parents("/var/db/store"), []string{"/var/db", "/var", "/"}; !slices.Equal(got, want) {
		t.Fatalf("parents %q, want %q", got, want)
	}
	outer := t.TempDir()
	dir := filepath.Join(outer, "a/b/store")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outer, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := checkParents(dir, os.Getuid()); !errors.Is(err, ErrUnsafe) || !strings.Contains(err.Error(), "parent "+outer+" ") {
		t.Errorf("checkParents: %v", err)
	}
}

// N1: the helper's supervisor outlives the broker, so no child may inherit a
// directory and with it the lock.
func TestDirectoriesCloseOnExec(t *testing.T) {
	seen := 0
	s, err := openWith(layout(t), os.Getuid(), layoutDirs, func(f *os.File) error {
		seen++
		if flags, err := unix.FcntlInt(f.Fd(), unix.F_GETFD, 0); err != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Errorf("%s: flags %x %v", f.Name(), flags, err)
		}
		return f.Sync()
	})
	if err != nil {
		t.Fatal(err)
	}
	mustPut(t, s, request, "one")
	if err := s.Close(); err != nil || seen < 9 {
		t.Fatalf("%d files seen, %v", seen, err)
	}
}

// N2: only tests may skip the owner and parent checks or the copy.
func TestOnlyTestsOpenUnprivileged(t *testing.T) {
	const root = "../../.."
	if _, err := os.Stat(root + "/go.mod"); err != nil {
		t.Fatal(err)
	}
	files, declared := 0, 0
	for _, top := range []string{"cmd", "internal", "tools"} {
		if err := filepath.WalkDir(filepath.Join(root, top), func(p string, _ os.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			files++
			b, err := os.ReadFile(p)
			own := strings.HasSuffix(filepath.Dir(p), "internal/fencebroker/filestore")
			for line := range strings.Lines(string(b)) {
				switch {
				case forTest.MatchString(line):
					t.Errorf("%s: %s", p, line)
				case !strings.Contains(line, "Unprivileged") || !own && !unprivileged.MatchString(line):
				case own && strings.HasPrefix(line, "func "):
					declared++
				case !own || !strings.HasPrefix(line, "//"):
					t.Errorf("%s: %s", p, line)
				}
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if files < 100 || declared != 6 {
		t.Fatalf("%d files checked, %d declarations", files, declared)
	}
}

var (
	unprivileged = regexp.MustCompile(`(Open|OpenCopied|Read|ReadFile|Exclude|CheckFolder)Unprivileged\b`)
	// forTest is the inventory of the package collateral over any reader, also one that checks nothing.
	forTest = regexp.MustCompile(`\.NewForTest\b`)
)

// N4: a state alone means that its request was lost.
func TestListRefusesAStateWithoutItsRequest(t *testing.T) {
	s := mustOpen(t, layout(t))
	mustPut(t, s, state, "one")
	if got, err := s.List("ops/"); !errors.Is(err, fencebroker.ErrIncident) {
		t.Errorf("listed %q %v", got, err)
	}
}

// N8: the lock follows the directory. A broker whose directory is no longer
// the one at its path stops, for good.
func TestReplacedStoreAnswersNothing(t *testing.T) {
	for name, call := range map[string]func(*Store) error{
		"Get":  func(s *Store) error { _, err := s.Get(guard); return err },
		"Put":  func(s *Store) error { return s.Put(guard, []byte("two")) },
		"List": func(s *Store) error { _, err := s.List("guard/"); return err },
	} {
		for _, again := range []bool{true, false} {
			dir := layout(t)
			s := mustOpen(t, dir)
			mustPut(t, s, guard, "one")
			if err := os.Rename(dir, dir+".old"); err != nil {
				t.Fatal(err)
			}
			if again {
				if err := os.Rename(layout(t), dir); err != nil {
					t.Fatal(err)
				}
			}
			if err := call(s); !errors.Is(err, ErrReplaced) || errors.Is(err, fencebroker.ErrNotFound) {
				t.Errorf("%s, replaced %v: %v", name, again, err)
			}
			if b, err := os.ReadFile(filepath.Join(dir+".old", guard)); err != nil || string(b) != "one" {
				t.Errorf("%s: guard %q %v", name, b, err)
			}
			if again {
				continue
			}
			if err := os.Rename(dir+".old", dir); err != nil {
				t.Fatal(err)
			}
			if err := call(s); !errors.Is(err, ErrReplaced) {
				t.Errorf("%s after the directory came back: %v", name, err)
			}
		}
	}
}

// The path can change between opening the directory and locking it. Opening
// then fails before it touches the directory.
func TestStoreReplacedWhileOpening(t *testing.T) {
	dir := layout(t)
	root, err := openDir(unix.AT_FDCWD, dir, ".", os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := os.Rename(dir, dir+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(layout(t), dir); err != nil {
		t.Fatal(err)
	}
	s := &Store{path: dir, root: root, uid: os.Getuid(), rename: unix.Renameat, sync: func(f *os.File) error {
		t.Errorf("synced %s", f.Name())
		return nil
	}}
	if err := s.start(); !errors.Is(err, ErrReplaced) {
		t.Errorf("start: %v", err)
	}
}

// A file outside the store is read by the rules for a record in it.
func TestReadFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	name := filepath.Join(dir, "file")
	for what, c := range map[string]struct {
		change func()
		want   error
	}{
		"safe":           {func() {}, nil},
		"group writable": {func() { chmod(t, name, 0o620) }, ErrUnsafe},
		"second link": {func() {
			if err := os.Link(name, name+"2"); err != nil {
				t.Fatal(err)
			}
		}, ErrUnsafe},
		"symlink":   {func() { link(t, name) }, noFollow},
		"directory": {func() { move(t, name); mkdir(t, name) }, ErrUnsafe},
		"missing":   {func() { move(t, name) }, unix.ENOENT},
		"oversized": {func() { write(t, name, strings.Repeat("x", maxFile+1)) }, ErrSize},
	} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		mkdir(t, dir)
		write(t, name, "text")
		c.change()
		b, err := ReadFileUnprivileged(name)
		if !errors.Is(err, c.want) || (err == nil) != (string(b) == "text") {
			t.Errorf("%s: %d bytes, %v", what, len(b), err)
		}
	}
	// The real one also looks at the path and at every directory above.
	for _, bad := range []string{"file", dir + "/../file", "/"} {
		if _, err := ReadFile(bad); !errors.Is(err, ErrUnsafe) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	mkdir(t, dir+"/open")
	chmod(t, dir+"/open", 0o777)
	write(t, dir+"/open/file", "text")
	if _, err := ReadFile(dir + "/open/file"); !errors.Is(err, ErrUnsafe) {
		t.Errorf("below a directory of everybody: %v", err)
	}
}
