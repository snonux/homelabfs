package vmproc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// freebsd asks the kernel through sysctl(3), reading only.
type freebsd struct{}

func newSystem() (system, error) { return freebsd{}, nil }

func (freebsd) look(ctx context.Context) (host, []process, error) {
	// Visible before and after: what is hidden meanwhile looks like a process that
	// ended.
	if err := visible(); err != nil {
		return host{}, nil, err
	}
	h, err := thisHost()
	if err != nil {
		return host{}, nil, err
	}
	for range 3 {
		if err := ctx.Err(); err != nil {
			return host{}, nil, err
		}
		before, err := boottime()
		if err != nil {
			return host{}, nil, err
		}
		raw, err := unix.SysctlRaw("kern.proc.proc")
		if err != nil {
			return host{}, nil, fmt.Errorf("kern.proc.proc: %w", err)
		}
		after, err := boottime()
		if err != nil {
			return host{}, nil, err
		}
		if before != after {
			continue // the clock was set meanwhile
		}
		all, err := decodeTable(raw, before)
		if err != nil {
			return host{}, nil, err
		}
		if err := self(all); err != nil {
			return host{}, nil, err
		}
		return h, all, visible()
	}
	return host{}, nil, errors.New("the clock is being set")
}

// self finds this process in the table, as a check of the table's layout.
func self(all []process) error {
	for _, p := range all {
		if p.pid == os.Getpid() && p.uid == uint32(os.Geteuid()) && p.ruid == uint32(os.Getuid()) && p.started > 0 {
			return nil
		}
	}
	return errors.New("this process is not in the process table")
}

func thisHost() (h host, err error) {
	if h.uuid, err = unix.Sysctl("kern.hostuuid"); err != nil {
		return h, fmt.Errorf("kern.hostuuid: %w", err)
	}
	raw, err := unix.SysctlRaw("kern.boot_id")
	if err != nil {
		return h, fmt.Errorf("kern.boot_id: %w", err)
	}
	if copy(h.boot[:], raw) != len(h.boot) || len(raw) != len(h.boot) {
		return h, fmt.Errorf("kern.boot_id of %d bytes", len(raw))
	}
	return h, nil
}

func boottime() (time.Duration, error) {
	raw, err := unix.SysctlRaw("kern.boottime")
	if err != nil {
		return 0, fmt.Errorf("kern.boottime: %w", err)
	}
	return decodeTimeval(raw)
}

// visible fails if the kernel hides processes of the host or of root from this one:
// a hidden process looks exactly like one that ended.
func visible() error {
	want := map[string]uint32{"security.jail.jailed": 0}
	if os.Geteuid() == 0 {
		want["security.bsd.suser_enabled"] = 1 // without it root sees like a user
	} else {
		want["security.bsd.see_other_uids"] = 1
		want["security.bsd.see_other_gids"] = 1
		want["security.bsd.see_jail_proc"] = 1
	}
	for name, value := range want {
		got, err := unix.SysctlUint32(name)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if got != value {
			return fmt.Errorf("%s is %d: not every process is visible", name, got)
		}
	}
	return nil
}

func (freebsd) title(pid int) (string, error) {
	raw, err := unix.SysctlRaw("kern.proc.args", pid)
	return string(raw), err
}

func (freebsd) absent(pid int) (bool, error) {
	_, err := unix.SysctlRaw("kern.proc.pid", pid)
	if errors.Is(err, unix.ESRCH) {
		return true, visible()
	}
	return false, err
}
