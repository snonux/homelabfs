//go:build linux

package daemoncli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the fourth look at fl5 (0469c527): a removal that began without the rename.
// Its finding I1 is TestKnownGapFL5_EvidencePutBack*, which the text covers; the others are guards.

// restOf is every name below the workspace id with its size, nil when it is gone.
func restOf(t *testing.T, c Config, id string) (all []string) {
	t.Helper()
	top := filepath.Join(workspacesDir(c), id)
	if err := filepath.WalkDir(top, func(path string, e fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == top {
			return nil
		}
		if err != nil {
			return err
		}
		size := ""
		if info, err := e.Info(); err == nil && !e.IsDir() {
			size = " " + time.Duration(info.Size()).String()
		}
		rel, err := filepath.Rel(top, path)
		all = append(all, rel+size)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return all
}

func copyDir(t *testing.T, from, to string) {
	t.Helper()
	if out, err := exec.Command("cp", "-a", from, to).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// putBack makes the volume what it was when saved was copied.
func putBack(t *testing.T, c Config, saved string) {
	t.Helper()
	if err := os.RemoveAll(c.VolumeDir); err != nil {
		t.Fatal(err)
	}
	copyDir(t, saved, c.VolumeDir)
}

// evidenceAndFree makes a volume with files, a workspace that stopped cleanly, which may go, and
// after it one that was killed, which is evidence.
func evidenceAndFree(t *testing.T) (c Config, free, evidence string) {
	t.Helper()
	c = removingVolume(t)
	l := openVolumeWith(t, c, nfsDefault)
	putTailFiles(t, l, 0, 3)
	free = currentOf(l)
	closeTrimVolume(t, l)
	c.RemoveOldWorkspaces = false // so that it goes in the start that dies
	evidence = killedDaemon(t, c)
	c.RemoveOldWorkspaces = true
	return c, free, evidence
}

// oldBuild runs a daemon of another build on the volume for a moment, and kills it. Its test
// binary is named by HFS_FL5_OLD:
//
//	git worktree add DIR b61413ca; cd DIR; go test -c -o OLD.test ./internal/daemoncli
func oldBuild(t *testing.T, c Config) string {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(os.Getenv("HFS_FL5_OLD"), "-test.run=^TestFullVolumeKilledChild$")
	child.Env = append(os.Environ(), fl5Env+"="+string(raw))
	var log bytes.Buffer
	child.Stderr = &log
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	said, _ := bufio.NewReader(out).ReadString('\n')
	time.Sleep(150 * time.Millisecond) // the removal beside the commands
	_ = child.Process.Kill()
	_ = child.Wait()
	if !strings.Contains(said, "started") {
		t.Fatalf("the older build does not start: %s %s", said, log.String())
	}
	return log.String()
}

// A death at each change of a start whose disk refuses the rename. After each: the evidence of the
// kill before is whole, and then starts of this build with the key on or off, or of b61413ca, have
// every byte. The half-removed one goes in the end, and never counts as evidence here.
func TestReviewFl5dDeathThenEachKindOfStart(t *testing.T) {
	c, free, evidence := evidenceAndFree(t)
	base := filepath.Join(t.TempDir(), "volume")
	copyDir(t, c.VolumeDir, base)
	whole, wholeEvidence := restOf(t, c, free), restOf(t, c, evidence)
	old := os.Getenv("HFS_FL5_OLD") != ""
	halves, oldKeeps, oldRests := 0, 0, map[string]int{}
	for n := 0; ; n++ {
		putBack(t, c, base)
		if !dieAt(t, c, n, false, true) {
			break
		}
		left := restOf(t, c, free)
		if !slices.Equal(restOf(t, c, evidence), wholeEvidence) {
			t.Fatalf("change %d: the evidence is not whole", n)
		}
		begun := !slices.Equal(left, whole)
		if len(left) <= 1 || !begun {
			if n%8 != 0 { // the others are as they were before the removal
				continue
			}
		} else {
			halves++
			if slices.Contains(left, "progress") {
				t.Fatalf("change %d: a part went and progress is there: %q", n, left)
			}
		}
		dead := filepath.Join(t.TempDir(), "dead")
		copyDir(t, c.VolumeDir, dead)

		// Key on: it goes, the evidence stays beside this daemon.
		c.RemoveOldWorkspaces = true
		l := swept(t, c)
		checkTailFiles(t, l, 3)
		if rest := restOf(t, c, free); len(rest) > 1 {
			t.Fatalf("change %d, key on: %q", n, rest)
		}
		closeTrimVolume(t, l)

		// Key off: nothing changes. Then on.
		putBack(t, c, dead)
		c.RemoveOldWorkspaces = false
		l = swept(t, c)
		checkTailFiles(t, l, 3)
		closeTrimVolume(t, l)
		if !slices.Equal(restOf(t, c, free), left) || !slices.Equal(restOf(t, c, evidence), wholeEvidence) {
			t.Fatalf("change %d, key off: something went", n)
		}
		c.RemoveOldWorkspaces = true
		l = swept(t, c)
		checkTailFiles(t, l, 3)
		closeTrimVolume(t, l)
		if rest := restOf(t, c, free); len(rest) > 1 {
			t.Fatalf("change %d, key off and on: %q", n, rest)
		}
		if !old {
			continue
		}

		// The older build with the key, then without, then this one.
		putBack(t, c, dead)
		log := oldBuild(t, c)
		if len(restOf(t, c, free)) > 1 && begun {
			oldKeeps++
			for _, line := range strings.Split(log, "\n") {
				if strings.Contains(line, free) {
					oldRests[line[min(20, len(line)):]]++
				}
			}
		}
		if slices.Contains(workspacesOf(t, c), evidence) && !slices.Equal(restOf(t, c, evidence), wholeEvidence) {
			t.Fatalf("change %d: the older build took a part of the evidence", n)
		}
		c.RemoveOldWorkspaces = false
		_ = oldBuild(t, c)
		c.RemoveOldWorkspaces = true
		l = swept(t, c)
		checkTailFiles(t, l, 3)
		closeTrimVolume(t, l)
		if rest := restOf(t, c, free); len(rest) > 1 {
			t.Fatalf("change %d, after the older build: %q", n, rest)
		}
	}
	t.Logf("%d half-removed ones; the older build (there: %v) left %d of them", halves, old, oldKeeps)
	for line, times := range oldRests {
		t.Logf("%d times: %.420s", times, line)
	}
	if halves < 5 {
		t.Error("too few: this shows nothing")
	}
}

// The journal lost its end between a death and the start that would go on. As long as the index
// is there nothing more goes, at whichever change the death was.
func TestReviewFl5dGoingOnWithAShorterJournal(t *testing.T) {
	c := removingVolume(t)
	l := swept(t, c)
	putTailFiles(t, l, 0, 2)
	closeTrimVolume(t, l)
	older := filepath.Join(t.TempDir(), "source")
	copyDir(t, sourcePath(c), older)
	c.RemoveOldWorkspaces = false
	l = swept(t, c)
	putTailFiles(t, l, 2, 5)
	ahead := currentOf(l)
	closeTrimVolume(t, l)
	c.RemoveOldWorkspaces = true
	base := filepath.Join(t.TempDir(), "volume")
	copyDir(t, c.VolumeDir, base)
	whole := restOf(t, c, ahead)
	stayed, went := 0, 0
	for n := 0; ; n++ {
		putBack(t, c, base)
		if !dieAt(t, c, n, false, true) {
			break
		}
		left := restOf(t, c, ahead)
		if len(left) <= 1 || slices.Equal(left, whole) {
			continue
		}
		if err := os.RemoveAll(sourcePath(c)); err != nil {
			t.Fatal(err)
		}
		copyDir(t, older, sourcePath(c))
		index := slices.ContainsFunc(left, func(s string) bool { return strings.Contains(s, "index.db") })
		for range 2 {
			l := swept(t, c)
			checkTailFiles(t, l, 2)
			closeTrimVolume(t, l)
		}
		if now := restOf(t, c, ahead); index && !slices.Equal(now, left) {
			t.Fatalf("change %d: it knew more than the journal, and more of it went: %q, before %q", n, now, left)
		} else if index {
			stayed++
		} else {
			went++
		}
	}
	t.Logf("%d stayed as they were, %d without an index went on", stayed, went)
	if stayed == 0 {
		t.Error("this shows nothing")
	}
}

// brokenSync cannot make the removal of progress durable.
type brokenSync struct {
	oldspace.FS
	names *[]string
}

func (f brokenSync) Place(ctx context.Context) (vfs.Place, error) {
	p, err := f.FS.Place(ctx)
	if err != nil {
		return nil, err
	}
	return brokenPlace{p, f.names}, nil
}

type brokenPlace struct {
	vfs.Place
	names *[]string
}

func (p brokenPlace) Enter(ctx context.Context, name string) (vfs.Place, error) {
	in, err := p.Place.Enter(ctx, name)
	if err != nil {
		return nil, err
	}
	return brokenPlace{in, p.names}, nil
}

func (p brokenPlace) Rename(context.Context, string, string) error { return syscall.EDQUOT }

func (p brokenPlace) Rmdir(ctx context.Context, name string) error {
	*p.names = append(*p.names, name)
	return p.Place.Rmdir(ctx, name)
}

func (p brokenPlace) Unlink(ctx context.Context, name string) error {
	*p.names = append(*p.names, name)
	return p.Place.Unlink(ctx, name)
}

func (p brokenPlace) Sync(context.Context) error { return syscall.EIO }

// If the sync after the rmdir fails nothing else goes, in that start or the next; and one with a
// disk that works ends it.
func TestReviewFl5dTheFirstStepIsNotDurable(t *testing.T) {
	c, free, evidence := evidenceAndFree(t)
	var names []string
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return brokenSync{f, &names} }
	defer func() { oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f } }()
	for range 2 {
		l := swept(t, c)
		checkTailFiles(t, l, 3)
		closeTrimVolume(t, l)
	}
	if len(names) == 0 || slices.ContainsFunc(names, func(s string) bool { return s != "progress" }) {
		t.Fatalf("%q went, and no sync succeeded", names)
	}
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f }
	l := swept(t, c)
	checkTailFiles(t, l, 3)
	closeTrimVolume(t, l)
	if left := restOf(t, c, free); left != nil {
		t.Errorf("%q", left)
	}
	_ = evidence
}

