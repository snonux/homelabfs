package nfsdev

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsbudget"
)

const (
	pointerChildEnv  = "HFS_DC5_CHILD"
	pointerChildExit = 78
)

// request runs one command as the volume's owner.
func request(t *testing.T, v *Volume, c fsapi.Command) fsapi.Result {
	t.Helper()
	c.Mount, c.Generation = v.Info.Volume, v.Info.Generation
	r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
	if err := v.Service.Dispatch(t.Context(), r, c); err != nil {
		t.Fatal(err)
	}
	got, err := r.Completion().Wait(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got.Code != fsapi.OK {
		t.Fatalf("operation %d: %v; %+v", c.Operation, got.Code, v.Service.Trim())
	}
	return got
}

func create(t *testing.T, v *Volume, name string) fsapi.Result {
	t.Helper()
	return request(t, v, fsapi.Command{Operation: fsapi.Create, Parent: v.Info.Root, Name: name, Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
}

func block(i int) []byte { return bytes.Repeat([]byte{byte(i + 1)}, 64<<10) }

const pointerWrites = 60 // more than three of the 1 MiB segments

// history writes several closed segments of journal with Trim off. The last
// write is what every later start must serve. orphans files are removed
// while a front end holds them, so the next start has them to reclaim.
func history(t *testing.T, dir string, open func(context.Context, string, nfsbudget.Budget) (*Volume, error), orphans int) {
	t.Helper()
	v, err := open(t.Context(), dir, nfsbudget.Default())
	if err != nil {
		t.Fatal(err)
	}
	v.Reclamation.SetReferences(func(fsapi.ObjectID) bool { return true })
	h := create(t, v, "kept").Handle
	for i := range pointerWrites {
		request(t, v, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: block(i)})
	}
	for i := range orphans {
		name := fmt.Sprintf("orphan%d", i)
		r := create(t, v, name)
		request(t, v, fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
		request(t, v, fsapi.Command{Operation: fsapi.Unlink, Parent: v.Info.Root, Name: name})
		request(t, v, fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
}

// sourceFiles lists the closed segments: a rotation renames the open one.
func sourceFiles(t *testing.T, dir string) (files []string) {
	t.Helper()
	err := filepath.WalkDir(filepath.Join(dir, "source"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasSuffix(p, "-open.hfj") {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func openTrimmed(t *testing.T, dir string, reg *failpoint.Registry) (*Volume, error) {
	return OpenTrimming(t.Context(), dir, nfsbudget.Default(), TrimSizes{IntervalBytes: 1 << 10, Failpoints: reg})
}

// TestKillBeforeReusePointer (task dc5): the first start with Trim on over
// a journal that no kept index covers builds a new workspace, and is killed
// before REUSE names it. No segment may be gone then: a next start knows
// only what REUSE names, and without it needs the journal from genesis.
// Before the pointer came first, the cases with orphans failed: the sweep's
// last commit trimmed. Those without passed, for the start's verification
// had waited for the replay's commits; they stay as a guard.
func TestKillBeforeReusePointer(t *testing.T) {
	for _, tc := range []struct {
		name    string
		orphans int
		refused bool // REUSE names an older workspace whose index is gone
	}{{"no pointer", 0, false}, {"no pointer, orphans", 40, false}, {"refused workspace", 0, true}, {"refused workspace, orphans", 40, true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "vol")
			if err := Init(t.Context(), dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.refused {
				history(t, dir, OpenReusing, tc.orphans)
				name, err := readReusePointer(dir)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(filepath.Join(dir, "workspaces", name, "data", "index.db")); err != nil {
					t.Fatal(err)
				}
			} else {
				history(t, dir, OpenWithBudget, tc.orphans)
			}
			before := sourceFiles(t, dir)
			killAtPointer(t, dir)
			for _, p := range before {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("trimmed before the pointer was durable: %v", err)
				}
			}
			v, err := openTrimmed(t, dir, nil)
			if err != nil {
				t.Fatalf("the start after the kill: %v", err)
			}
			defer func() {
				if err := v.Close(); err != nil {
					t.Error(err)
				}
			}()
			checkKept(t, v)
			waitTrim(t, v)
		})
	}
}

func checkKept(t *testing.T, v *Volume) {
	t.Helper()
	id := request(t, v, fsapi.Command{Operation: fsapi.Lookup, Parent: v.Info.Root, Name: "kept"}).Attr.Object
	h := request(t, v, fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
	want := block(pointerWrites - 1)
	if got := request(t, v, fsapi.Command{Operation: fsapi.Read, Handle: h, Size: int64(len(want))}); !bytes.Equal(got.Data, want) {
		t.Fatalf("read %d bytes, not the last write", len(got.Data))
	}
	request(t, v, fsapi.Command{Operation: fsapi.Release, Handle: h})
}

// waitTrim shows that the trim does open after the pointer.
func waitTrim(t *testing.T, v *Volume) {
	t.Helper()
	h := create(t, v, "more").Handle
	for i := 0; v.Service.Trim().Trims == 0; i++ {
		if i == 2000 {
			t.Fatalf("no trim after the pointer: %+v", v.Service.Trim())
		}
		request(t, v, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte{byte(i)}})
	}
}

func killAtPointer(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestKillBeforeReusePointerChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), pointerChildEnv+"="+dir)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != pointerChildExit {
		t.Fatalf("the child did not die before the pointer: %v\n%s", err, out)
	}
}

// TestKillBeforeReusePointerChild opens the volume, stops before the
// pointer, gives every commit in flight and its trim time to end, and dies
// without any cleanup. It does nothing in a normal run.
func TestKillBeforeReusePointerChild(t *testing.T) {
	dir := os.Getenv(pointerChildEnv)
	if dir == "" {
		t.Skip("child: run only by TestKillBeforeReusePointer")
	}
	reg, ctl := failpoint.NewForTesting()
	at, err := ctl.Enable(failpoint.NFSDevReusePointer, failpoint.Rule{Action: failpoint.Block})
	if err != nil {
		t.Fatal(err)
	}
	// A slow disk: the last commit of the replay or of the start sweep is
	// then still running when the start ends, and its trim follows it.
	if _, err := ctl.Enable(failpoint.StorageCommitReread, failpoint.Rule{Action: failpoint.Sleep, Duration: 100 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	go func() {
		<-at.Triggered()
		time.Sleep(500 * time.Millisecond)
		os.Exit(pointerChildExit)
	}()
	v, err := openTrimmed(t, dir, reg)
	t.Fatalf("the open passed the blocked point: %v, %v", v, err)
}
