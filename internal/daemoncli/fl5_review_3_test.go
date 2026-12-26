//go:build linux

package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the third look at fl5 (b61413ca). TestReviewFl5cH<N>_* are its findings, red until
// settled; the others are guards.

// quota is a directory of workspaces on a ZFS dataset at its quota, as measured on FreeBSD:
// while full, it refuses each rename and each new file, and allows each unlink and rmdir. With
// stuck it refuses the unlinks of markers too.
type quota struct {
	oldspace.FS
	full, stuck *atomic.Bool
	pause       time.Duration // of each unlink through a Place
	late        *atomic.Bool  // the dataset is full from the rename to WORKSPACE on
}

func (q quota) no(op, name string) error {
	if q.full.Load() {
		return &fs.PathError{Op: op, Path: name, Err: syscall.EDQUOT}
	}
	return nil
}

func (q quota) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 {
		if err := q.no("open", name); err != nil {
			return nil, err
		}
	}
	return q.FS.Open(ctx, name, flag, perm)
}

func (q quota) Rename(ctx context.Context, from, to string) error {
	if filepath.Base(to) == oldspace.Marker && q.late.Load() {
		q.full.Store(true)
	}
	if err := q.no("rename", from); err != nil {
		return err
	}
	return q.FS.Rename(ctx, from, to)
}

func (q quota) Unlink(ctx context.Context, name string) error {
	if q.stuck.Load() {
		if err := q.no("unlink", name); err != nil {
			return err
		}
	}
	return q.FS.Unlink(ctx, name)
}

func (q quota) Place(ctx context.Context) (vfs.Place, error) {
	p, err := q.FS.Place(ctx)
	if err != nil {
		return nil, err
	}
	return quotaPlace{p, q}, nil
}

type quotaPlace struct {
	vfs.Place
	q quota
}

func (p quotaPlace) Enter(ctx context.Context, name string) (vfs.Place, error) {
	in, err := p.Place.Enter(ctx, name)
	if err != nil {
		return nil, err
	}
	return quotaPlace{in, p.q}, nil
}

func (p quotaPlace) Rename(ctx context.Context, from, to string) error {
	if err := p.q.no("renameat", from); err != nil {
		return err
	}
	return p.Place.Rename(ctx, from, to)
}

func (p quotaPlace) Unlink(ctx context.Context, name string) error {
	time.Sleep(p.q.pause)
	return p.Place.Unlink(ctx, name)
}

// onQuota puts every start of this process on such a dataset.
func onQuota(t *testing.T, pause time.Duration) (full, stuck *atomic.Bool) {
	t.Helper()
	full, stuck = &atomic.Bool{}, &atomic.Bool{}
	late := &atomic.Bool{}
	late.Store(strings.HasPrefix(os.Getenv(quotaEnv), "late"))
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return quota{f, full, stuck, pause, late} }
	t.Cleanup(func() { oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f } })
	return full, stuck
}

const quotaEnv = "HFS_FL5_QUOTA" // "full" or "stuck", or "late-full", "late-stuck"

// TestReviewFl5cChild is a daemon on such a dataset, which is killed.
func TestReviewFl5cChild(t *testing.T) {
	raw := os.Getenv(fl5Env)
	if raw == "" || os.Getenv(quotaEnv) == "" {
		t.Skip("child")
	}
	var c Config
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	full, stuck := onQuota(t, 0)
	full.Store(!strings.HasPrefix(os.Getenv(quotaEnv), "late"))
	stuck.Store(strings.HasSuffix(os.Getenv(quotaEnv), "stuck"))
	if _, err := openLocalWith(t.Context(), c, nfsDefault); err != nil {
		fmt.Printf("refused %v\n", err)
		os.Exit(3)
	}
	fmt.Println("started")
	select {}
}

func killedOnQuota(t *testing.T, c Config, how string) (id string) {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	before := workspacesOf(t, c)
	child := exec.Command(os.Args[0], "-test.run=^TestReviewFl5cChild$")
	child.Env = append(os.Environ(), fl5Env+"="+string(raw), quotaEnv+"="+how)
	if said := killed(t, child, true, 0); !strings.Contains(said, "started") {
		t.Fatal(said)
	}
	for _, id := range workspacesOf(t, c) {
		if !slices.Contains(before, id) {
			return id
		}
	}
	t.Fatal("it left nothing")
	return ""
}

