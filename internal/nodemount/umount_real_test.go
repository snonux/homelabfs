//go:build linux

package nodemount

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestRealUmountCommand runs the library's own umount command with the real umount
// and kernel, in a private mount namespace: a used mount is recognised as busy by
// this version's text and stays, a free one goes. tmpfs stands for the NFS mount.
func TestRealUmountCommand(t *testing.T) {
	const inside = "HFS_NODEMOUNT_UMOUNT_INSIDE"
	if os.Geteuid() != 0 {
		t.Skip("THE UMOUNT COMMAND WAS NOT TESTED WITH A KERNEL: it needs root")
	}
	if os.Getenv(inside) == "" {
		c := exec.Command("unshare", "--mount", "--propagation", "private", os.Args[0], "-test.run=^TestRealUmountCommand$", "-test.v")
		c.Env = append(os.Environ(), inside+"=1")
		out, err := c.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "stage")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/mount", "-t", "tmpfs", "tmpfs", target).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	used, err := os.Create(filepath.Join(target, "open"))
	if err != nil {
		t.Fatal(err)
	}
	m := Manager{c: Config{Umount: "/usr/bin/umount"}}
	run := processes{dir: dir, boottime: func() time.Duration { return 0 }}
	for _, busy := range []bool{true, false} {
		c, err := run.start("k", m.umountArgv(target))
		if err != nil {
			t.Fatal(err)
		}
		ends(t, c)
		all, err := readMounts("/proc/self/mountinfo")
		if err != nil {
			t.Fatal(err)
		}
		if c.busy() != busy || (c.code != 0) != busy || (len(at(all, target)) == 1) != busy {
			t.Fatalf("busy %t: %s, %d mounts", busy, c, len(at(all, target)))
		}
		_ = used.Close()
	}
}
