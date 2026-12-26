package powercut

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

const ownNetEnv = "HFS_POWERCUT_OWN_NET"

// inOwnNet runs the test again in a network of its own, where the real daemon has its two
// addresses and the client its reserved ports, whoever runs the tests. True: this is that run.
func inOwnNet(t *testing.T) bool {
	t.Helper()
	if os.Getenv(ownNetEnv) == t.Name() {
		if err := loopbackUp(); err != nil {
			t.Fatal(err)
		}
		realDaemon(t)
		return true
	}
	t.Parallel()
	cmd := exec.Command(os.Args[0], "-test.run=^"+strings.ReplaceAll(t.Name(), "/", "$/^")+"$", "-test.v", "-test.timeout=50m")
	cmd.Env = append(os.Environ(), ownNetEnv+"="+t.Name())
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET | syscall.CLONE_NEWNS, Pdeathsig: syscall.SIGKILL}
	if os.Geteuid() != 0 {
		cmd.SysProcAttr.Cloneflags |= syscall.CLONE_NEWUSER
		cmd.SysProcAttr.UidMappings = []syscall.SysProcIDMap{{HostID: os.Getuid(), Size: 1}}
		cmd.SysProcAttr.GidMappings = []syscall.SysProcIDMap{{HostID: os.Getgid(), Size: 1}}
	}
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	err := start(cmd)
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.ENOSPC) {
		t.Skipf("this system gives no network of its own (%v), so the real daemon was not run", err)
	}
	if err == nil {
		err = cmd.Wait()
	}
	t.Log(out.String())
	if err != nil {
		t.Fatal(err)
	}
	return false
}

// limited gives dir a file system of its own, whose size plays the quota of a dataset. The
// writer, which is another process of this program, finds it by the variable.
func limited(t *testing.T, dir string) {
	t.Helper()
	if err := errors.Join(unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""), os.MkdirAll(dir, 0o700), unix.Mount("limited", dir, "tmpfs", 0, "mode=700,size=512m")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(dir, unix.MNT_DETACH) })
	t.Setenv(limitedEnv, dir)
}

const limitedEnv = "HFS_POWERCUT_LIMITED"

func init() {
	zfs := quotaOf
	quotaOf = func(of string, slack int64) error {
		dir := os.Getenv(limitedEnv)
		if dir == "" {
			return zfs(of, slack)
		}
		size := int64(512 << 20)
		if slack >= 0 {
			var s unix.Statfs_t
			if err := unix.Statfs(dir, &s); err != nil {
				return err
			}
			size = int64(s.Blocks-s.Bfree)*s.Bsize + slack
		}
		return unix.Mount("limited", dir, "tmpfs", unix.MS_REMOUNT, fmt.Sprintf("size=%d", size))
	}
}

func loopbackUp() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		return err
	}
	r, err := unix.NewIfreq("lo")
	if err == nil {
		r.SetUint16(unix.IFF_UP | unix.IFF_RUNNING)
		err = unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, r)
	}
	return errors.Join(err, unix.Close(fd))
}
