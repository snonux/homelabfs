package sshexec

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/launchguard"
)

// vmCommand is vm-bhyve on f3.
const vmCommand = "/usr/local/sbin/vm"

// lockedHelper runs the installed helper on this host, for a caller that holds
// the helper's lock already. The helper skips its own processes when it looks
// for the guest's.
type lockedHelper struct{ path string }

// Run implements Runner.
func (l lockedHelper) Run(ctx context.Context, command string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{l.path, "--locked"}, strings.Fields(command)...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	cmd.WaitDelay = waitDelay
	var out, diag capped
	cmd.Stdout, cmd.Stderr = &out, &diag
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("helper: %w: %s", errors.Join(err, ctx.Err()), firstLine(diag.b.String()))
	}
	if out.over {
		return nil, errors.New("helper: oversized reply")
	}
	return out.b.Bytes(), nil
}

// launchHost implements launchguard.Host on f3 itself.
type launchHost struct {
	client *Client
	vm     string
	out    *os.File // of vm-bhyve; a file, so that nothing waits for a child that keeps it
}

// Look implements launchguard.Host with the helper's read-only inspect.
func (h launchHost) Look(name string) (launchguard.Facts, error) {
	r, err := h.client.call(context.Background(), fencebroker.RPCBudget, "inspect", name)
	if err != nil {
		return launchguard.Facts{}, err
	}
	g, err := inspected(r, name)
	if err != nil {
		return launchguard.Facts{}, err
	}
	f := launchguard.Facts{Stopped: g.PID == "Stopped"}
	if f.Target, err = g.shown(); err != nil {
		return launchguard.Facts{}, err
	}
	if f.Context, err = r.flag("context"); err != nil {
		return launchguard.Facts{}, err
	}
	if f.Closed, err = r.flag("closed"); err != nil {
		return launchguard.Facts{}, err
	}
	// Only the guard itself is left out: a doas or ssh command that names the
	// guest counts too, as the helper cannot tell it from a start.
	own := strconv.Itoa(os.Getpid())
	for _, p := range r["process"] {
		if p != own {
			f.Others = append(f.Others, p)
		}
	}
	if pidPattern.MatchString(g.PID) {
		// Only a process that still runs has a start time.
		if start, err := r.one("start"); err != nil || !startPattern.MatchString(start) {
			return launchguard.Facts{}, fmt.Errorf("%w: %s: pid %s has no start time", ErrPreflight, name, g.PID)
		}
		f.PID = g.PID
	}
	return f, nil
}

// Start implements launchguard.Host. No context ends it: a launch that was
// begun is never cut. The guest gets no descriptor that the guard got from its own
// parent: vm-bhyve's loop and bhyve would keep it, and a lock on it, for the guest's
// life. If they cannot be marked, nothing is started.
func (h launchHost) Start(name string) (ran bool, err error) {
	if err := keepDescriptors(); err != nil {
		return false, fmt.Errorf("inherited descriptors: %w", err)
	}
	cmd := exec.Command(h.vm, "start", name)
	cmd.Env = []string{"PATH=/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/sbin:/usr/local/bin", "LC_ALL=C"}
	cmd.Stdout, cmd.Stderr = h.out, h.out
	if err := cmd.Start(); err != nil {
		return false, err
	}
	return true, cmd.Wait()
}

// launchAsRoot is the launch of the real command: the installed store, root.
func launchAsRoot(ctx context.Context, g launchguard.Guard, name string, id launchguard.Identity) (s launchguard.Started, err error) {
	catching(func() { s, err = g.Launch(ctx, name, id) })
	return s, err
}

// catching runs f while no signal that Go can catch ends the guard, and with it
// its locks: a lost ssh session, a terminal's ^C or ^\, or any other. They are
// caught and not ignored, because bhyve would inherit that. Before the start
// main's context still ends the launch; afterwards only SIGKILL does, and on
// FreeBSD the signals from 33 on, which no terminal or system tool sends.
func catching(f func()) {
	caught := make(chan os.Signal, 1)
	signal.Notify(caught) // no list: every signal
	defer signal.Stop(caught)
	f()
}

// launchGuest starts one guest of this host under the launch guard, which
// refuses any store and copy but the installed ones.
func (c cli) launchGuest(ctx context.Context, args []string) error {
	var store, copied, name, launch, incarnation string
	if err := parse("launch", args, func(f *flag.FlagSet) {
		f.StringVar(&store, "store", "", "")
		f.StringVar(&copied, "copy", "", "")
		f.StringVar(&name, "name", "", "")
		f.StringVar(&launch, "launch", "", "")
		f.StringVar(&incarnation, "incarnation", "", "")
	}); err != nil {
		return err
	}
	if store == "" || copied == "" || name == "" || (launch == "") != (incarnation == "") {
		return errors.New(usage)
	}
	var id launchguard.Identity
	if launch != "" {
		var err error
		if id.Launch, err = parseUUID(launch); err != nil {
			return err
		}
		if id.Incarnation, err = parseUUID(incarnation); err != nil {
			return err
		}
	}
	helper := filepath.Join(store, "bin", "hfs-fence-host")
	s, err := c.launch(ctx, launchguard.Guard{
		Store: store, Copy: copied,
		Host: launchHost{client: NewClient(lockedHelper{helper}), vm: vmCommand, out: os.Stderr},
		// Nothing is done about a lost terminal: the guest matters more.
		Say: func(format string, a ...any) { _, _ = fmt.Fprintf(c.out, format+"\n", a...) },
	}, name, id)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.out, "%s runs: pid %s launch %v incarnation %v\n", name, s.PID, s.Launch.Launch, s.Launch.Incarnation)
	return err
}

// closeRangeCloexec is CLOSE_RANGE_CLOEXEC, the same number in Linux and FreeBSD
// (sys/unistd.h of releng/15.1); x/sys names it only for Linux.
const closeRangeCloexec = 1 << 2

// keepDescriptors marks every descriptor above 2 close-on-exec, so that no child
// inherits one that this process got from its own parent. Go opens its own that
// way already. They stay open here.
func keepDescriptors() error {
	if _, _, errno := unix.Syscall(unix.SYS_CLOSE_RANGE, 3, uintptr(^uint32(0)), closeRangeCloexec); errno != 0 {
		return fmt.Errorf("close_range: %w", errno)
	}
	return nil
}
