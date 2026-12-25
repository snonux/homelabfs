//go:build linux

package daemoncli

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the independent review of fl5 (77c9d83b). TestReviewFl5F<N>_* are its findings,
// red until settled; the others are guards.

// noLast has no room for LAST.
type noLast struct{ oldspace.FS }

func (f noLast) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if name == oldspace.Pointer+".tmp" {
		return nil, errors.New("no space left on device")
	}
	return f.FS.Open(ctx, name, flag, perm)
}

// A start cannot write LAST, warns and serves for as long as it likes. LAST then still names
// the workspace before. The next start has no room, and removes the newer one: the text says that
// the last workspace from which a start could serve always stays.
func TestReviewFl5F2_AnOldLASTCostsTheNewerWorkspace(t *testing.T) {
	c := removingVolume(t)
	l := swept(t, c)
	first := currentOf(l)
	closeTrimVolume(t, l)
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return noLast{f} }
	l = openVolumeWith(t, c, nfsDefault)
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f }
	second := currentOf(l)
	putTailFiles(t, l, 0, 3)
	closeTrimVolume(t, l)

	space, wait := startSpace, freedWait
	defer func() { startSpace, freedWait = space, wait }()
	freedWait = time.Millisecond
	startSpace = func(context.Context, *vfs.OS) (vfs.Space, error) { return vfs.Space{Total: 1}, nil }
	_, err := openLocalWith(t.Context(), c, nfsDefault)
	t.Logf("%.300v", err)
	if have := workspacesOf(t, c); !slices.Contains(have, second) {
		t.Errorf("%s served last and is gone; %s, which is older, stays: %q", second, first, have)
	}
}

