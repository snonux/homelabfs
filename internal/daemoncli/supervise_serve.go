package daemoncli

// The life of one daemon under the supervisor, from its start until it was reaped.

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const (
	survives = "NOTHING ANSWERS the export: the daemon survives SIGKILL, so it still has the volume; no second server is started until it has ended"
	hangs    = "THE DAEMON HANGS, or was killed and does not end; the export may not answer. It still has the volume, so nothing is ended and no second server is started; SIGHUP restarts it"
)

// child is the daemon that runs now.
type child struct {
	s                       *supervisor
	cmd                     *exec.Cmd
	pid                     int
	timer                   *time.Timer // for the ready line, then for each signal
	ready, ending, survived bool
	restart                 bool
	next                    []os.Signal // what follows if the daemon does not end in time
	why                     string      // why the supervisor ends it unasked
	watch                   watch       // from ready until it is told to end
	hung                    string      // why it seems to hang
	sick                    error       // what was bad in the last answer that the daemon itself gave
	failed                  bool        // SIGUSR1 was passed on
	output                  *firstLine
}

// serve runs the daemon until it was reaped, so that nothing of it is left: no
// listener, no lock. It sets what comes next: the daemon again only if it was
// asked to end and did so cleanly.
func (s *supervisor) serve(ctx context.Context) {
	s.start = false
	cmd, first, err := s.launch()
	if err != nil {
		s.reason = fmt.Sprintf("the daemon was not started: %v", err)
		return
	}
	s.started = true
	d := &child{s: s, cmd: cmd, pid: cmd.Process.Pid, timer: time.NewTimer(s.ready), output: first}
	defer d.timer.Stop()
	defer d.watch.stop()
	s.tell("starting", "", d.pid)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	remind := time.NewTicker(superviseReminder)
	defer remind.Stop()
	for {
		select {
		case line := <-first.ready:
			d.isReady(ctx, line)
		case <-d.timer.C:
			d.late()
		case a := <-d.watch.answers:
			d.answered(a)
		case <-d.watch.ticks():
			d.overdue()
		case <-remind.C:
			d.remind()
		case sig := <-s.sigs:
			d.signal(ctx, sig)
		case err := <-done:
			d.reaped(err)
			return
		}
	}
}

func (d *child) kill(sigs ...os.Signal) {
	_ = d.cmd.Process.Signal(sigs[0]) // an error means that it has ended
	d.next = sigs[1:]
	d.timer.Reset(superviseGrace)
}

func (d *child) end(reason string, sigs ...os.Signal) {
	d.ending = true
	d.watch.stop() // from here on the signals have their own limits
	d.kill(sigs...)
	d.s.tell("ending", reason, d.pid)
}

