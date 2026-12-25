package oldspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func command(t *testing.T, name string, args ...string) (string, error) {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		t.Logf("%s %s: %v: %s", name, strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out)), err
}

// mounters are nullfs and tmpfs, on the temporary directory or on the given dataset, and with a
// dataset also a child of it that is mounted at the place.
func mounters(t *testing.T) []mounter {
	parent, dir := os.Getenv("HFS_ZFS_MOUNTS"), ""
	if parent != "" {
		run := parent + "/run-" + time.Now().UTC().Format("20060102-150405")
		if _, err := command(t, "zfs", "create", run); err != nil {
			t.Fatal("the dataset cannot be made")
		}
		t.Logf("all is below %s; when you have read this: zfs destroy -r %s", run, run)
		where, err := command(t, "zfs", "get", "-H", "-o", "value", "mountpoint", run)
		if err != nil || !filepath.IsAbs(where) {
			t.Fatalf("%s is mounted at %q", run, where)
		}
		parent, dir = run, where
	}
	umount := func(t *testing.T, at string) {
		t.Cleanup(func() { _, _ = command(t, "umount", at) })
	}
	all := []mounter{
		{name: "nullfs", dir: dir, mount: func(t *testing.T, foreign, at string) string {
			if _, err := command(t, "mount", "-t", "nullfs", foreign, at); err != nil {
				t.Skip("no nullfs here")
			}
			umount(t, at)
			return foreign
		}},
		{name: "tmpfs", dir: dir, mount: func(t *testing.T, _, at string) string {
			if _, err := command(t, "mount", "-t", "tmpfs", "tmpfs", at); err != nil {
				t.Skip("no tmpfs here")
			}
			umount(t, at)
			return at
		}},
	}
	if parent == "" {
		t.Log("no case with a child dataset: HFS_ZFS_MOUNTS names no dataset")
		return all
	}

	return append(all, mounter{name: "dataset", dir: dir, mount: func(t *testing.T, _, at string) string {

		child := parent + "/child" + time.Now().UTC().Format("150405.000000")
		if _, err := command(t, "zfs", "create", "-o", "mountpoint="+at, child); err != nil {
			t.Fatal("no child dataset")
		}
		t.Cleanup(func() { _, _ = command(t, "zfs", "umount", child) })
		return at
	}})
}