// holding returns the files below dir that hold data.
func holding(t *testing.T, dir string, data []byte) (names []string) {
	t.Helper()
	if err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err == nil && bytes.Contains(raw, data) {
			names = append(names, path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return names
}

// The journal loses its end, which was synced and acknowledged: a disk that lied, or a person who
// put an older journal back. It still reads well. The next start serves without the lost files, and
// removes the workspace that has them.
func TestReviewFl5F3_AJournalThatLostItsEnd(t *testing.T) {
	c := removingVolume(t)
	l := swept(t, c)
	putTailFiles(t, l, 0, 2)
	closeTrimVolume(t, l)
	older := filepath.Join(t.TempDir(), "source")
	if out, err := exec.Command("cp", "-a", sourcePath(c), older).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	l = swept(t, c)
	putTailFiles(t, l, 2, 4)
	closeTrimVolume(t, l)
	_, data := tailFile(3)
	if len(holding(t, workspacesDir(c), data)) == 0 {
		t.Fatal("no workspace holds the file")
	}
	if err := errors.Join(os.Rename(sourcePath(c), sourcePath(c)+".lost"), os.Rename(older, sourcePath(c))); err != nil {
		t.Fatal(err)
	}
	l, err := openLocalWith(t.Context(), c, nfsDefault)
	if err != nil {
		t.Logf("the start sees it: %v", err)
		return
	}
	l.old.work.Wait()
	name, _ := tailFile(3)
	code := try(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: name, Unreferenced: true})
	closeTrimVolume(t, l)
	if left := holding(t, workspacesDir(c), data); len(left) == 0 {
		t.Errorf("an acknowledged file: %v after the start, and the last copy of it went with the old workspace", code)
	}
}

// A person puts the workspace of a failure back from a snapshot, where it still had its marker.
func TestReviewFl5AWorkspaceFromASnapshot(t *testing.T) {
	c := removingVolume(t)
	l := swept(t, c)
	id := currentOf(l)
	dir := filepath.Join(workspacesDir(c), id)
	snapshot := filepath.Join(t.TempDir(), id)
	if out, err := exec.Command("cp", "-a", dir, snapshot).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	l.old.failed() // the marker goes, the evidence stays
	_ = l.close()
	closeTrimVolume(t, swept(t, c))
	if !slices.Contains(workspacesOf(t, c), id) {
		t.Fatal("the evidence is gone")
	}
	if err := os.Rename(dir, dir+".kept"); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cp", "-a", snapshot, dir).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	closeTrimVolume(t, swept(t, c))
	have := workspacesOf(t, c)
	t.Logf("the copy with the marker stays: %v; the one under another name: %v", slices.Contains(have, id), slices.Contains(have, id+".kept"))
	if !slices.Contains(have, id+".kept") {
		t.Error("a renamed workspace is gone")
	}
}

// LAST in every damaged form: nothing goes before a start, and the start after it is as ever.
func TestReviewFl5ADamagedLAST(t *testing.T) {
	c := removingVolume(t)
	closeTrimVolume(t, swept(t, c))
	last := filepath.Join(workspacesDir(c), oldspace.Pointer)
	good, err := os.ReadFile(last)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"empty": "", "half": string(good[:len(good)/2]), "zeros": strings.Repeat("\x00", len(good)), "long": string(good) + "x",
		"another volume": strings.Replace(string(good), c.VolumeID, "aaaaaaaa-0000-4000-8000-000000000001", 1),
		"gone":           "-",
	} {
		t.Run(name, func(t *testing.T) {
			killed := killedStart(t, c)
			if err := os.Remove(last); err != nil {
				t.Fatal(err)
			}
			if text != "-" {
				if err := os.WriteFile(last, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			before := workspacesOf(t, c)
			v, err := inspectVolume(c)
			if err != nil {
				t.Fatal(err)
			}
			fc, err := nfsDefault(v)
			if err != nil {
				t.Fatal(err)
			}
			o, err := openOldWorkspaces(t.Context(), c, fc, keptStart{})
			if err != nil {
				t.Fatal(err)
			}
			if err := o.readJournal(t.Context()); err != nil || o.journal == nil {
				t.Fatal("the journal does not read", err)
			}
			t.Log(o.sweep(t.Context(), rest))
			_ = o.close(nil, false)
			if after := workspacesOf(t, c); !slices.Equal(before, after) {
				t.Fatalf("%q, and before %q", after, before)
			}
			l := swept(t, c)
			if have := workspacesOf(t, c); slices.Contains(have, killed) || !slices.Contains(have, currentOf(l)) {
				t.Errorf("%q", have)
			}
			closeTrimVolume(t, l)
		})
	}
}

// What a client sees while a workspace of 1,000 files goes.
func TestReviewFl5CommandsBesideTheRemoval(t *testing.T) {
	c := removingVolume(t)
	l := openVolumeWith(t, c, nfsDefault)
	root := l.service.FrontendInfo().Root
	const files = 1000
	for i := range files {
		r := request(t, l, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: "f" + time.Duration(i).String(), Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		if r.Code != fsapi.OK {
			t.Fatal(i, r.Code)
		}
		send(t, l, fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
	}
	closeTrimVolume(t, l)
	l = openVolumeWith(t, c, nfsDefault)
	done := make(chan struct{})
	begin := time.Now()
	go func() { l.old.work.Wait(); close(done) }()
	h := send(t, l, fsapi.Command{Operation: fsapi.Create, Parent: l.service.FrontendInfo().Root, Name: "beside", Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true}}).Handle
	measure := func(until func(n int) bool) (took []time.Duration) {
		for n := 0; !until(n); n++ {
			at := time.Now()
			send(t, l, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("x")})
			took = append(took, time.Since(at))
		}
		slices.Sort(took)
		return took
	}
	beside := measure(func(int) bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	lasted := time.Since(begin)
	after := measure(func(n int) bool { return n == 300 })
	of := func(d []time.Duration) (half, most time.Duration) { return d[len(d)/2], d[len(d)-1] }
	if len(beside) == 0 {
		t.Skip("the removal was faster than one write")
	}
	bh, bm := of(beside)
	ah, am := of(after)
	t.Logf("the removal of %d files took %v; %d writes beside it: half within %v, the longest %v; after it %v and %v", files, lasted, len(beside), bh, bm, ah, am)
	if bm > time.Second {
		t.Error("a write waited more than a second")
	}
	begin = time.Now()
	closeTrimVolume(t, l)
	t.Logf("the stop took %v", time.Since(begin))
}

// How long the marker of a failure is there after the failure: a kill in between costs the
// evidence at the next start.
func TestReviewFl5TheMarkerAfterAFailure(t *testing.T) {
	c := removingVolume(t)
	c.EnableTestHooks = true
	var took []time.Duration
	for i := range 10 {
		l := openVolumeWith(t, c, nfsDefault)
		marker := filepath.Join(workspacesDir(c), currentOf(l), oldspace.Marker)
		l.faults.journalBeforeSync.Store(true)
		if code := request(t, l, fsapi.Command{Operation: fsapi.Mkdir, Parent: l.service.FrontendInfo().Root, Name: "lost" + strconv.Itoa(i), Mode: 0o700}).Code; code != fsapi.IO {
			t.Fatal("the fault did nothing")
		}
		at := time.Now() // the client has its answer
		for present(marker) {
			if time.Since(at) > 5*time.Second {
				t.Fatalf("the marker stays; the service is %v, %+v", l.service.State(), l.service.Status().WaitReason)
			}
		}
		l.old.work.Wait()
		took = append(took, time.Since(at))
		_ = l.close()
	}
	slices.Sort(took)
	t.Logf("durably gone %v after the answer in half of the cases, %v at the most", took[5], took[9])
}
