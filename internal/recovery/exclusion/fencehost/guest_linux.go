package fencehost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/handin"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// guest is one VM. Its lock is held while it starts, so nobody proves an end meanwhile.
type guest struct {
	name string // for vm.sh
	dir  string // of vm.sh
	id   record.UUID

	mu      sync.Mutex
	member  Member
	launch  codec.NodeLaunch
	pid     int
	process *os.File      // a pidfd: this very process, never another one with its number
	over    chan struct{} // closed when it ended
	ended   time.Time     // set before over is closed
	lost    error         // why the watch failed; set before over is closed
}

// target is the last launch. Its node is known from the enrolment on.
func (g *guest) target() codec.Target {
	l := g.launch
	l.Node = g.member.Node
	return codec.Target{VM: g.id, Launch: l}
}
func (g *guest) disk() string   { return g.dir + "/root.qcow2" }
func (g *guest) socket() string { return g.dir + "/qmp.sock" }

// serial names the launch to its guest. It comes with the machine, as Takeover part 8 ("Whose incarnation the stop names") wants
// it, and is on no disk. The guest reads it by homelabfs guest-launch, as on a real host.
func (g *guest) serial() string {
	serial, _ := handin.Text(g.target())
	return serial
}

func (g *guest) arguments() string {
	u := hex.EncodeToString(g.id[:])
	u = u[:8] + "-" + u[8:12] + "-" + u[12:16] + "-" + u[16:20] + "-" + u[20:]
	serial, sku := handin.Text(g.target())
	return "-qmp unix:" + g.socket() + ",server=on,wait=off -smbios type=1,uuid=" + u + ",serial=" + serial + ",sku=" + sku
}

// processes are all processes that name the disk of this VM as QEMU does.
func (g *guest) processes() (pids []int, err error) {
	all, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	for _, d := range all {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		args, err := arguments(pid)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ESRCH) {
			continue // it ended meanwhile
		}
		if err != nil {
			return nil, err // it could be the VM
		}
		for _, a := range args {
			if strings.HasPrefix(a, "file="+g.disk()+",") {
				pids = append(pids, pid)
				break
			}
		}
	}
	return pids, nil
}

func arguments(pid int) ([]string, error) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	return strings.Split(string(raw), "\x00"), err
}

// watch takes hold of the process of the launch that was just started.
func (g *guest) watch(clock fencebroker.Clock) error {
	running, err := g.processes()
	if err != nil || len(running) != 1 {
		return errors.Join(fmt.Errorf("fencehost: %s has the processes %v", g.name, running), err)
	}
	fd, err := unix.PidfdOpen(running[0], unix.PIDFD_NONBLOCK)
	if err != nil {
		return fmt.Errorf("fencehost: %s: %w", g.name, err)
	}
	process := os.NewFile(uintptr(fd), "pidfd")
	// The number could be another process by now. If this one carries the launch and lives after the look, it is the one held.
	args, err := arguments(running[0])
	mine := false
	for _, a := range args {
		mine = mine || strings.HasPrefix(a, "type=1,") && strings.Contains(a, ",serial="+g.serial()+",sku=")
	}
	if gone, pollErr := exited(fd, 0); err != nil || pollErr != nil || gone || !mine {
		return errors.Join(fmt.Errorf("fencehost: process %d is not the launch of %s (ended: %v)", running[0], g.name, gone), err, pollErr, process.Close())
	}
	g.pid, g.process, g.ended, g.lost = running[0], process, time.Time{}, nil
	over := make(chan struct{})
	g.over = over
	go func() {
		defer close(over)
		if _, err := exited(fd, -1); err != nil {
			g.lost = err
			return
		}
		g.ended = clock.Now()
	}()
	return nil
}

// exited waits until the process of a pidfd has ended, all its threads included.
func exited(fd, milliseconds int) (bool, error) {
	for {
		p := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}} //nolint:gosec // a descriptor
		n, err := unix.Poll(p, milliseconds)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err == nil && n > 0 && p[0].Revents&unix.POLLIN == 0 {
			err = fmt.Errorf("fencehost: poll of a process: %#x", p[0].Revents)
		}
		return n > 0 && err == nil, err
	}
}

// release lets go of a process that ended. One that runs stays watched until this program ends.
func (g *guest) release() error {
	if g.process == nil || !g.isOver() {
		return nil
	}
	err := g.process.Close()
	g.process = nil
	return err
}

