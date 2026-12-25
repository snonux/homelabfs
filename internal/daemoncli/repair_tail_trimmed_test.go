package daemoncli

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/keptstore"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9c5, "A kept store" in docs/design/Torn-tail-repair.md: volume-repair-tail on
// a volume that keeps its store across starts, and has trimmed its journal.

// trimSegment is small, so that few files already trim the journal.
const trimSegment = 256 << 10

// trimInterval is the checkpoint interval of these volumes; the redo bound is ten of
// it. The service keeps what a kill leaves behind the last durable checkpoint within
// two steps (fsservice, redoDue), and a step is less than a quarter of the bound and
// one command. So two steps fit the bound only while a command is at most a quarter
// of it. A file here is one write of 32 KiB: with an interval of 4 KiB (a bound of
// 40960 bytes) two such writes behind the checkpoint, 69854 bytes, were refused at the
// next start, in about 1 of 70 runs under load, when the kill came before the second
// commit was durable. TestTheTrimmedVolumesFitTheRedoBound holds the sizes to the rule.
const trimInterval = 16 << 10

// openTrimmed starts the volume with Reuse and Trim and sizes that no key sets: from
// the kept store if there is a pointer, and never from another one.
func openTrimmed(ctx context.Context, c Config) (_ *localService, retErr error) {
	v, err := inspectVolume(c)
	if err != nil {
		return nil, err
	}
	l := &localService{faults: &testFaults{}}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, l.closeAfter(retErr))
		}
	}()
	if l.lock, err = lockVolume(c); err != nil {
		return nil, err
	}
	fc, err := serviceConfig(v)
	if err != nil {
		return nil, err
	}
	workspaces := filepath.Join(c.VolumeDir, "workspaces")
	generation, err := freshID()
	if err != nil {
		return nil, err
	}
	name, err := keptstore.Read(workspaces)
	if err != nil {
		return nil, err
	}
	fresh := name == ""
	if fresh {
		name = generation.String()
	}
	paths, parents := workspacePaths(c, name)
	if fresh {
		for _, dir := range append(parents, paths[2:]...) {
			if err = createPrivate(dir); err != nil {
				return nil, err
			}
		}
	}
	for _, dir := range paths {
		root, err := vfs.NewOS(ctx, dir)
		if err != nil {
			return nil, err
		}
		l.roots = append(l.roots, root)
	}
	fc.Source, fc.Reservations = l.roots[0], l.roots[1]
	fc.Workspace = fsservice.Workspace{ID: generation, Data: l.roots[2], Journal: l.roots[3], Progress: l.roots[4]}
	fc.Limits.LogicalBytes = 64 << 20
	fc.Segment.MaximumBytes = trimSegment
	fc.Storage.Reuse, fc.Storage.Trim, fc.Storage.IntervalBytes = true, true, trimInterval
	if trimmedFailpoints != nil {
		fc.Storage.Failpoints = trimmedFailpoints
	}
	fc.WorkspaceReady = func(ctx context.Context) error {
		if !fresh {
			return nil
		}
		dir, err := vfs.NewOS(ctx, workspaces)
		if err != nil {
			return err
		}
		for _, d := range append(paths[2:], filepath.Join(workspaces, name)) {
			if err = syncDir(d); err != nil {
				return errors.Join(err, dir.Close())
			}
		}
		return errors.Join(vfs.PublishFile(ctx, dir, keptstore.Pointer+".tmp", keptstore.Pointer, []byte(name+"\n"), nil), dir.Close())
	}
	if l.service, err = fsservice.New(ctx, fc); err != nil {
		return nil, err
	}
	if !fresh && !l.service.Reuse().Reused {
		return nil, fmt.Errorf("the kept store was not reused: %+v", l.service.Reuse())
	}
	return l, nil
}

