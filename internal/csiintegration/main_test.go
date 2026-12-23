//go:build linux

package csiintegration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csicommand"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// The environment of a run.
const (
	envOn     = "HFS_CSI_NFS"     // 1: run; anything else: every case is skipped
	envHard   = "HFS_CSI_HARD"    // 1: the real, hard mounts; only in a disposable VM
	envDaemon = "HFS_CSI_DAEMON"  // a built cmd/homelabfs
	envKeep   = "HFS_CSI_KEEP"    // 1: keep the run directory of a case that passed
	envInside = "HFS_CSI_INSIDE"  // the machine's network namespace; set for the process in its private ones
	envRole   = "HFS_CSI_ROLE"    // set for the processes that a case starts
	hung      = 60 * time.Second  // without a finished step the watchdog stops the servers
	stopGrace = 90 * time.Second  // for a process that was asked to end
	patience  = 100 * time.Second // for a state that the servers reach by themselves
)

// TestMain is also the main function of the processes that a case starts, and it
// puts a run into namespaces of its own before the first test.
func TestMain(m *testing.M) {
	switch role := os.Getenv(envRole); role {
	case "":
	case "etcd", "driver", "routed-driver":
		if err := runRole(role, os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, role+":", err)
			os.Exit(1)
		}
		os.Exit(0)
	default:
		fmt.Fprintln(os.Stderr, "unknown role")
		os.Exit(2)
	}
	if os.Getenv(envOn) == "1" && os.Getenv(envInside) == "" && missing() == "" {
		os.Exit(isolate())
	}
	os.Exit(m.Run())
}

func runRole(role string, args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if role == "etcd" {
		return runEtcd(ctx, args)
	}
	defer nodemount.PrivateNamespaceForTest(os.Getenv(envHard) != "1")()
	if role == "driver" {
		return csicommand.Run(ctx, args, os.Stderr)
	}
	return runRoutedDriver(ctx, args)
}

// missing names what this machine lacks for the cases, or is empty.
func missing() string {
	if os.Geteuid() != 0 {
		return "root"
	}
	for _, name := range []string{"unshare", "mount", "umount", "mount.nfs", "ip", "/usr/sbin/nft"} {
		if _, err := exec.LookPath(name); err != nil {
			return name
		}
	}
	known, err := os.ReadFile("/proc/filesystems")
	if err != nil {
		return err.Error()
	}
	// mount loads the module itself; here it is enough that there is one.
	if !strings.Contains(string(known), "\tnfs\n") && exec.Command("modprobe", "--dry-run", "--quiet", "nfs").Run() != nil {
		return "an NFS client in the kernel"
	}
	return ""
}

const ownTable = "mkdir -p /run/mount && mount -n -t tmpfs -o mode=755,size=1m none /run/mount"

// isolated is a command in namespaces of its own. The network there has no link: the
// workers' links are elsewhere (netns), and umount.nfs asks the server that it unmounts.
// A call outside them, such as umount, must not carry that to the machine's network.
// mount and umount note their mounts in /run/mount/utab, so a case has that directory
// for itself too; without it nothing runs. -n: this mount is not noted either.
func isolated(argv ...string) *exec.Cmd {
	return exec.Command("unshare", append([]string{"--mount", "--pid", "--net", "--fork", "--kill-child", "--mount-proc", "--propagation", "private", "sh", "-c", ownTable + ` && "$@"; exit $?`, "sh"}, argv...)...)
}

// isolate runs this test binary again in private mount, PID and network namespaces. The
// mounts are seen nowhere else, and the end of the first process there ends every
// other one and with them the last mount, whatever happened before. The shell is
// that first process, because one has to reap the mount children of killed drivers.
func isolate() int {
	machine, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	c := isolated(os.Args...)
	c.Env = append(os.Environ(), envInside+"="+machine)
	c.Stdin, c.Stdout, c.Stderr = nil, os.Stdout, os.Stderr
	err = c.Run()
	var ended *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ended) && ended.ExitCode() > 0:
		return ended.ExitCode()
	}
	fmt.Fprintln(os.Stderr, "unshare:", err)
	return 1
}
