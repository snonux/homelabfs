//go:build linux

package nodemount

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// TestRealBindOptions runs the library's own bind commands with the real mount
// and kernel, in a private mount namespace: nosuid and nodev are there, also if
// the staged mount had neither, and a later remount for read-only keeps them.
// tmpfs stands for the NFS mount.
func TestRealBindOptions(t *testing.T) {
	const inside = "HFS_NODEMOUNT_BIND_INSIDE"
	if os.Geteuid() != 0 {
		t.Skip("THE BIND OPTIONS WERE NOT TESTED WITH A KERNEL: it needs root")
	}
	if os.Getenv(inside) == "" {
		c := exec.Command("unshare", "--mount", "--propagation", "private", os.Args[0], "-test.run=^TestRealBindOptions$", "-test.v")
		c.Env = append(os.Environ(), inside+"=1")
		out, err := c.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	dir := t.TempDir()
	command := func(argv ...string) {
		t.Helper()
		if out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%q: %v\n%s", argv, err, out)
		}
	}
	const mount = "/usr/bin/mount"
	staged := filepath.Join(dir, "stage")
	if err := os.Mkdir(staged, 0o700); err != nil {
		t.Fatal(err)
	}
	command(mount, "-t", "tmpfs", "tmpfs", staged) // without the options
	defer command("/usr/bin/umount", staged)
	m := Manager{c: Config{Mount: mount}}
	for name, readOnly := range map[string]bool{"rw": false, "ro": true} {
		target := filepath.Join(dir, name)
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		command(m.mountArgv(Record{ID: podID(1, 1), Staged: staged, Target: target, ReadOnly: readOnly})...)
		check := func(mode string) {
			t.Helper()
			all, err := readMounts("/proc/self/mountinfo")
			if err != nil {
				t.Fatal(err)
			}
			here := at(all, target)
			if len(here) != 1 {
				t.Fatalf("%d mounts at %s", len(here), target)
			}
			for _, o := range []string{mode, "nosuid", "nodev"} {
				if !slices.Contains(here[0].Options, o) {
					t.Errorf("%s: no %s in %v", name, o, here[0].Options)
				}
			}
		}
		check(name)
		command(mount, "-o", "remount,bind,ro", target)
		check("ro")
		command("/usr/bin/umount", target)
	}
}
