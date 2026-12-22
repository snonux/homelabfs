//go:build linux

package nodemount

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// system is everything the Manager reads from the kernel; tests replace it.
type system struct {
	mounts    func() ([]mountEntry, error) // the own namespace
	allMounts func() ([]mountEntry, error) // every namespace of the guest
	// superblocks lists the NFS superblocks of this network namespace, also
	// those that no mount namespace shows any more.
	superblocks func() ([]superblock, error)
	stat        func(path string) (device string, inode uint64, err error)
	boottime    func() time.Duration
	bootID      func() (string, error)
	prepare     func(target string) error // make or check the empty directory below
	placement   func() error              // is this process where mounts must be made
}

func hostSystem() system {
	return system{
		mounts:      func() ([]mountEntry, error) { return readMounts("/proc/self/mountinfo") },
		allMounts:   func() ([]mountEntry, error) { return allMounts("/proc") },
		superblocks: readSuperblocks,
		stat:        statPath,
		boottime:    boottime,
		bootID: func() (string, error) {
			raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
			return strings.TrimSpace(string(raw)), err
		},
		prepare:   func(target string) error { return prepareTarget(target, 0) },
		placement: checkPlacement,
	}
}

// boottime also runs while the guest is suspended and does not follow clock
// changes, so a retry window cannot grow with either.
func boottime() time.Duration {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil {
		panic(fmt.Sprintf("nodemount: CLOCK_BOOTTIME: %v", err)) // Linux has it since 2.6.39
	}
	return time.Duration(ts.Nano())
}

// statPath may block without end on a hard mount; the Manager joins it.
func statPath(path string) (string, uint64, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return "", 0, &fs.PathError{Op: "lstat", Path: path, Err: err}
	}
	return fmt.Sprintf("%d:%d", unix.Major(st.Dev), unix.Minor(st.Dev)), st.Ino, nil
}

// initialPIDNamespace is PROC_PID_INIT_INO: fixed by the kernel.
const initialPIDNamespace = "pid:[4026531836]"

// checkPlacement refuses to work anywhere but in the guest's root mount and
// network namespaces and its initial PID namespace. In a private mount namespace the mounts
// would end with the driver; in a private PID namespace /proc would show only
// some of the guest's mount namespaces, and /proc/1 would be the driver's own; the
// list of NFS superblocks is per network namespace.
func checkPlacement() error {
	pid, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return err
	}
	if pid != initialPIDNamespace {
		return errors.New("not in the guest's initial PID namespace")
	}
	for ns, name := range map[string]string{"mnt": "mount", "net": "network"} {
		self, err := os.Readlink("/proc/self/ns/" + ns)
		if err != nil {
			return err
		}
		root, err := os.Readlink("/proc/1/ns/" + ns)
		if err != nil {
			return err
		}
		if self != root {
			return fmt.Errorf("not in the guest's root %s namespace", name)
		}
	}
	return nil
}

// prepareTarget makes target, or checks that it is an empty directory owned by
// uid, and gives it mode 0555. The caller knows that nothing is mounted there.
func prepareTarget(target string, uid uint32) error {
	parent := filepath.Dir(target)
	if real, err := filepath.EvalSymlinks(parent); err != nil {
		return err
	} else if real != parent {
		return fmt.Errorf("%s is not canonical (it is %s)", parent, real)
	}
	if err := os.Mkdir(target, 0o555); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(target, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != uid {
		return fmt.Errorf("%s is not a directory owned by uid %d", target, uid)
	}
	names, err := os.ReadDir(target)
	if err != nil {
		return err
	}
	if len(names) != 0 {
		return fmt.Errorf("%s is not empty", target)
	}
	if st.Mode&0o7777 == 0o555 {
		return nil
	}
	return os.Chmod(target, 0o555)
}
