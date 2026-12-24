package nodemount

// Review of cw3 A2, second look: MountsAt's Hidden against what the kernel itself does.

import (
	"bufio"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// inOwnNamespace runs f on a thread of its own with a private mount namespace, which ends
// with the thread.
func inOwnNamespace(t *testing.T, f func() error) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("NOT TESTED against the kernel's mounts: needs root")
	}
	done := make(chan error)
	go func() {
		runtime.LockOSThread() // never unlocked: the thread is not used again
		if err := unix.Unshare(unix.CLONE_NEWNS); err != nil {
			done <- fmt.Errorf("no mount namespace: %w", err)
			return
		}
		if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
			done <- err
			return
		}
		done <- f()
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// mountIDAt is the ID of the mount that path really leads to.
func mountIDAt(path string) (int, error) {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, err
	}
	defer func() { _ = unix.Close(fd) }()
	f, err := os.Open(fmt.Sprintf("/proc/thread-self/fdinfo/%d", fd))
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	for s := bufio.NewScanner(f); s.Scan(); {
		if v, ok := strings.CutPrefix(s.Text(), "mnt_id:"); ok {
			return strconv.Atoi(strings.TrimSpace(v))
		}
	}
	return 0, fmt.Errorf("no mnt_id for %s", path)
}

func tmpfs(path string) error {
	if err := unix.Mount("tmpfs", path, "tmpfs", 0, "size=1m"); err != nil {
		return err
	}
	return errors.Join(os.MkdirAll(path+"/a/b/c", 0o700), os.MkdirAll(path+"/b/c", 0o700), os.Mkdir(path+"/c", 0o700))
}

// walk goes down path as the kernel does: from a mount to the one that is mounted on it at
// the next directory, by the parent's ID alone. The order of the table plays no part.
func walk(entries []mountEntry, path string) (int, bool) {
	listed := func(id int) bool {
		return slices.ContainsFunc(entries, func(e mountEntry) bool { return e.ID == id })
	}
	at := slices.IndexFunc(entries, func(e mountEntry) bool { return e.Target == "/" && !listed(e.Parent) })
	if at < 0 {
		return 0, false
	}
	id, dir := entries[at].ID, "/"
	for _, name := range append([]string{""}, strings.Split(strings.Trim(path, "/"), "/")...) {
		dir = filepath.Join(dir, name)
		for range entries {
			i := slices.IndexFunc(entries, func(e mountEntry) bool { return e.Parent == id && e.ID != id && e.Target == dir })
			if i < 0 {
				break
			}
			id = entries[i].ID
		}
	}
	return id, true
}

// Up to eight mounts over and below one another, some of them moved. The kernel says where
// each path leads. The walk is always right.
//
// D1: Hidden is not. It goes by the order of the table, which is the order in which mounts
// were made. So it refuses a mount that is seen if a hidden one is at a directory between,
// and, but only once a mount was moved, it passes one that is hidden.
func TestHiddenAgainstTheKernelToday(t *testing.T) {
	base := t.TempDir()
	for _, moves := range []bool{false, true} {
		judged, passed, refused := 0, 0, 0
		inOwnNamespace(t, func() error {
			r := rand.New(rand.NewSource(1))
			for round := range 200 {
				top := filepath.Join(base, strconv.FormatBool(moves), strconv.Itoa(round))
				aside := top + "-aside"
				if err := errors.Join(os.MkdirAll(top+"/a/b/c", 0o700), os.MkdirAll(aside, 0o700)); err != nil {
					return err
				}
				paths := []string{top, top + "/a", top + "/a/b", top + "/a/b/c"}
				if moves {
					if err := tmpfs(aside); err != nil {
						return err
					}
				}
				for step := range 2 + r.Intn(6) {
					where := paths[r.Intn(len(paths))]
					var err error
					if moves && step == 2 {
						err = unix.Mount(aside, where, "", unix.MS_MOVE, "")
					} else {
						err = tmpfs(where)
					}
					if err != nil {
						return err
					}
					raw, err := os.ReadFile("/proc/thread-self/mountinfo")
					if err != nil {
						return err
					}
					entries, err := parseMountinfo(string(raw))
					if err != nil {
						return err
					}
					for _, p := range paths {
						real, err := mountIDAt(p)
						if err != nil {
							return err
						}
						if got, ok := walk(entries, p); !ok || got != real {
							return fmt.Errorf("the walk to %s ends at %d, the kernel at %d:\n%s", p, got, real, raw)
						}
						mounts, err := MountsAt(string(raw), p)
						if err != nil {
							return err
						}
						for _, m := range mounts {
							judged++
							if m.ID != real && !m.Hidden {
								passed++
							} else if m.ID == real && m.Hidden {
								refused++
							}
						}
					}
				}
			}
			return nil
		})
		t.Logf("moves %v: of %d judgements %d pass a hidden mount and %d refuse a visible one", moves, judged, passed, refused)
		if !moves && passed != 0 {
			t.Error("a hidden mount passes though none was moved")
		}
		if refused == 0 || moves && passed == 0 {
			t.Errorf("fixed: moves %v; turn this test round", moves)
		}
	}
}

// D1 as tables, which need no root. A Today case is judged wrong as yet.
func TestHiddenTablesToday(t *testing.T) {
	const root, good = "22 1 8:1 / / rw - xfs /dev/a rw\n", "/mnt/x/y"
	for name, tc := range map[string]struct {
		table  string
		hidden bool // in truth
	}{
		"moved onto the parent": {root + "30 41 0:60 / /mnt/x rw - tmpfs t rw\n41 22 0:61 / /mnt/x rw - tmpfs t rw\n42 41 0:52 / /mnt/x/y rw - nfs s:/ rw\n", true},
		"on the moved one":      {root + "30 41 0:60 / /mnt/x rw - tmpfs t rw\n41 22 0:61 / /mnt/x rw - tmpfs t rw\n42 30 0:52 / /mnt/x/y rw - nfs s:/ rw\n", false},
		"a hidden one between":  {root + "30 22 0:60 / /mnt/x rw - tmpfs t rw\n31 22 0:61 / /mnt rw - tmpfs t rw\n42 31 0:52 / /mnt/x/y rw - nfs s:/ rw\n", false},
	} {
		got, err := MountsAt(tc.table, good)
		entries, _ := parseMountinfo(tc.table)
		end, _ := walk(entries, good)
		if err != nil || len(got) != 1 || (end != 42) != tc.hidden {
			t.Fatalf("%s: not the case that this test is about: %+v, %v, %d", name, got, err, end)
		}
		if got[0].Hidden == tc.hidden {
			t.Errorf("fixed: %s; turn this test round", name)
		}
	}
}
