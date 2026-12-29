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

// startSlow comes with nfs_restart_after_kill once a start took more than 1/slowStart of the time that
// a restart has: the margin is for a busy host and for the history that is still to come (8m5, K3).
const (
	startSlow = "this start was slow: each start reads the volume's whole history, which grows, and an automatic restart after a kill that takes longer than the limit ends in IO errors for the guest"
	slowStart = 4
)

// child is the daemon that runs now.
type child struct {
	s                       *supervisor
	cmd                     *exec.Cmd
	pid                     int
	begun                   time.Time   // when it was launched
	timer                   *time.Timer // for the ready line, then for each signal
	ready, ending, survived bool
	restart                 bool
	next                    []os.Signal // what follows if the daemon does not end in time
	why                     string      // why the supervisor ends it unasked
	watch                   watch       // from ready until it is told to end
	hung                    string      // why it seems to hang
	sick                    error       // what was bad in the last answer that the daemon itself gave
	fence                   string      // what SIGUSR1 did, if it came
	tooLate                 bool        // SIGUSR1 came while it was starting or ending, and did nothing
	output                  *firstLine
	deadline                time.Time // until when it must serve, after an automatic restart; zero once it does
	arms                    bool      // once it is settled, one automatic restart is allowed again
	unread                  bool      // the log says that the records could not be read for that
}

