package nativesuite

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/sockpath"
)

// Event is one line of a node's events.jsonl, in that guest's own time. What:
//
//	start   Name got a process
//	signal  a signal was sent to Name by our order
//	exit    Name ended; Asked says that we had told it to
//	stage   the part's stage Name begins
//	reach   an echo from node Name was tried; OK says that it came
//	build   the build Name is about to start; Text has its program's hash and the arguments
//	probe   node Name was greeted in a later wire version; OK says that it hung up
//	knock   a connection was tried as Name says: TCP and OK (a session) say how far it came
//	fact    the guest's script measured Name: Text, or the number Code
//	note    anything else worth reading
type Event struct {
	T      time.Time `json:"t"`
	Node   int       `json:"node"` // that wrote it
	What   string    `json:"what"`
	Name   string    `json:"name"`
	PID    int       `json:"pid,omitempty"`
	Signal string    `json:"signal,omitempty"`
	Code   int       `json:"code,omitempty"`
	Asked  bool      `json:"asked,omitempty"`
	OK     bool      `json:"ok,omitempty"`
	TCP    string    `json:"tcp,omitempty"`
	Text   string    `json:"text,omitempty"`
}

func (g Guest) event(part string, e Event) error {
	e.Node = g.Self
	if e.T.IsZero() {
		e.T = time.Now().UTC()
	}
	if err := os.MkdirAll(g.partDir(part), 0o700); err != nil {
		return err
	}
	return appendLine(filepath.Join(g.partDir(part), "events.jsonl"), e)
}

// Stage begins the part's next stage.
func (g Guest) Stage(part, name string) error {
	return g.event(part, Event{What: "stage", Name: name})
}

// stopWait is how long a process may take to end after SIGTERM.
const stopWait = 45 * time.Second

var signals = map[string]syscall.Signal{"KILL": syscall.SIGKILL, "STOP": syscall.SIGSTOP, "CONT": syscall.SIGCONT, "TERM": syscall.SIGTERM}

// supervisor is the parent of one process. Only a parent can signal a process
// without the danger of hitting another one that got its number.
type supervisor struct {
	g          Guest
	part, name string
	cmd        *exec.Cmd
	mu         sync.Mutex
	asked      bool // KILL or TERM was sent
	ended      bool
	done       chan struct{}
}

type supervisorReply struct {
	PID   int    `json:"pid"`
	Error string `json:"error,omitempty"`
}

// Start runs argv as name under a supervisor of its own that outlives the
// caller. It returns once the process exists.
func (g Guest) Start(part, name string, argv []string) error {
	if err := sockpath.Check("the supervisor's socket", g.supervisor(name)); err != nil {
		return err
	}
	for _, dir := range []string{g.partDir(part), filepath.Join(g.Root, "run")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	if err := g.gone(name); err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, append([]string{"supervise", "-root", g.Root, "-part", part, "-name", name, "--"}, argv...)...)
	cmd.ExtraFiles, cmd.SysProcAttr, cmd.Dir = []*os.File{w}, &syscall.SysProcAttr{Setsid: true}, "/"
	if err := cmd.Start(); err != nil {
		_ = w.Close()
		return err
	}
	_ = w.Close()
	answer, err := io.ReadAll(r)
	if err != nil || string(answer) != "started\n" {
		return fmt.Errorf("%s did not start: %s", name, strings.TrimSpace(string(answer)))
	}
	return cmd.Process.Release()
}

// Supervise is the supervisor's process. It tells its starter through file
// descriptor 3, runs argv, serves orders on a socket and ends with argv.
func (g Guest) Supervise(part, name string, argv []string) error {
	syscall.CloseOnExec(3) // the starter reads until nobody holds it
	ready := os.NewFile(3, "starter")
	s := &supervisor{g: g, part: part, name: name, done: make(chan struct{})}
	l, err := s.start(argv)
	if err != nil {
		_, _ = fmt.Fprintln(ready, err)
		return errors.Join(err, ready.Close())
	}
	_, _ = fmt.Fprintln(ready, "started")
	_ = ready.Close()
	served := make(chan struct{})
	go func() {
		defer close(served)
		s.serve(l)
	}()
	err = s.wait()
	err = errors.Join(err, l.Close())
	<-served
	return err
}

