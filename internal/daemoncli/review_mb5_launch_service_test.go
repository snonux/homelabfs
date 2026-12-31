package daemoncli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runLaunchService runs the rc script with a file system of the test. It returns what was given to mount.
func runLaunchService(t *testing.T, out, mount string) (mounted string, err error) {
	t.Helper()
	raw, err := os.ReadFile("../../deploy/freebsd/homelabfs_launch")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "mounted")
	script := strings.NewReplacer(". /etc/rc.subr", `
load_rc_config() { homelabfs_launch_enable=YES; homelabfs_launch_out=$OUT; }
warn() { echo "$@" >&2; }
run_rc_command() { "$start_cmd"; }
mount() { case $1 in -p) ;; *) echo "$@" >>"$LOG"; `+mount+`;; esac; }
homelabfs() { echo new >"$3"; }`, "/sbin/mount", "mount", "/usr/local/bin/homelabfs", "homelabfs").Replace(string(raw))
	c := exec.CommandContext(t.Context(), "sh", "-c", script, "homelabfs_launch", "start") //nolint:gosec // the script of this repository
	c.Env = append(os.Environ(), "OUT="+out, "LOG="+log)
	said, err := c.CombinedOutput()
	t.Logf("%s", said)
	b, _ := os.ReadFile(log) //nolint:gosec // of this test
	return string(b), err
}

// L2, red until the cure. No tmpfs at this boot: what lies on the disk below is of an earlier launch, and the daemon, which only asks for a file,
// believes it.
func TestReviewNoOldLaunchWithoutATmpfs(t *testing.T) {
	out := filepath.Join(t.TempDir(), "guest", "launch")
	if err := os.Mkdir(filepath.Dir(out), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, []byte("of an earlier launch"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runLaunchService(t, out, "false"); err == nil {
		t.Error("it says that all is well")
	}
	if raw, err := os.ReadFile(out); err == nil { //nolint:gosec // of this test
		t.Errorf("the daemon finds %q", raw)
	}
}

// L3, red until the cure. A FILE right in a directory that others use, as /var/run or /var/db: the tmpfs hides all that is in it.
func TestReviewNothingIsHiddenByTheTmpfs(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "devd.pid"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if mounted, _ := runLaunchService(t, filepath.Join(dir, "launch"), "true"); mounted != "" {
		t.Errorf("mounted over a directory in use: %s", mounted)
	}
}
