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

func (c NodeConfig) checkStaging(p string) error {
	return checkPlace(p, c.stagingRoot(), "staging-path")
}

// checkTarget takes only kubelet's own path for the CSI volume of a pod, of this pod
// if the call names it. Between this check and the mount somebody who can write on
// the way could still lead it elsewhere, and there only kubelet writes. Every other
// place below pods can be a pod's, such as an emptyDir on the disk.
func (c NodeConfig) checkTarget(p, pod string) error {
	if !c.isTarget(p, pod) {
		return fail(codes.InvalidArgument, "target-path", "%q is not %s/<UID of the pod>/%s/<name>/mount", p, c.targetRoot(), podVolumes)
	}
	return checkPlace(p, c.targetRoot(), "target-path")
}

// podVolumes is where kubelet has a pod's CSI volumes.
const podVolumes = "volumes/kubernetes.io~csi"

// isTarget looks at the form of a clean path only. An empty pod is any pod.
func (c NodeConfig) isTarget(p, pod string) bool {
	rest, ok := strings.CutPrefix(p, c.targetRoot()+"/")
	parts := strings.Split(rest, "/")
	return ok && len(parts) == 5 && (pod == "" || parts[0] == pod) && parts[1]+"/"+parts[2] == podVolumes && parts[4] == "mount"
}

// checkKubeletDir checks the directory's name and that every mount of the records is
// in a place that a call can name: no other one could be ended.
func (c NodeConfig) checkKubeletDir() error {
	if err := checkPath(c.KubeletDir, "kubelet-directory"); err != nil {
		return err
	}
	for _, r := range c.Mounts.Records() {
		ok := below(r.Target, c.stagingRoot())
		if r.ID.Publication != 0 {
			ok = c.isTarget(r.Target, "")
		}
		if r.Holds() && !ok {
			return fmt.Errorf("csidriver: %s may still be mounted and is no place of kubelet's in %s", r.Target, c.KubeletDir)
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
