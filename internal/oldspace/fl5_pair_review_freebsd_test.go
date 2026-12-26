package oldspace

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
	"golang.org/x/sys/unix"
)

// Review of the window on a pair of VMs (task fl5, D6): the removal inside a jail with
// enforce_statfs=2, jail(8)'s default. There fstatfs(2) gives each mount but the jail's own root the
// identity 0 and the name "[restricted]", so of the three things by which internal/vfs tells
// mounts apart only st_dev is left. The window has no foreign mount, so it cannot show this.
//
// As root in the FreeBSD VM, with a dataset that may get children:
//
//	GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -o oldspace.test ./internal/oldspace
//	HFS_ZFS_MOUNTS=POOL/fl5 ./oldspace.test -test.v -test.run '^TestReviewPairMountsSeenFromAJail$'

const jailedEnv = "HFS_PAIR_REVIEW_JAILED"

func TestReviewPairMountsSeenFromAJail(t *testing.T) {
	if want := os.Getenv(jailedEnv); want != "" {
		removeInTheJail(t, want)
		return
	}
	if os.Geteuid() != 0 {
		t.Skip("needs root for the jail and the mounts")
	}
	mounts := mounters(t)
	t.Run("no-mount", func(t *testing.T) { jailCase(t, mounts[0], "") })
	for _, m := range mounts {
		for _, part := range []string{"journal", "data/objects/3"} {
			t.Run(m.name+"/"+strings.ReplaceAll(part, "/", "_"), func(t *testing.T) { jailCase(t, m, part) })
		}
	}
}

// jailCase makes two workspaces, mounts something in the old one if part names a place, and has
// this program remove that one from inside a jail.
func jailCase(t *testing.T, m mounter, part string) {
	base := m.dir
	if base == "" {
		base = t.TempDir()
	} else {
		var err error
		base, err = os.MkdirTemp(base, "jailed")
		must(t, err)
	}
	// As in the window the volume is on a mount of its own, and not on that of the jail's root, whose
	// name the jail would see as "/". And what nullfs mounts is of the volume's own file system.
	root := filepath.Join(base, "root")
	vol := filepath.Join(root, "vol")
	foreign, dir := filepath.Join(vol, "source"), filepath.Join(vol, "workspaces")
	must(t, os.MkdirAll(vol, 0o700))
	if _, err := command(t, "mount", "-t", "tmpfs", "tmpfs", vol); err != nil {
		t.Skip("no tmpfs here")
	}
	t.Cleanup(func() { _, _ = command(t, "umount", vol) })
	for _, d := range []string{foreign, dir} {
		must(t, os.Mkdir(d, 0o700))
	}
	copySelf(t, filepath.Join(root, "test"))
	f, err := vfs.NewOS(t.Context(), dir)
	must(t, err)
	t.Cleanup(func() { _ = f.Close() })
	workspace(t, f, id(1), 5)
	workspace(t, f, id(2), 5)
	must(t, Proven(t.Context(), f, volume, id(2)))
	want, seen := "gone", ""
	if part != "" {
		want, seen = "stays", m.mount(t, foreign, filepath.Join(dir, id(1), part))
		must(t, os.WriteFile(filepath.Join(seen, "precious"), []byte("all acknowledged data"), 0o600))
	}
	cmd := exec.Command("jail", "-c", "path="+root, "command=/test", "-test.v", "-test.run=^TestReviewPairMountsSeenFromAJail$")
	cmd.Env = append(os.Environ(), jailedEnv+"="+want)
	out, err := cmd.CombinedOutput()
	t.Logf("in the jail: %v\n%s", err, out)
	if err != nil {
		t.Fail()
	}
	if seen != "" {
		if _, err := os.Stat(filepath.Join(seen, "precious")); err != nil {
			t.Errorf("A FILE BEHIND THE MOUNT IS GONE: %v", err)
		}
	}
}

func removeInTheJail(t *testing.T, want string) {
	var s unix.Statfs_t
	must(t, unix.Statfs("/vol/workspaces", &s))
	name := unix.ByteSliceToString(s.Mntonname[:])
	t.Logf("statfs: name %q, identity %v", name, s.Fsid)
	if name == "/" || s.Fsid != (unix.Fsid{}) {
		t.Error("this jail sees the mount, so the case shows nothing")
	}
	f, err := vfs.NewOS(t.Context(), "/vol/workspaces")
	must(t, err)
	defer func() { _ = f.Close() }()
	_, err = Remove(t.Context(), f, volume, id(1), noPause)
	t.Logf("Remove: %v", err)
	if (err == nil) != (want == "gone") {
		t.Errorf("want that the workspace %s", want)
	}
}

// copySelf holds the lock against a fork that would inherit the file open for writing.
func copySelf(t *testing.T, to string) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	self, err := os.Executable()
	must(t, err)
	in, err := os.Open(self)
	must(t, err)
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o500)
	must(t, err)
	_, err = io.Copy(out, in)
	must(t, err)
	must(t, out.Close())
}
