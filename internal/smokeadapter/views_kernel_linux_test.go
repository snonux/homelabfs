package smokeadapter

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
	"golang.org/x/sys/unix"
)

func runQuiet(name string, args ...string) error { return exec.Command(name, args...).Run() }

// Copies of a mount in other mount namespaces, as the kernel makes them. A tmpfs stands in
// for the NFS mount, so only the tables are looked at, not the list of superblocks.
//
// A copy that follows goes with the mount. One in a private namespace has the same device,
// root, source and path, so nothing tells it from the first before the unmount; it stays,
// and the second look finds it. One that lies outside the root directory of every task of its
// namespace is in no table at all, before or after: there the superblock is the only witness.
func TestCopiesInOtherNamespaces(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("NOT TESTED against the kernel's mounts: needs root")
	}
	base := t.TempDir()
	at := filepath.Join(base, "at")
	jail := filepath.Join(base, "jail")
	must(t, errors.Join(os.Mkdir(at, 0o700), os.Mkdir(jail, 0o700), unix.Mount("tmpfs", base, "tmpfs", 0, "")))
	t.Cleanup(func() { _ = unix.Unmount(base, unix.MNT_DETACH) })
	must(t, errors.Join(os.Mkdir(at, 0o700), os.Mkdir(jail, 0o700), unix.Mount("", base, "", unix.MS_SHARED, "")))
	for name, tc := range map[string]struct {
		propagation, root string
		before, after     int
	}{
		"follows":               {"slave", "", 2, 0},
		"private":               {"private", "", 2, 1},
		"private, out of sight": {"private", jail, 1, 0},
	} {
		must(t, unix.Mount("172.31.254.1:/", at, "tmpfs", 0, "size=1m"))
		var st unix.Stat_t
		must(t, unix.Stat(at, &st))
		m := made{Device: fmt.Sprintf("%d:%d", unix.Major(st.Dev), unix.Minor(st.Dev)), Source: "172.31.254.1:/"}
		v := labrunner.SmokeVolume{NFSServer: "172.31.254.1", NFSPort: 32049, GuestMount: at}
		look := func() guestViews {
			c, err := script{name: "views", body: strings.Split(viewsBody, "; echo --;")[0], args: []string{m.Device, v.NFSServer}}.command()
			must(t, err)
			out, err := exec.Command("sh", "-c", c.line).Output()
			must(t, err)
			said, _ := lastLine(string(out))
			// Only the type is not the kernel's: the look counts NFS mounts alone.
			said = strings.ReplaceAll(said, " - tmpfs 172.31.254.1:/ ", " - nfs 172.31.254.1:/ ")
			s, err := readViews(said+"--\n", v, m)
			must(t, err)
			if len(s.foreign) != 0 {
				t.Errorf("%s: foreign: %q", name, s.foreign)
			}
			return s
		}
		// The other task says when it is in its namespace and ends with its stdin.
		inner := "echo in; read x"
		args := []string{"-m", "--propagation", tc.propagation, "sh", "-c", inner}
		if tc.root != "" {
			must(t, os.MkdirAll(jail+"/bin", 0o700))
			self, err := os.Executable()
			must(t, err)
			must(t, runQuiet("cp", self, jail+"/bin/wait"))
			args = []string{"-m", "--propagation", tc.propagation, "--root", jail, "/bin/wait"}
		}
		other := exec.Command("unshare", args...)
		other.Env = append(os.Environ(), waitEnv+"=1")
		in, err := other.StdinPipe()
		must(t, err)
		out, err := other.StdoutPipe()
		must(t, err)
		must(t, other.Start())
		said := make([]byte, 2)
		if _, err := out.Read(said); err != nil || string(said) != "in" {
			t.Skipf("NOT TESTED: no other namespace: %q, %v", said, err)
		}
		time.Sleep(50 * time.Millisecond)
		before := look()
		must(t, unix.Unmount(at, 0))
		after := look()
		_ = in.Close()
		_ = other.Wait()
		if len(before.Mounts) != tc.before || len(after.Mounts) != tc.after {
			t.Errorf("%s: %q before, %q after", name, before.Mounts, after.Mounts)
		}
		if (after.gone() == nil) != (tc.after == 0) {
			t.Errorf("%s: %v", name, after.gone())
		}
	}
}

const waitEnv = "HFS_SMOKE_TEST_WAIT"

// The waiting task of the test above in a root directory without any other program.
func init() {
	if os.Getenv(waitEnv) != "" && filepath.Base(os.Args[0]) == "wait" {
		fmt.Print("in")
		_, _ = os.Stdin.Read(make([]byte, 1))
		os.Exit(0)
	}
}
