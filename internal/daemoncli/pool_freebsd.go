package daemoncli

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"
)

// poolFailmode gives the ZFS pool that dir is on, and its failmode. Another file system is an
// error.
func poolFailmode(ctx context.Context, dir string) (pool, mode string, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return "", "", fmt.Errorf("%s: %w", dir, err)
	}
	if kind := unix.ByteSliceToString(st.Fstypename[:]); kind != "zfs" {
		return "", "", fmt.Errorf("%s is on %s, not on ZFS", dir, kind)
	}
	pool, _, _ = strings.Cut(unix.ByteSliceToString(st.Mntfromname[:]), "/")
	cmd := exec.CommandContext(ctx, "/sbin/zpool", "get", "-H", "-o", "value", "failmode", pool)
	cmd.Env = []string{}
	raw, err := cmd.Output()
	if err != nil {
		return pool, "", fmt.Errorf("zpool get failmode %s: %w", pool, err)
	}
	return pool, strings.TrimSpace(string(raw)), nil
}