// No start and no command puts anything into progress, else a full disk could not begin.
func TestReviewFl5dProgressIsAlwaysEmpty(t *testing.T) {
	c := removingVolume(t)
	l := swept(t, c)
	n := fillSome(t, l)
	look := func(when string) {
		names, err := os.ReadDir(filepath.Join(workspacesDir(c), currentOf(l), "progress"))
		if err != nil || len(names) != 0 {
			t.Errorf("%s: %v, %v", when, names, err)
		}
	}
	look("serving")
	closeTrimVolume(t, l)
	look("stopped")
	t.Logf("%d files", n)
}

func fillSome(t *testing.T, l *localService) int {
	t.Helper()
	putTailFiles(t, l, 0, 40)
	return 40
}

// The evidence of a kill whose copy lost its empty directories, as copies with
// rsync --prune-empty-dirs or through an object store do, was put back. In b61413ca it stayed through the
// next daemon's life; now the missing directory says that its removal had begun. That is known, and
// docs/spec/Durability/06-old-workspaces.md says how to copy: with progress it stays that long, and without its
// marker for good, whatever else the copy lost.
func TestKnownGapFL5_EvidencePutBackWithoutItsEmptyDirectory(t *testing.T) {
	for _, tc := range []struct {
		name             string
		progress, marker bool
		stays            []bool // beside the next daemon, and beside the one after its clean stop
	}{
		{"pruned", false, true, []bool{false, false}},
		{"as cp -a does", true, true, []bool{true, false}},
		{"pruned, without its marker", false, false, []bool{true, true}},
		{"without its marker", true, false, []bool{true, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := removingVolume(t)
			k := killedDaemon(t, c)
			dir, away := filepath.Join(workspacesDir(c), k), filepath.Join(t.TempDir(), "evidence")
			copyDir(t, dir, away)
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			if !tc.progress {
				if err := os.Remove(filepath.Join(away, "progress")); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.marker {
				if err := os.Remove(filepath.Join(away, oldspace.Marker)); err != nil {
					t.Fatal(err)
				}
			}
			copyDir(t, away, dir)
			if old := os.Getenv("HFS_FL5_OLD"); old != "" {
				saved := filepath.Join(t.TempDir(), "saved")
				copyDir(t, c.VolumeDir, saved)
				_ = oldBuild(t, c)
				t.Logf("beside b61413ca it stays: %v", slices.Contains(workspacesOf(t, c), k))
				putBack(t, c, saved)
			}
			for i, want := range tc.stays {
				l := swept(t, c)
				if have := slices.Contains(workspacesOf(t, c), k); have != want {
					t.Errorf("daemon %d: it is there: %v, want %v", i+1, have, want)
				}
				closeTrimVolume(t, l)
			}
		})
	}
}

// A removal for want of room took the objects of a killed workspace on a full disk, and was cut. Its
// marker still says WORKSPACE. This build ends the removal; what b61413ca says is in the log.
func TestReviewFl5dAHalfRemovedKilledOne(t *testing.T) {
	c := removingVolume(t)
	l := swept(t, c)
	putTailFiles(t, l, 0, 2)
	closeTrimVolume(t, l)
	k := killedDaemon(t, c)
	l = swept(t, c)
	failure := currentOf(l)
	l.service.BlockAdmission("failure") // so that no clean stop frees k
	_ = l.close()
	dir := filepath.Join(workspacesDir(c), k)
	if err := errors.Join(os.Remove(filepath.Join(dir, "progress")), os.RemoveAll(filepath.Join(dir, "data", "objects"))); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("HFS_FL5_OLD") != "" {
		saved := filepath.Join(t.TempDir(), "saved")
		copyDir(t, c.VolumeDir, saved)
		for _, line := range strings.Split(oldBuild(t, c), "\n") {
			if strings.Contains(line, k) {
				t.Logf("b61413ca: %s", line)
			}
		}
		putBack(t, c, saved)
	}
	c.RemoveOldWorkspaces = false
	l = swept(t, c)
	closeTrimVolume(t, l)
	if !slices.Contains(workspacesOf(t, c), k) {
		t.Fatal("gone without the key")
	}
	c.RemoveOldWorkspaces = true
	l = swept(t, c)
	checkTailFiles(t, l, 2)
	have := workspacesOf(t, c)
	if slices.Contains(have, k) || !slices.Contains(have, failure) {
		t.Errorf("%q", have)
	}
	closeTrimVolume(t, l)
}
