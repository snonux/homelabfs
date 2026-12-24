package guestmount

// Review of cw3 A2, third look: leadsTo against the kernel where mounts come by themselves
// or change their paths: shared copies of a tree, mounts that propagation puts below one
// that is there, and directories that are renamed or unmounted under other mounts.

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

func TestHiddenWithSharedAndRenamedMounts(t *testing.T) {
	base := t.TempDir()
	judged, hidden, below := 0, 0, 0
	inOwnNamespace(t, func() error {
		r := rand.New(rand.NewSource(2))
		for round := range 150 {
			top := filepath.Join(base, strconv.Itoa(round))
			one, two := top+"/one", top+"/two"
			if err := errors.Join(os.MkdirAll(one, 0o700), os.MkdirAll(two, 0o700), tmpfs(one),
				unix.Mount("", one, "", unix.MS_SHARED, ""), unix.Mount(one, two, "", unix.MS_BIND, "")); err != nil {
				return err
			}
			if round%2 == 1 { // two gets what is mounted in one, not the other way round
				if err := unix.Mount("", two, "", unix.MS_SLAVE, ""); err != nil {
					return err
				}
			}
			var paths []string
			for _, d := range []string{one, two} {
				paths = append(paths, d, d+"/a", d+"/a/b", d+"/a/b/c", d+"/z/b", d+"/z/b/c")
			}
			for range 7 {
				p := paths[r.Intn(len(paths))]
				if _, err := os.Stat(p); err != nil {
					continue
				}
				var err error
				switch r.Intn(5) {
				case 0:
					err = os.Rename(filepath.Dir(p)+"/a", filepath.Dir(p)+"/z")
				case 1:
					err = unix.Unmount(p, 0)
				default:
					err = tmpfs(p)
				}
				_ = err // a refused step is a step less; the table is judged as it is
				raw, err := os.ReadFile("/proc/thread-self/mountinfo")
				if err != nil {
					return err
				}
				for _, p := range paths {
					real, err := mountIDAt(p)
					if errors.Is(err, unix.ENOENT) {
						continue
					}
					if err != nil {
						return err
					}
					mounts, err := MountsAt(string(raw), p)
					if err != nil {
						return err
					}
					for i, m := range mounts {
						judged++
						if m.Hidden {
							hidden++
						}
						if !m.Hidden && i < len(mounts)-1 {
							below++ // the visible one is not the last in the table
						}
						if m.Hidden != (m.ID != real) {
							return fmt.Errorf("round %d: %s leads to %d, mount %d has hidden %v:\n%s", round, p, real, m.ID, m.Hidden, raw)
						}
					}
				}
			}
		}
		return nil
	})
	t.Logf("%d judgements, %d hidden, %d visible but not last in the table", judged, hidden, below)
	if judged < 1000 || hidden < 100 || below == 0 {
		t.Error("the mounts do not show what this test is about")
	}
}