func (s *supervisor) start(argv []string) (net.Listener, error) {
	log, err := os.OpenFile(filepath.Join(s.g.partDir(s.part), s.name+".log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() { _ = log.Close() }()
	path := s.g.supervisor(s.name)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if u, ok := l.(*net.UnixListener); ok {
		u.SetUnlinkOnClose(false) // the path may be a later supervisor's by then
	}
	s.cmd = exec.Command(argv[0], argv[1:]...)
	s.cmd.Stdout, s.cmd.Stderr, s.cmd.Dir = log, log, "/"
	born := time.Now().UTC() // before it can say anything
	if err := s.cmd.Start(); err != nil {
		return nil, errors.Join(err, l.Close())
	}
	if err := s.g.event(s.part, Event{T: born, What: "start", Name: s.name, PID: s.cmd.Process.Pid}); err != nil {
		// Nobody would know of it.
		err = errors.Join(err, s.cmd.Process.Kill())
		_ = s.cmd.Wait()
		return nil, errors.Join(err, l.Close())
	}
	return l, nil
}

func (s *supervisor) wait() error {
	_ = s.cmd.Wait() // the state says all
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = true
	defer close(s.done)
	e := Event{What: "exit", Name: s.name, PID: s.cmd.Process.Pid, Code: s.cmd.ProcessState.ExitCode(), Asked: s.asked}
	if st, ok := s.cmd.ProcessState.Sys().(syscall.WaitStatus); ok && st.Signaled() {
		e.Signal = st.Signal().String()
	}
	return s.g.event(s.part, e)
}

// serve returns after l is closed and every order has its answer: the one that
// ended the process, too.
func (s *supervisor) serve(l net.Listener) {
	var open sync.WaitGroup
	defer open.Wait()
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		open.Go(func() {
			defer func() { _ = c.Close() }()
			_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
			order, err := bufio.NewReader(c).ReadString('\n')
			if err != nil {
				return
			}
			r := supervisorReply{PID: s.cmd.Process.Pid}
			if err := s.order(strings.TrimSpace(order)); err != nil {
				r.Error = err.Error()
			}
			_ = json.NewEncoder(c).Encode(r)
		})
	}
}

func (s *supervisor) order(order string) error {
	switch order {
	case "status":
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ended {
			return errors.New("ended")
		}
		return nil
	case "END":
		return s.end()
	}
	return s.signal(order)
}

func (s *supervisor) signal(name string) error {
	sig, ok := signals[name]
	if !ok {
		return fmt.Errorf("unknown signal %q", name)
	}
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return errors.New("it had ended already")
	}
	err := s.cmd.Process.Signal(sig)
	if err == nil {
		s.asked = s.asked || name == "KILL" || name == "TERM"
		err = s.g.event(s.part, Event{What: "signal", Name: s.name, Signal: name})
	}
	s.mu.Unlock()
	if err == nil && name == "KILL" {
		<-s.done
	}
	return err
}

// end is a clean stop. A process that does not follow it is killed, so that the
// run can go on, and the exit event then names the signal: the judge sees it.
func (s *supervisor) end() error {
	if err := s.signal("CONT"); err != nil {
		return err
	}
	if err := s.signal("TERM"); err != nil {
		return err
	}
	select {
	case <-s.done:
		return nil
	case <-time.After(stopWait):
	}
	if err := s.g.event(s.part, Event{What: "note", Name: s.name, Text: fmt.Sprintf("does not end %v after SIGTERM", stopWait)}); err != nil {
		return err
	}
	return errors.Join(fmt.Errorf("%s did not end after SIGTERM and was killed", s.name), s.signal("KILL"))
}

// ask sends one order to the supervisor of name.
func (g Guest) ask(name, order string) (supervisorReply, error) {
	var r supervisorReply
	c, err := net.DialTimeout("unix", g.supervisor(name), 5*time.Second)
	if err != nil {
		return r, fmt.Errorf("%s has no supervisor: %w", name, err)
	}
	defer func() { _ = c.Close() }()
	if err := c.SetDeadline(time.Now().Add(stopWait + 15*time.Second)); err != nil {
		return r, err
	}
	if _, err := fmt.Fprintln(c, order); err != nil {
		return r, err
	}
	if err := json.NewDecoder(c).Decode(&r); err != nil {
		return r, fmt.Errorf("%s: its supervisor gave no answer: %w", name, err)
	}
	if r.Error != "" {
		return r, fmt.Errorf("%s: %s", name, r.Error)
	}
	return r, nil
}

// Signal sends KILL, STOP or CONT to a supervised process.
func (g Guest) Signal(name, signal string) error {
	_, err := g.ask(name, signal)
	return err
}

// End stops a supervised process cleanly. One that runs no more is fine here:
// its exit event tells whether that was in order.
func (g Guest) End(name string) error {
	if _, err := g.ask(name, "status"); err != nil {
		return g.orphan(name)
	}
	_, err := g.ask(name, "END")
	return err
}

// gone is nil if name does not run.
func (g Guest) gone(name string) error {
	if _, err := g.ask(name, "status"); err == nil {
		return fmt.Errorf("%s runs", name)
	}
	return g.orphan(name)
}

// orphan: that no supervisor answers does not prove that its process ended, since a
// supervisor can be killed alone. So a start of name without an exit on record has to
// have no process any more. A number that another process got since counts as running:
// nobody signals it from here, and the caller stops.
func (g Guest) orphan(name string) error {
	files, err := filepath.Glob(filepath.Join(g.Root, "parts", "*", "events.jsonl"))
	if err != nil {
		return err
	}
	for _, file := range files {
		events, _ := readLines[Event](file) // a damaged line is the judge's
		open := map[int]bool{}
		for _, e := range events {
			if e.Name == name && (e.What == "start" || e.What == "exit") {
				open[e.PID] = e.What == "start"
			}
		}
		for pid, unended := range open {
			if unended && pid > 0 && !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
				return fmt.Errorf("%s has no supervisor, no end on record, and process %d is there", name, pid)
			}
		}
	}
	return nil
}

// EndAll ends whatever still runs under a supervisor, the daemon first.
func (g Guest) EndAll() error {
	var errs []error
	for _, name := range []string{"observe", "daemon", "stream", "echo", "etcd"} {
		errs = append(errs, g.End(name))
	}
	return errors.Join(errs...)
}