// TestTheTrimmedVolumesFitTheRedoBound: every frame that the fixture's child wrote,
// with the SEAL of its step, is at most a quarter of the redo bound, so that two
// steps behind a checkpoint always fit and a start after any kill is not refused for
// its suffix. The largest frame is measured, not assumed.
func TestTheTrimmedVolumesFitTheRedoBound(t *testing.T) {
	c, _ := fixtureConfig(t)
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	runTailChild(t, tailChild{Config: c, Files: trimmedFiles})
	names, err := filepath.Glob(filepath.Join(c.VolumeDir, "source", "segments", "*", "*", "*", "*", "owner", "*.hfj"))
	if err != nil || len(names) < 2 {
		t.Fatal(names, err)
	}
	const seal = 228
	var largest int
	for _, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for rest := raw; len(rest) > 0; {
			n := int(binary.BigEndian.Uint32(rest[20:]))
			largest = max(largest, n)
			rest = rest[n:]
		}
	}
	_, data := tailFile(0)
	if largest < len(data) {
		t.Fatalf("the largest frame has %d bytes, a file %d: the frames were not read", largest, len(data))
	}
	_, bound := apply.RedoBound(storage.Config{IntervalBytes: trimInterval})
	if int64(largest+seal) > bound/4 {
		t.Fatalf("a frame of %d bytes with its SEAL is over a quarter of the redo bound of %d bytes: two steps behind a checkpoint may not fit", largest, bound)
	}
	if _, old := apply.RedoBound(storage.Config{IntervalBytes: 4 << 10}); int64(largest+seal) <= old/4 {
		t.Fatalf("a frame of %d bytes would fit a bound of %d: this test holds nothing", largest, old)
	}
}

// trimmedFailpoints is set only in the process that is killed (TestTailChild).
var trimmedFailpoints *failpoint.Registry

const tailChildEnv = "HFS_TAIL_CHILD"

// tailChild is what a child process does before it kills itself.
type tailChild struct {
	Config  Config
	File    string         // of the configuration
	Files   int            // write these to a volume that trims,
	Behind  bool           // and more, until a full segment is behind the checkpoint, or
	Confirm string         // make this cut
	Point   failpoint.Name // until this step
	Nth     uint64
}

// TestTailChild is the process that is killed. It does nothing in a normal run.
func TestTailChild(t *testing.T) {
	raw := os.Getenv(tailChildEnv)
	if raw == "" {
		t.Skip("run only as a child of the tests below")
	}
	var do tailChild
	if err := json.Unmarshal([]byte(raw), &do); err != nil {
		t.Fatal(err)
	}
	if do.Confirm != "" {
		reg, ctl := failpoint.NewForTesting()
		a, err := ctl.Enable(do.Point, failpoint.Rule{Action: failpoint.Block, Nth: do.Nth})
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-a.Triggered()
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		}()
		repairFailpoints = reg
		_, err = repairTailCLI(t, do.File, do.Confirm)
		t.Fatalf("not killed: %v", err)
	}
	reg, ctl := failpoint.NewForTesting()
	trimmedFailpoints = reg
	l, err := openTrimmed(t.Context(), do.Config)
	if err != nil {
		t.Fatal(err)
	}
	putTailFiles(t, l, 0, do.Files-1)
	for end := time.Now().Add(10 * time.Second); l.service.Trim().Removed == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("nothing was trimmed: %+v", l.service.Trim())
		}
	}
	if do.Behind {
		go killBehind(t, l, do.Config, ctl)
		putTailFiles(t, l, do.Files, do.Files+200)
		t.Fatal("no commit was behind a full segment")
	}
	putTailFiles(t, l, do.Files-1, do.Files)
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
}

// killBehind kills this process in the first commit that finds a full segment after
// the next floor of the durable record. A commit at its C3 is not durable yet, so the
// kill leaves that segment behind the checkpoint, on a machine of any speed.
func killBehind(t *testing.T, l *localService, c Config, ctl *failpoint.Control) {
	arm := func() *failpoint.Activation {
		a, err := ctl.Enable(failpoint.StorageCommitFloorChosen, failpoint.Rule{Action: failpoint.Block})
		if err != nil {
			panic(err)
		}
		return a
	}
	for held := arm(); ; {
		<-held.Triggered()
		next := storage.MarkSequence(l.service.Status().Catalog.NextFloor)
		names, _ := filepath.Glob(filepath.Join(c.VolumeDir, "source", "segments", "*", "*", "*", "*", "owner", "*.hfj"))
		for _, name := range names {
			var first, last uint64
			if n, _ := fmt.Sscanf(filepath.Base(name), "%020d-%020d", &first, &last); n == 2 && first > next {
				_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			}
		}
		done := held
		held = arm()
		done.Release()
	}
}

func runTailChild(t *testing.T, do tailChild) {
	t.Helper()
	raw, err := json.Marshal(do)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestTailChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), tailChildEnv+"="+string(raw))
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("not killed: %v\n%s", err, out)
	}
}