// A full dataset, key off and on: each start serves, whether the stop is clean, also when the
// space comes back before it, or a kill; also when the unlink is refused too. Later starts have
// every byte, and the space that came back lets a clean stop mark it.
func TestReviewFl5cStartsOnAFullDataset(t *testing.T) {
	for _, key := range []bool{false, true} {
		for _, how := range []string{"full", "stuck"} {
			t.Run(fmt.Sprintf("%s key %v", how, key), func(t *testing.T) {
				c := trimVolume(t)
				c.RemoveOldWorkspaces = key
				l := swept(t, c)
				putTailFiles(t, l, 0, 2)
				closeTrimVolume(t, l)
				first := currentOf(l)

				full, stuck := onQuota(t, 0)
				full.Store(true)
				stuck.Store(how == "stuck")
				var bare []string
				for range 3 {
					l, err := openLocalWith(t.Context(), c, nfsDefault)
					if err != nil {
						t.Fatalf("refused: %v", err)
					}
					checkTailFiles(t, l, 2)
					bare = append(bare, currentOf(l))
					closeTrimVolume(t, l)
					if have := markerOf(t, c, currentOf(l)); have != "" {
						t.Fatalf("marker %q", have)
					}
				}
				for range 2 {
					bare = append(bare, killedOnQuota(t, c, how))
				}
				// All of it is there: nothing was removed, before the space came back or after.
				full.Store(false)
				l = swept(t, c)
				checkTailFiles(t, l, 2)
				for _, id := range append(slices.Clone(bare), first) {
					if !slices.Contains(workspacesOf(t, c), id) && (id != first || !key) {
						t.Errorf("%s is gone, of %q, the first is %s", id, bare, first)
					}
				}
				closeTrimVolume(t, l)
				// Full during the start, and not at the stop: marked, named by LAST, and later removed.
				full.Store(true)
				l = openVolumeWith(t, c, nfsDefault)
				full.Store(false)
				late := currentOf(l)
				closeTrimVolume(t, l)
				if have := markerOf(t, c, late); have != oldspace.Stopped {
					t.Fatalf("a clean stop with room again: %q", have)
				}
				if raw, err := os.ReadFile(filepath.Join(workspacesDir(c), oldspace.Pointer)); err != nil || !strings.Contains(string(raw), late) {
					t.Fatalf("LAST is %s, %v", raw, err)
				}
				l = swept(t, c)
				checkTailFiles(t, l, 2)
				if have := slices.Contains(workspacesOf(t, c), late); have == key {
					t.Errorf("the one of the late mark stays: %v", have)
				}
				closeTrimVolume(t, l)
			})
		}
	}
}

// The marker was written while there was room, and the dataset is full from the last step of the
// start on. Then a kill. With the unlink allowed, as ZFS does, there is no marker and the workspace
// stays for good. With the unlink refused too STARTING stays on a workspace that served; the test shows what a
// later start with the key makes of it.
func TestReviewFl5cFullAtTheLastStepThenAKill(t *testing.T) {
	for how, marker := range map[string]string{"late-full": "", "late-stuck": oldspace.Starting} {
		t.Run(how, func(t *testing.T) {
			c := trimVolume(t)
			l := swept(t, c)
			putTailFiles(t, l, 0, 2)
			closeTrimVolume(t, l)
			k := killedOnQuota(t, c, how)
			if have := markerOf(t, c, k); have != marker {
				t.Fatalf("marker %q, want %q", have, marker)
			}
			for _, key := range []bool{false, true, true} {
				c.RemoveOldWorkspaces = key
				l := swept(t, c)
				checkTailFiles(t, l, 2)
				closeTrimVolume(t, l)
				have := slices.Contains(workspacesOf(t, c), k)
				t.Logf("key %v: the evidence of the kill is there: %v", key, have)
				if !have && (!key || how == "late-full") {
					t.Error("it is gone")
				}
			}
		})
	}
}

