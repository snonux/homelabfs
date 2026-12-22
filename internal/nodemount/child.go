//go:build linux

package nodemount

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// child is one running mount or umount command. The fields below done are set
// before done is closed.
type child struct {
	done     chan struct{}
	finished time.Duration // boot time
	known    bool          // the exit status is known (not an adopted child)
	code     int
	output   string
}

func (c *child) ended() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// busy reports EBUSY: umount.nfs exits 16, umount itself 32 for any failure,
// and both say "is busy" in the C locale. After a driver restart only the text is
// left.
func (c *child) busy() bool {
	return c.known && c.code == 16 || (!c.known || c.code != 0) && strings.Contains(c.output, "is busy")
}

// runner starts children and finds those of an earlier driver process.
type runner interface {
	// start runs argv as the one child of key. errRunning means that an
	// earlier child of key still runs.
	start(key string, argv []string) (*child, error)
	// adopt returns the still running child of key, or nil.
	adopt(key string) (*child, error)
}

var errRunning = errors.New("an earlier child still runs")

// processes runs real commands. Each child inherits an exclusive flock on
// KEY.lock and holds it until it and its helpers end. The lock survives this
// process, has no PID to be reused, and exists before the child does.
type processes struct {
	dir      string
	boottime func() time.Duration
}

const (
	lockPoll    = 100 * time.Millisecond
	outputLimit = 4096
)

func (p processes) start(key string, argv []string) (*child, error) {
	lock, err := p.lock(key)
	// Another child that is just being forked can hold a copy of a lock file
	// for the moment until its exec closes it.
	for i := 0; errors.Is(err, errRunning) && i < 10; i++ {
		time.Sleep(lockPoll)
		lock, err = p.lock(key)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Close() }() // the child keeps its own copy; never LOCK_UN
	// A file, not a pipe: it outlives this process and cannot block the child.
	out, err := os.OpenFile(p.path(key, ".out"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() { _ = out.Close() }()
	cmd := exec.Command(argv[0], argv[1:]...) // no context: nothing may kill it
	cmd.Dir, cmd.Env = "/", []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.Stdout, cmd.Stderr, cmd.ExtraFiles = out, out, []*os.File{lock}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // no signal meant for the driver's group
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &child{done: make(chan struct{}), known: true}
	go func() {
		_ = cmd.Wait() // the status is read below
		c.code = cmd.ProcessState.ExitCode()
		p.finish(key, c)
	}()
	return c, nil
}

func (p processes) adopt(key string) (*child, error) {
	lock, err := p.lock(key)
	if err == nil {
		return nil, lock.Close()
	}
	if !errors.Is(err, errRunning) {
		return nil, err
	}
	c := &child{done: make(chan struct{})}
	go p.finish(key, c)
	return c, nil
}

// finish waits until nothing holds the lock, a helper of the child included.
func (p processes) finish(key string, c *child) {
	for {
		lock, err := p.lock(key)
		if err == nil {
			_ = lock.Close()
			break
		}
		time.Sleep(lockPoll) // on any other error too: not known to have ended
	}
	c.finished = p.boottime()
	if f, err := os.Open(p.path(key, ".out")); err == nil {
		raw, _ := io.ReadAll(io.LimitReader(f, outputLimit)) // diagnostics only
		_ = f.Close()
		c.output = strings.TrimSpace(string(raw))
	}
	close(c.done)
}

// lock takes the lock of key or returns errRunning.
func (p processes) lock(key string) (*os.File, error) {
	f, err := os.OpenFile(p.path(key, ".lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errRunning
		}
		return nil, &fs.PathError{Op: "flock", Path: f.Name(), Err: err}
	}
	return f, nil
}

func (p processes) path(key, suffix string) string { return filepath.Join(p.dir, key+suffix) }

func (c *child) String() string {
	if !c.known {
		return fmt.Sprintf("exit status unknown: %s", c.output)
	}
	return fmt.Sprintf("exit status %d: %s", c.code, c.output)
}