const trimmedFiles = 24

// tornTrimmed is a volume whose journal was trimmed while a process served it. The
// process was killed after n acknowledged files, and half a frame is behind them.
func tornTrimmed(t *testing.T) (Config, string) {
	t.Helper()
	return tornTrimmedBy(t, tailChild{Files: trimmedFiles})
}

func tornTrimmedBy(t *testing.T, do tailChild) (Config, string) {
	t.Helper()
	c, config := fixtureConfig(t)
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	do.Config, do.File = c, config
	runTailChild(t, do)
	halfFrame(t, c, trimSegment)
	requireTrimmed(t, c)
	return c, config
}

func requireTrimmed(t *testing.T, c Config) {
	t.Helper()
	first, err := filepath.Glob(filepath.Join(c.VolumeDir, "source", "segments", "*", "*", "*", "*", "owner", "00000000000000000001-*"))
	if err != nil || len(first) != 0 {
		t.Fatalf("the journal still has its beginning: %v, %v", first, err)
	}
}

// storeBytes is workspaces/ with the pointer: the kind, mode, size, mtime and bytes of
// each entry. A link is not followed.
func storeBytes(t *testing.T, c Config) map[string]string {
	t.Helper()
	files := map[string]string{}
	root := filepath.Join(c.VolumeDir, "workspaces")
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		var raw []byte
		if info.Mode().IsRegular() {
			raw, err = os.ReadFile(p)
		}
		files[p] = fmt.Sprintf("%v %d %d %s", info.Mode(), info.Size(), info.ModTime().UnixNano(), raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func requireSameStore(t *testing.T, c Config, before map[string]string) {
	t.Helper()
	now := storeBytes(t, c)
	for name, b := range before {
		if now[name] != b {
			t.Fatalf("%s of the kept store changed", name)
		}
	}
	if len(now) != len(before) {
		t.Fatalf("%d entries in workspaces, before %d", len(now), len(before))
	}
}

// requireTrimmedServes starts twice from the kept store and reads everything.
func requireTrimmedServes(t *testing.T, c Config, n int) {
	t.Helper()
	for range 2 {
		l, err := openTrimmed(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		checkTailFiles(t, l, n)
		if err = l.close(); err != nil {
			t.Fatal(err)
		}
	}
}

// TestRepairTailTrimmed is the good case, with what the runbook adds for it. A start
// that finds no pointer to the store refuses such a volume and harms nothing. The
// daemon's own starts, with the key trim and without: TestTrimKilledHalfFrame.
func TestRepairTailTrimmed(t *testing.T) {
	c, config := tornTrimmed(t)
	if _, err := openTrimmed(t.Context(), c); !strings.Contains(fmt.Sprint(err), fsservice.TailRunbook) {
		t.Fatalf("start: %v", err)
	}
	store := storeBytes(t, c)
	_, before := openSegment(t, c)
	plan, err := repairTailCLI(t, config, "")
	if err != nil {
		t.Fatal(err)
	}
	_, warning, _ := strings.Cut(plan, "\n\n")
	warning, _, _ = strings.Cut(warning, "\n\n")
	inRunbook(t, c, warning)
	_, checked, _ := strings.Cut(plan, "checked: ")
	checked, _, _ = strings.Cut(checked, "\n")
	inRunbook(t, c, "checked: "+checked)
	if _, now := openSegment(t, c); !bytes.Equal(now, before) {
		t.Fatal("the dry run changed the journal")
	}
	done, err := repairTailCLI(t, config, planDigest(t, plan))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(done, "done: ") || !strings.HasSuffix(done, "\n\n"+warning+"\n") {
		t.Fatalf("done without the warning of the plan: %s", done)
	}
	requireSameStore(t, c, store)
	pointer := filepath.Join(c.VolumeDir, "workspaces", keptstore.Pointer)
	away := filepath.Join(t.TempDir(), keptstore.Pointer)
	if err = os.Rename(pointer, away); err != nil {
		t.Fatal(err)
	}
	if l, err := openLocal(t.Context(), c); err == nil {
		t.Fatal(errors.Join(errors.New("a start without the store serves a trimmed volume"), l.close()))
	}
	if err = os.Rename(away, pointer); err != nil {
		t.Fatal(err)
	}
	for name, b := range storeBytes(t, c) {
		if name == filepath.Join(c.VolumeDir, "workspaces") {
			continue // the start made its own workspace beside the store
		}
		if old, ok := store[name]; ok && old != b {
			t.Fatalf("a start without Reuse changed %s", name)
		}
	}
	requireTrimmedServes(t, c, trimmedFiles)
}

// TestRepairTailTrimmedKilled: the command is killed at each step.
func TestRepairTailTrimmedKilled(t *testing.T) {
	c, config := tornTrimmed(t)
	name, whole := openSegment(t, c)
	store := storeBytes(t, c)
	plan, err := repairTailCLI(t, config, "")
	if err != nil {
		t.Fatal(err)
	}
	digest := planDigest(t, plan)
	kill := func(p failpoint.Name, nth uint64) {
		runTailChild(t, tailChild{Config: c, File: config, Confirm: digest, Point: p, Nth: nth})
		requireSameStore(t, c, store)
	}
	steps := []failpoint.Name{failpoint.RepairSynced, failpoint.RepairEvidenceSynced}
	for range 5 {
		steps = append(steps, failpoint.RepairEvidenceWritten)
	}
	for i, p := range steps {
		if err = os.RemoveAll(filepath.Join(c.VolumeDir, "source", "torn-evidence")); err != nil {
			t.Fatal(err)
		}
		kill(p, uint64(max(1, i-1)))
		if _, now := openSegment(t, c); !bytes.Equal(now, whole) {
			t.Fatalf("%s: the journal changed before the evidence was durable", p)
		}
		again, err := repairTailCLI(t, config, "")
		if err != nil || planDigest(t, again) != digest {
			t.Fatalf("%s: second plan %s, %v", p, again, err)
		}
	}
	for _, p := range []failpoint.Name{failpoint.RepairTruncated, failpoint.RepairDone} {
		if err = os.WriteFile(name, whole, 0o600); err != nil {
			t.Fatal(err)
		}
		kill(p, 1)
		if again, err := repairTailCLI(t, config, ""); err != nil || !strings.HasPrefix(again, "no torn tail") {
			t.Fatalf("%s: %s, %v", p, again, err)
		}
	}
	requireTrimmedServes(t, c, trimmedFiles)
}

// TestRepairTailKeptStoreRefuses: whatever is wrong with the pointer or with the
// store behind it, nothing is cut and nothing in it changes.
func TestRepairTailKeptStoreRefuses(t *testing.T) {
	c, config := tornTrimmed(t)
	other, _ := fixtureConfig(t)
	if _, err := initVolume(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	runTailChild(t, tailChild{Config: other, Files: trimmedFiles})
	otherName, err := keptstore.Read(filepath.Join(other.VolumeDir, "workspaces"))
	if err != nil {
		t.Fatal(err)
	}
	workspaces := filepath.Join(c.VolumeDir, "workspaces")
	name, err := keptstore.Read(workspaces)
	if err != nil {
		t.Fatal(err)
	}
	pointer, store := filepath.Join(workspaces, keptstore.Pointer), filepath.Join(workspaces, name)
	point := func(b string) func() error {
		return func() error { return os.WriteFile(pointer, []byte(b), 0o600) }
	}
	empty := "11111111-1111-4111-8111-111111111111"
	index := filepath.Join(store, "data", "index.db")
	for _, x := range []struct {
		name      string
		condition int
		page      bool
		plant     func() error
	}{
		{"pointer-garbage", 7, true, point("x")},
		{"pointer-empty", 7, false, point("")},
		{"pointer-elsewhere", 7, false, point("../../control\n")},
		{"pointer-to-nothing", 7, false, point("22222222-2222-4222-8222-222222222222\n")},
		{"pointer-unreadable", 7, false, func() error { return errors.Join(os.Remove(pointer), os.Mkdir(pointer, 0o700)) }},
		{"pointer-dangling", 7, false, func() error { return errors.Join(os.Remove(pointer), os.Symlink("nowhere", pointer)) }},
		{"pointer-gone", 3, true, func() error { return os.Remove(pointer) }},
		{"store-empty", 7, true, func() error {
			return errors.Join(os.MkdirAll(filepath.Join(workspaces, empty, "data"), 0o700), point(empty+"\n")())
		}},
		{"store-of-another-volume", 7, false, func() error {
			return errors.Join(os.Rename(store, store+".away"), os.CopyFS(store, os.DirFS(filepath.Join(other.VolumeDir, "workspaces", otherName))), private(store))
		}},
		{"index-damaged", 7, false, func() error { return os.WriteFile(index, []byte("damaged"), 0o600) }},
		{"index-0-bytes", 7, false, func() error { return os.Truncate(index, 0) }},
		{"index-one-page", 7, false, func() error { return os.Truncate(index, 4096) }},
		{"index-short", 7, false, func() error { return os.Truncate(index, 4*4096+1) }},
		{"index-gone", 7, false, func() error { return os.Remove(index) }},
	} {
		t.Run(x.name, func(t *testing.T) {
			saved := filepath.Join(t.TempDir(), "workspaces")
			if err := errors.Join(os.CopyFS(saved, os.DirFS(workspaces)), private(saved)); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := errors.Join(os.RemoveAll(workspaces), os.CopyFS(workspaces, os.DirFS(saved)), private(workspaces)); err != nil {
					t.Fatal(err)
				}
			}()
			if _, err := repairTailCLI(t, config, ""); err != nil {
				t.Fatalf("fixture: %v", err)
			}
			if err := x.plant(); err != nil {
				t.Fatal(err)
			}
			_, journal := openSegment(t, c)
			before := storeBytes(t, c)
			for _, confirm := range []string{"", strings.Repeat("0", 64)} {
				_, err := repairTailCLI(t, config, confirm)
				var r *fsservice.TailRefused
				if !errors.As(err, &r) || r.Condition != x.condition {
					t.Fatalf("got %v, want C%d", err, x.condition)
				}
				requireSameStore(t, c, before)
				if t.Log(err); x.page {
					inRunbook(t, c, err.Error())
				}
			}
			if _, now := openSegment(t, c); !bytes.Equal(now, journal) {
				t.Fatal("the journal changed")
			}
			if _, err := os.Stat(filepath.Join(c.VolumeDir, "source", "torn-evidence")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("a refusal left evidence")
			}
		})
	}
}

// private gives a copied tree the modes of a store, which os.CopyFS widens.
func private(root string) error {
	return filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.Type()&os.ModeSymlink != 0 {
			return err
		}
		if d.IsDir() {
			return os.Chmod(p, 0o700)
		}
		return os.Chmod(p, 0o600)
	})
}

// TestRepairTailStoreNamesTheTornFrame (C7): a clean stop made a checkpoint of the
// last frame, so that one was whole and acknowledged. Then its end is lost.
func TestRepairTailStoreNamesTheTornFrame(t *testing.T) {
	c, config := fixtureConfig(t)
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	runTailChild(t, tailChild{Config: c, Files: trimmedFiles})
	requireTrimmedServes(t, c, trimmedFiles)
	name, raw := openSegment(t, c)
	if err := os.Truncate(name, int64(len(raw)-1)); err != nil {
		t.Fatal(err)
	}
	store := storeBytes(t, c)
	_, err := repairTailCLI(t, config, "")
	var r *fsservice.TailRefused
	if !errors.As(err, &r) || r.Condition != 7 {
		t.Fatalf("got %v, want C7", err)
	}
	said, _, _ := strings.Cut(err.Error(), "or an earlier start")
	_, said, _ = strings.Cut(said, "refused: ")
	inRunbook(t, c, said)
	requireSameStore(t, c, store)
	var torn *segment.TornTail
	if _, err = openTrimmed(t.Context(), c); !errors.As(err, &torn) {
		t.Fatalf("start: %v", err)
	}
}

// putTailFiles writes the acknowledged files from to to.
func putTailFiles(t *testing.T, l *localService, from, to int) {
	t.Helper()
	for i := from; i < to; i++ {
		name, data := tailFile(i)
		h := send(t, l, fsapi.Command{Operation: fsapi.Create, Parent: l.service.FrontendInfo().Root, Name: name, Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}).Handle
		send(t, l, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: data})
		send(t, l, fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
}

func checkTailFiles(t *testing.T, l *localService, n int) {
	t.Helper()
	for i := range n {
		name, data := tailFile(i)
		o := send(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: name})
		h := send(t, l, fsapi.Command{Operation: fsapi.Open, Object: o.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}).Handle
		if got := send(t, l, fsapi.Command{Operation: fsapi.Read, Handle: h, Size: 1 << 16}); !bytes.Equal(got.Data, data) {
			t.Fatalf("%s: %d bytes", name, len(got.Data))
		}
		send(t, l, fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
}