// serve runs the daemon until it was reaped, so that nothing of it is left: no
// listener, no lock. It sets what comes next: the daemon again only if it was
// asked to end and did so cleanly.
func (s *supervisor) serve(ctx context.Context) {
	limit, deadline, arms := s.startLimit(), s.deadline, s.asked && s.judges
	s.start, s.deadline, s.asked, s.no = false, time.Time{}, false, nil
	itself := !deadline.IsZero()
	begun := time.Now()
	cmd, first, err := s.launch(itself)
	if err != nil {
		err = fmt.Errorf("the daemon was not started: %w", err)
		if itself {
			err = s.notAfterAll(err)
		}
		s.reason = err.Error()
		return
	}
	s.started = true
	d := &child{s: s, cmd: cmd, pid: cmd.Process.Pid, begun: begun, timer: time.NewTimer(limit), output: first, deadline: deadline, arms: arms}
	defer d.timer.Stop()
	defer d.watch.stop()
	s.tell("starting", "", d.pid)
	if itself {
		d.sameProgram()
	}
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
			d.answered(ctx, a)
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

// sameProgram looks again once the program runs. launch looked before: the same file at both
// moments is the one that was started. If the look hangs, it is not known what runs, so that is
// ended too.
func (d *child) sameProgram() {
	if err := d.s.lookAtProgram(d.cmd.Path); err != nil {
		d.why = err.Error()
		d.end(d.why, syscall.SIGKILL)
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
	err := d.s.checkReady(line)
	if err == nil && !d.deadline.IsZero() && d.s.begun.digest == "" {
		err = errNotChecked // it should have refused by itself
	}
	if err != nil {
		d.why = err.Error()
		d.end(d.why, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
		return
	}
	d.ready, d.tooLate = true, false // the start went on: what was ignored in it says nothing of a later end
	if !d.deadline.IsZero() {
		d.timer.Reset(time.Until(d.deadline))
		d.watch = d.s.watchDaemon(ctx, d.pid, superviseRetry)
		d.s.logger.Info(restartReady, "pid", d.pid)
		return // prove goes on
	}
	d.timer.Stop()
	d.serving(ctx)
}

func (d *child) serving(ctx context.Context) {
	d.watch = d.s.watchDaemon(ctx, d.pid, superviseProbe)
	d.s.tell("serving", "", d.pid)
	took := time.Since(d.begun)
	d.s.logger.Info("the daemon serves the export under supervision", "pid", d.pid, "start_ms", took.Milliseconds())
	if d.s.judges && took > superviseRestart/slowStart {
		d.s.logger.Warn(startSlow, "pid", d.pid, "start_ms", took.Milliseconds(), "limit_ms", superviseRestart.Milliseconds())
	}
}

// late acts on a daemon that is not ready, or has not ended, in time.
func (d *child) late() {
	switch {
	case !d.ending:
		// SIGQUIT leaves a goroutine dump in the log.
		d.why = fmt.Sprintf("the daemon was not ready within %s", d.s.ready)
		if !d.deadline.IsZero() {
			d.why = fmt.Sprintf("the restarted daemon did not serve within %s of the kill (ready: %t)", superviseRestart, d.ready)
		}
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

func (d *child) answered(ctx context.Context, a answer) {
	if a.csi != nil {
		d.s.seeClaim(a.csi.ClaimIOStage)
		d.sick = a.err
	}
	if !d.deadline.IsZero() {
		d.prove(ctx, a)
		return
	}
	if d.arms && a.err == nil && d.settled(ctx, a) {
		d.arms = false
		d.s.arm()
	}
	d.watch.answered(a.err)
	if a.err == nil && d.hung != "" {
		d.hung = ""
		d.s.tell("serving", "", d.pid)
		d.s.logger.Warn("the daemon answers again", "pid", d.pid)
	}
}

func (d *child) overdue() {
	if !d.deadline.IsZero() {
		return // the deadline is shorter than any sign of a hang
	}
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
	case d.ending || !d.ready || !d.deadline.IsZero():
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
	case sig == syscall.SIGUSR1 && !d.deadline.IsZero() && !d.ending:
		// The operator wants IO. Without the key the export would refuse by now.
		d.fence = "SIGUSR1 ended the automatic restart"
		d.why = d.fence
		d.end(d.why, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
	case !d.ready || d.ending || !d.deadline.IsZero():
		d.tooLate = d.tooLate || sig == syscall.SIGUSR1
		s.logger.Warn("signal ignored: the daemon is starting or ending", "signal", sig.String())
	case sig == syscall.SIGHUP:
		if _, err := within(&s.volume, "the check of the configuration", func() (checked, error) {
			c, err := s.check(ctx)
			if err == nil {
				err = canStart(s.config)
			}
			return c, err
		}, nil); err != nil {
			s.logger.Error("not restarted: the daemon goes on serving, but could not be started again", "pid", d.pid, "hung", d.hung, "error", err)
			return
		}
		s.warnRestart(ctx, d.pid)
		s.logger.Info("restarting the daemon")
		d.restart, s.asked = true, true
		d.end("restart", syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
	case sig == syscall.SIGUSR1: // fail for good (task 865)
		d.fence = "SIGUSR1 had failed the volume for good"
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
	e := &ended{ready: d.ready, ending: d.ending, fence: d.fence, tooLate: d.tooLate, hung: d.hung, tells: d.s.tells, output: d.output, pid: d.pid, at: time.Now()}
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
//
// itself is for a start that no operator asked for. It takes the program of the last daemon
// only, and that refuses any other configuration than the one that was checked.
func (s *supervisor) launch(itself bool) (*exec.Cmd, *firstLine, error) {
	cmd, err := superviseChild(s.config)
	if err != nil {
		return nil, nil, err
	}
	if itself {
		if s.begun.digest == "" {
			return nil, nil, errNotChecked
		}
		cmd.Env = append(cmd.Environ(), checkedEnv+"="+s.begun.digest)
		if err := s.lookAtProgram(cmd.Path); err != nil {
			return nil, nil, err
		}
	} else {
		s.program, _ = os.Stat(cmd.Path) // before the start: a later one must differ if this is replaced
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
	if err := normalMemory(cmd.Process.Pid); err != nil {
		s.logger.Warn("the daemon may have the supervisor's protection from the out-of-memory killer", "error", err)
	}
	first := newFirstLine()
	go func() {
		_, _ = io.Copy(first, r) // until the daemon has ended
		close(first.ended)
		_ = r.Close()
	}()
	return cmd, first, nil
}
