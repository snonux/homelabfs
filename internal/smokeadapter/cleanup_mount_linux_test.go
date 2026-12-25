package smokeadapter

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// E2: something is mounted inside the volume's directory. L10 sees it in the host's mount
// table and removes nothing, neither in it nor around it. Linux's table stands in for
// FreeBSD's here.
func TestNoRemovalAroundAMount(t *testing.T) { noRemovalAroundAMount(t, false) }

// The host's table can have the path of a mount before a directory above it was renamed. Then
// the device says that something is mounted there.
func TestNoRemovalAroundAMountWithAnOldPath(t *testing.T) { noRemovalAroundAMount(t, true) }

func noRemovalAroundAMount(t *testing.T, oldPath bool) {
	if os.Geteuid() != 0 {
		t.Skip("NOT TESTED against a mount: needs root")
	}
	m := fakeMachines(t)
	m.mustCreate(t)
	if oldPath {
		m.file(t, "oldpath", "")
	}
	inside := m.path(volumeAt, "volume/source/mounted")
	must(t, os.Mkdir(inside, 0o700))
	type end struct{ message, err string }
	done := make(chan end)
	var foreign, data bool
	go func() {
		runtime.LockOSThread() // never unlocked: thread and namespace end here
		err := errors.Join(unix.Unshare(unix.CLONE_NEWNS), unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""), unix.Mount("tmpfs", inside, "tmpfs", 0, "size=1m"),
			os.WriteFile(inside+"/foreign", nil, 0o600))
		if err != nil {
			done <- end{err: err.Error()}
			return
		}
		r, err := m.step(t, "L10")
		_, ferr := os.Stat(inside + "/foreign")
		foreign, data = ferr == nil, m.exists(volumeAt+"/volume/source/data")
		if err != nil {
			done <- end{r.Message, err.Error()}
			return
		}
		done <- end{r.Message, ""}
	}()
	e := <-done
	if e.err != "" || !foreign {
		t.Fatalf("%+v, the foreign file is there: %v", e, foreign)
	}
	if !data || !strings.Contains(e.message, "remove failed: place without mounts") {
		t.Errorf("the data are there: %v, %q", data, e.message)
	}
}