func (d *child) isReady(ctx context.Context, line []byte) {
	if d.ending {
		return
	}
	if err := d.s.checkReady(line); err != nil {
		d.why = err.Error()
		d.end(d.why, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
		return
	}
	d.ready = true
	d.timer.Stop()
	d.watch = d.s.watchDaemon(ctx, d.pid)
	d.s.tell("serving", "", d.pid)
	d.s.logger.Info("the daemon serves the export under supervision", "pid", d.pid)
}

// late acts on a daemon that is not ready, or has not ended, in time.
func (d *child) late() {
	switch {
	case !d.ending:
		// SIGQUIT leaves a goroutine dump in the log.
		d.why = fmt.Sprintf("the daemon was not ready within %s", d.s.ready)
		d.end(d.why, syscall.SIGQUIT, syscall.SIGKILL)
	case len(d.next) > 0:
		d.s.logger.Error("the daemon does not end", "pid", d.pid, "signal", d.next[0].String())
		d.kill(d.next...)
	default:
		// It is blocked in the kernel and still has its locks and maybe the
		// port. Whatever answered now would be a second server.
		d.survived = true
		d.s.tell("unanswered", "the daemon survives SIGKILL", d.pid)
		d.s.logger.Error(survives, "pid", d.pid)
	}
}

func (d *child) answered(a answer) {
	if a.csi != nil {
		d.s.seeClaim(a.csi.ClaimIOStage)
		d.sick = a.err
	}
	d.watch.answered(a.err)
	if a.err == nil && d.hung != "" {
		d.hung = ""
		d.s.tell("serving", "", d.pid)
		d.s.logger.Warn("the daemon answers again", "pid", d.pid)
	}
}

func (d *child) overdue() {
	why := d.watch.overdue()
	if why == "" {
		return
	}
	first := d.hung == ""
	d.hung = why
	if first {
		d.s.tell("hung", why, d.pid)
		d.remind()
	}
}

func (d *child) remind() {
	switch {
	case d.survived:
		d.s.logger.Error(survives, "pid", d.pid)
	case d.ending || !d.ready:
		d.s.logger.Error("nothing may answer the export: the daemon is starting or ending", "pid", d.pid, "ending", d.ending, "reason", d.why)
	case d.hung != "":
		d.s.logger.Error(hangs, "pid", d.pid, "reason", d.hung)
	case d.s.claimIO != 0:
		d.s.logger.Error(gotIO, "stage", d.s.claimIO)
	}
}

func (d *child) signal(ctx context.Context, sig os.Signal) {
	s := d.s
	switch {
	case isStop(sig):
		if s.stopping || !s.mayStop(ctx) {
			return
		}
		s.stopping = true
		if !d.ending {
			d.end("stop", syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
		}
	case !d.ready || d.ending:
		s.logger.Warn("signal ignored: the daemon is starting or ending", "signal", sig.String())
	case sig == syscall.SIGHUP:
		if _, err := within(&s.volume, "the check of the configuration", func() (checked, error) { return s.check(ctx) }, nil); err != nil {
			s.logger.Error("not restarted: the daemon goes on serving, but could not be started again", "pid", d.pid, "hung", d.hung, "error", err)
			return
		}
		s.warnRestart(ctx, d.pid)
		s.logger.Info("restarting the daemon")
		d.restart = true
		d.end("restart", syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
	case sig == syscall.SIGUSR1: // fail for good (task 865)
		d.failed = true
		_ = d.cmd.Process.Signal(sig)
	}
}

// reaped sets what comes after the daemon.
func (d *child) reaped(err error) {
	s := d.s
	if err == nil && (d.restart || s.stopping) {
		s.start = true
		return
	}
	if s.judges {
		s.last = d.asEnded()
	}
	s.reason = "the daemon exited: exit status 0"
	if err != nil {
		s.reason = fmt.Sprintf("the daemon exited: %v", err)
	}
	if d.why == "" {
		d.why = d.hung
	}
	if d.why != "" {
		s.reason = d.why + "; " + s.reason
	}
}

// asEnded is what the verdict needs. A question that got no answer may have met the end
// itself, so only an interval without a good answer counts as a sign of a hang, or a bad answer.
func (d *child) asEnded() *ended {
	e := &ended{ready: d.ready, ending: d.ending, failed: d.failed, hung: d.hung, tells: d.s.tells, output: d.output}
	e.status, _ = d.cmd.ProcessState.Sys().(syscall.WaitStatus)
	switch {
	case e.hung != "":
	case d.sick != nil:
		e.hung = d.sick.Error()
	case d.watch.missed > 1:
		e.hung = "it had not answered for more than one interval"
	}
	return e
}

// launch starts the daemon in a process group of its own, so that a signal to the
// supervisor's group does not stop it. The daemon also has the reading end of its
// standard output: should the supervisor die first, the ready line does not kill it.
func (s *supervisor) launch() (*exec.Cmd, *firstLine, error) {
	cmd, err := superviseChild(s.config)
	if err != nil {
		return nil, nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	cmd.Stdout, cmd.Stderr, cmd.ExtraFiles = w, s.stderr, []*os.File{r}
	cmd.WaitDelay = superviseGrace
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	_ = w.Close()
	if err != nil {
		_ = r.Close()
		return nil, nil, err
	}
	first := newFirstLine()
	go func() {
		_, _ = io.Copy(first, r) // until the daemon has ended
		close(first.ended)
		_ = r.Close()
	}()
	return cmd, first, nil
}
