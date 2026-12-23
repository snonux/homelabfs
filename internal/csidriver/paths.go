//go:build linux

package csidriver

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"

	"git.buetow.org/homelabfs/internal/nodemount"
)

// stagingRoot is where kubelet stages every CSI volume. The rest of plugins is not
// kubelet's alone: a driver's own directory there can be written from its pod.
func (c NodeConfig) stagingRoot() string {
	return filepath.Join(c.KubeletDir, "plugins/kubernetes.io/csi")
}

func (c NodeConfig) targetRoot() string { return filepath.Join(c.KubeletDir, "pods") }

func (c NodeConfig) checkStaging(p string) error { return checkPlace(p, c.stagingRoot(), "staging-path") }
func (c NodeConfig) checkTarget(p string) error  { return checkPlace(p, c.targetRoot(), "target-path") }

// checkKubeletDir checks the directory's name and that no mount of the records lies
// outside: kubelet would never name that one again.
func (c NodeConfig) checkKubeletDir() error {
	if err := checkPath(c.KubeletDir, "kubelet-directory"); err != nil {
		return err
	}
	for _, r := range c.Mounts.Records() {
		root := c.stagingRoot()
		if r.ID.Publication != 0 {
			root = c.targetRoot()
		}
		if r.Holds() && !below(r.Target, root) {
			return fmt.Errorf("csidriver: %s may still be mounted and is not below %s", r.Target, root)
		}
	}
	return nil
}

func below(p, root string) bool { return strings.HasPrefix(p, strings.TrimSuffix(root, "/")+"/") }

// checkPlace refuses a path that is not below root, or that leads there over a
// symbolic link or another mount. It never looks at the path itself, where a dead
// mount could block. A missing parent passes: nothing is there to end, and the
// library mounts nothing without one.
func checkPlace(p, root, reason string) error {
	if err := checkPath(p, reason); err != nil {
		return err
	}
	if !below(p, root) {
		return fail(codes.InvalidArgument, reason, "%q is not below %s", p, root)
	}
	fd, err := openParent(p, root)
	if err == nil {
		_ = unix.Close(fd)
	}
	if err != nil && !errors.Is(err, unix.ENOENT) {
		return fail(codes.InvalidArgument, reason, "%q leads over a link, another mount or no directory: %v", p, err)
	}
	return nil
}

// openParent opens the directory that holds p, a path below root, over neither a
// link nor a mount below root.
func openParent(p, root string) (int, error) {
	const flags = unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC
	base, err := unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{Flags: flags, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return -1, err
	}
	defer func() { _ = unix.Close(base) }()
	parent, err := filepath.Rel(root, filepath.Dir(p))
	if err != nil {
		return -1, err
	}
	return unix.Openat2(base, parent, &unix.OpenHow{Flags: flags, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV})
}

// removeTarget removes the directory of a target whose mount has ended. rmdir
// removes only an empty directory with nothing mounted on it. Without a record of
// the view (r, known) nothing says that the directory was ever a target, so it
// stays: kubelet removes its own.
func (n *Node) removeTarget(v view, target string, r nodemount.Record, known bool) error {
	if !known || !v.of(r.ID) || r.ID.Publication == 0 {
		return nil
	}
	fd, err := openParent(target, n.c.targetRoot())
	if err == nil {
		err = unix.Unlinkat(fd, filepath.Base(target), unix.AT_REMOVEDIR)
		_ = unix.Close(fd)
	}
	if err != nil && !errors.Is(err, unix.ENOENT) {
		return fail(codes.Internal, "target-not-removed", "%s: %v", target, err)
	}
	return nil
}