// With the key, on a dataset that is full to the last block: the removal is what would make room,
// and it begins with a rename, which that dataset refuses. The unlinks it would allow.
func TestReviewFl5cH1_NoRemovalOnADatasetThatIsReallyFull(t *testing.T) {
	c := removingVolume(t)
	closeTrimVolume(t, swept(t, c))
	free := killedStart(t, c)
	before := len(workspacesOf(t, c))
	full, _ := onQuota(t, 0)
	full.Store(true)
	// Not a short freedWait: it also ends the removal, which is what is asked for here, and a loaded
	// machine needs more than 50 ms for that.
	noRoomFor(t, 1<<30, freedWait)
	leapingClock(t)
	startSpace = func(context.Context, *vfs.OS) (vfs.Space, error) {
		if len(workspacesOf(t, c)) == before {
			return vfs.Space{Total: 1}, nil
		}
		full.Store(false)
		return vfs.Space{Total: plentyFree, Free: plentyFree}, nil
	}
	l, err := openLocalWith(t.Context(), c, nfsDefault)
	if err != nil {
		t.Errorf("%s was free, and its files could go: %.200v", free, err)
		return
	}
	closeTrimVolume(t, l)
}

// Without the key nobody opens the index of an old workspace, so its size and state cost nothing:
// here it is a pipe, on which an open would wait for ever. With the key it is refused unopened.
func TestReviewFl5cNobodyOpensAnOldIndexWithoutTheKey(t *testing.T) {
	c := trimVolume(t)
	l := swept(t, c)
	old, index := currentOf(l), filepath.Join(l.paths[2], "index.db")
	closeTrimVolume(t, l)
	if err := errors.Join(os.Rename(index, index+".away"), syscall.Mkfifo(index, 0o600)); err != nil {
		t.Fatal(err)
	}
	for _, key := range []bool{false, true} {
		c.RemoveOldWorkspaces = key
		done := make(chan struct{})
		go func() {
			defer close(done)
			l, err := openLocalWith(t.Context(), c, nfsDefault)
			if err != nil {
				t.Error(err)
				return
			}
			l.old.work.Wait()
			if err := l.close(); err != nil {
				t.Error(err)
			}
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("key %v: it hangs on the pipe", key)
		}
		if !slices.Contains(workspacesOf(t, c), old) {
			t.Fatalf("key %v: gone", key)
		}
	}
}

// The waits have one end: also when the removal itself is slower than all of it, and when the
// daemon is told to stop in the middle.
func TestReviewFl5cTheWaitEnds(t *testing.T) {
	c := removingVolume(t)
	k := killedDaemon(t, c)
	l := swept(t, c)
	last := currentOf(l)
	l.service.BlockAdmission("failure")
	_ = l.close()
	free := killedStart(t, c)
	for i := range 200 {
		if err := os.WriteFile(filepath.Join(workspacesDir(c), free, "progress", fmt.Sprint(i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// 10 s for the free one, and then a wait of 5 s: what does not end with its limit takes longer
	// than prompt, and what ends with it has seconds for a loaded machine.
	const prompt = 4 * time.Second
	onQuota(t, 50*time.Millisecond)
	noRoomFor(t, 1<<30, 500*time.Millisecond)
	begin := time.Now()
	_, err := openLocalWith(t.Context(), c, nfsDefault)
	took := time.Since(begin)
	t.Logf("slow removal: %v", took)
	if !errors.Is(err, errStartRoom) || took > prompt {
		t.Fatal(took, err)
	}
	if !slices.Contains(workspacesOf(t, c), k) || !slices.Contains(workspacesOf(t, c), last) {
		t.Errorf("the evidence went before the free one: %q", workspacesOf(t, c))
	}
	noRoomFor(t, 1<<30, 10*time.Second)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	begin = time.Now()
	_, err = openLocalWith(ctx, c, nfsDefault)
	took = time.Since(begin)
	t.Logf("told to stop: %v, %.120v", took, err)
	if err == nil || took > prompt {
		t.Fatal(took, err)
	}
	if !slices.Contains(workspacesOf(t, c), k) {
		t.Error("the evidence went although the daemon was told to stop")
	}
}
