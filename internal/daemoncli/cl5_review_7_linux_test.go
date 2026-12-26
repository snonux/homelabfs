package daemoncli

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

// S3. B's journal root is a file system of its own, as in the lab. It is copied file by file (cp -a) onto a new and
// empty one, which takes its place. The new file system gives the same numbers in the same order, so born has its
// number again.
func TestRcl7S3_ACopyOnANewFileSystemHasTheSameNumber(t *testing.T) {
	mount := func(dir string) {
		if err := syscall.Mount("none", dir, "tmpfs", 0, ""); err != nil {
			t.Skipf("no mount here: %v", err)
		}
		t.Cleanup(func() { _ = syscall.Unmount(dir, syscall.MNT_DETACH) })
	}
	s, ofA := rcl7Born(t, func(s *catchUpCluster) {
		cl5Must(t, os.Mkdir(cl5Root(s, 1), 0o700))
		mount(cl5Root(s, 1))
		cl5Must(t, os.Chmod(cl5Root(s, 1), 0o700)) //nolint:gosec // a directory
	})
	root, backup := cl5Root(s, 1), t.TempDir()
	mount(backup)
	if out, err := exec.Command("cp", "-a", root+"/.", backup).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	s.rcl7Six(ofA)
	cl5Must(t, syscall.Unmount(root, syscall.MNT_DETACH), syscall.Mount(backup, root, "", syscall.MS_BIND, ""))
	t.Cleanup(func() { _ = syscall.Unmount(root, syscall.MNT_DETACH) })
	_, w := s.witness(1, ofA, 6)
	if cut, said := s.rcl6Cut(ofA); cut {
		t.Errorf("B's journal is a copy made with cp -a before frame 6 (record: %q), and frame 6 is set aside:\n%.300s", w.Disk.NotBorn(), said)
	}
}