// loses takes the power of the VM, and nobody watched it: its host went down with it.
func (g *guest) loses() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	pids, err := g.processes()
	if err != nil {
		return err
	}
	for _, p := range pids {
		if err := unix.Kill(p, unix.SIGKILL); err != nil && !errors.Is(err, unix.ESRCH) {
			return fmt.Errorf("fencehost: %s: %w", g.name, err)
		}
	}
	for until := time.Now().Add(time.Minute); len(pids) != 0; time.Sleep(10 * time.Millisecond) {
		if pids, err = g.processes(); err != nil || time.Now().After(until) {
			return errors.Join(fmt.Errorf("fencehost: %s still has the processes %v", g.name, pids), err)
		}
	}
	if g.over != nil {
		<-g.over
	}
	err = g.release()
	g.over = nil
	return err
}

func (g *guest) isOver() bool {
	select {
	case <-g.over:
		return true
	default:
		return false
	}
}

// executor implements fencebroker.Executor.
type executor struct{ *Host }

// hold gives the guest of a call, locked, if the call names its last launch.
func (x executor) hold(c fencebroker.Call) (*guest, error) {
	g, err := x.guest(func(g *guest) bool { return g.id == c.Target.VM })
	if err != nil {
		return nil, err
	}
	if !g.mu.TryLock() {
		return nil, errors.New("fencehost: the VM is being started")
	}
	if g.target().Launch != c.Launch || g.over == nil {
		g.mu.Unlock()
		return nil, fmt.Errorf("fencehost: launch %v of %s is not the one that is watched", c.Launch.Launch, g.name)
	}
	return g, nil
}

// Stop presses the power button of the VM, and nothing else: a guest that does not follow runs on, and the stop ends UNKNOWN.
// As in the lab a VM that ended by itself takes no stop; the broker then sees by Observe that it is gone.
func (x executor) Stop(ctx context.Context, c fencebroker.Call) error {
	g, err := x.hold(c)
	if err != nil {
		return err
	}
	defer g.mu.Unlock()
	if g.isOver() {
		return errors.New("fencehost: the launch has ended already")
	}
	x.cfg.Say("fence host: stop %s, attempt %d", g.name, c.Attempt)
	return tell(ctx, g.socket(), min(c.Deadline.Sub(x.cfg.Clock.Now()), x.cfg.Call), `{"execute":"system_powerdown"}`)
}

// Observe says that the launch ended only if this program held its process until its end and no process has the disk.
func (x executor) Observe(_ context.Context, c fencebroker.Call) (fencebroker.Observation, error) {
	o := fencebroker.Observation{Launch: c.Launch, HostBoot: x.kernel.Load().Boot}
	g, err := x.hold(c)
	if err != nil {
		return o, err
	}
	defer g.mu.Unlock()
	if g.isOver() {
		o.Exited, o.Continuous, o.Stopped = g.lost == nil, g.lost == nil, g.ended
	} else {
		o.Continuous = true
	}
	running, err := g.processes()
	o.NoDomain, o.NoReplacement = err == nil && len(running) == 0, err == nil && len(running) == 0
	return o, err
}

// Look implements fencebroker.Looker. Only this host starts the VMs, and it does so with the guest locked: there is no permit and no way
// round it, and a start that is under way is an error here.
func (x executor) Look(_ context.Context, t codec.EnrolledTarget, _ time.Time) (fencebroker.Standing, error) {
	g, err := x.guest(func(g *guest) bool { return g.id == t.VM })
	if err != nil {
		return fencebroker.Standing{}, err
	}
	if !g.mu.TryLock() {
		return fencebroker.Standing{}, errors.New("fencehost: the VM is being started")
	}
	defer g.mu.Unlock()
	running, err := g.processes()
	if err != nil {
		return fencebroker.Standing{}, err
	}
	off := len(running) == 0
	return fencebroker.Standing{HostBoot: x.kernel.Load().Boot, NoPermit: true, Closed: true, NoProcess: off, NoContext: off}, nil
}

// tell gives QEMU a command and waits until it took it.
func tell(ctx context.Context, socket string, limit time.Duration, command string) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if end, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(end)
	}
	lines := bufio.NewScanner(c)
	if !lines.Scan() || !bytes.Contains(lines.Bytes(), []byte(`"QMP"`)) {
		return fmt.Errorf("fencehost: QEMU greets with %q: %w", lines.Text(), lines.Err())
	}
	for _, command := range []string{`{"execute":"qmp_capabilities"}`, command} {
		if _, err := fmt.Fprintln(c, command); err != nil {
			return err
		}
		if err := answer(lines, command); err != nil {
			return err
		}
	}
	return nil
}

func answer(lines *bufio.Scanner, command string) error {
	for lines.Scan() {
		var m struct {
			Return, Error json.RawMessage
			Event         string
		}
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			return err
		}
		switch {
		case m.Event != "":
		case m.Error != nil || m.Return == nil:
			return fmt.Errorf("fencehost: %s: %s", command, lines.Text())
		default:
			return nil
		}
	}
	return fmt.Errorf("fencehost: QEMU does not answer %s: %w", command, errors.Join(lines.Err(), errors.New("no line")))
}
