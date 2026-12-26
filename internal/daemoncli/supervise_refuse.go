package daemoncli

// The supervisor's own answers: refuse-all on the export's port, with the host API of
// supervise_api.go beside it.

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// refusal is one time in which this process answers NFS3ERR_IO, or tries to.
type refusal struct {
	s         *supervisor
	ready     <-chan []byte
	done      chan error // nil while no server runs
	cancel    context.CancelFunc
	failed    string      // why this process does not answer
	listening atomic.Bool // this process has the export's port
	api       *refusingAPI
	apiNext   time.Time // no try to start the host API before
}

// refuse answers every volume call with NFS3ERR_IO, from this process, until a stop
// is accepted (true) or an operator asks for the daemon with SIGHUP and it can be
// started (false). It returns only after its listener is closed. The caller holds
// the records' lock all the time, or has none; then only prepare can get it.
//
// The server starts before the stop file is written: a disk that hangs may delay this
// loop, but not the answers.
func (s *supervisor) refuse(ctx context.Context) (stopped bool) {
	r := &refusal{s: s, cancel: func() {}}
	r.listen(ctx)
	tick := time.NewTicker(superviseRetry)
	defer tick.Stop()
	reminded := time.Now()
	for {
		select {
		case <-r.ready:
			r.answers(ctx)
		case err := <-r.done:
			r.silent(err)
		case <-tick.C:
			if r.done == nil {
				r.listen(ctx)
			}
			r.tendAPI(ctx)
			if r.listening.Load() {
				s.keepNo(ctx) // if it could not be written before
			}
			if time.Since(reminded) >= superviseReminder {
				reminded = time.Now()
				r.remind(ctx)
			}
		case sig := <-s.sigs:
			if stopped, done := r.signal(ctx, sig); done {
				return stopped
			}
		}
	}
}

// listen starts the refuse-all server, unless another process has the volume open.
func (r *refusal) listen(ctx context.Context) {
	s := r.s
	// If the look itself fails or hangs, a daemon of these records is still
	// excluded by their lock, and any other server by the port.
	held, err := within(&s.volume, "the look at the volume's lock", func() (bool, error) { return volumeHeld(s.c), nil }, nil)
	if err != nil && r.failed == "" {
		s.logger.Warn("the volume's lock is unknown", "error", err)
	}
	if held {
		s.keepNo(ctx)
		if text := errVolumeHeld.Error(); text != r.failed {
			r.failed = text
			pid := s.otherPID(ctx)
			s.tell("waiting", text, pid)
			s.logger.Error("another process has the volume open; the supervisor answers when it ends (pid 0: unknown)", "pid", pid, "volume_dir", s.c.VolumeDir, "reason", s.reason)
		}
		return
	}
	var run context.Context
	run, r.cancel = context.WithCancel(ctx)
	first := newFirstLine()
	r.ready, r.done = first.ready, make(chan error, 1)
	go func(done chan<- error) { done <- runNFSRefuseAll(run, s.c, first, s.logger) }(r.done)
}

// answers notes that the refuse-all server listens.
func (r *refusal) answers(ctx context.Context) {
	s := r.s
	r.failed = ""
	r.listening.Store(true)
	s.tell("refusing", s.reason, 0)
	s.logger.Error("the export is not served: every volume call answers NFS3ERR_IO until an operator repairs the cause and sends SIGHUP", "reason", s.reason)
	if err := s.markKilled(); err != nil {
		s.logger.Error("the stop file was not written", "error", err)
	}
	s.keepNo(ctx)
	r.tendAPI(ctx)
}

// silent notes that the refuse-all server has ended or could not listen.
func (r *refusal) silent(err error) {
	r.done = nil
	r.cancel()
	r.listening.Store(false)
	if r.api != nil {
		r.api.cancel()
	}
	if text := fmt.Sprint(err); text != r.failed {
		r.failed = text
		r.s.tell("unanswered", text, 0)
		r.s.logger.Error("NOTHING ANSWERS the export: hard mounts wait; trying again", "error", text, "reason", r.s.reason)
	}
}

func (r *refusal) remind(ctx context.Context) {
	pid := 0
	if r.done == nil {
		pid = r.s.otherPID(ctx)
	}
	r.s.logger.Error("the export is still not served", "reason", r.s.reason, "not_answering", r.failed, "other_pid", pid)
}

// quit returns once the refuse-all server has closed its listener.
func (r *refusal) quit() {
	r.cancel()
	if r.done != nil {
		<-r.done
	}
	r.listening.Store(false)
}

// signal acts on a stop and on SIGHUP. done says that this process no longer answers.
func (r *refusal) signal(ctx context.Context, sig os.Signal) (stopped, done bool) {
	switch {
	case isStop(sig):
		if !r.s.mayStop(ctx) {
			return false, false
		}
		// No stage is recorded, and this host API cannot make one. A call that hangs in
		// it ends with the process, as in a crash.
		if err := r.endAPI(); err != nil {
			r.s.logger.Warn("stopping all the same: no stage is recorded", "error", err)
		}
		r.quit()
		r.s.logger.Info("export supervisor stopped; no stage is recorded and nothing answers now")
		return true, true
	case sig == syscall.SIGHUP:
		return false, r.handOver(ctx)
	case sig == syscall.SIGUSR1 && r.s.judges:
		// It may have come while the supervisor decided. The reason of that no stays.
		r.s.logger.Info("SIGUSR1 changes nothing: no daemon of this supervisor runs, and only SIGHUP starts one", "reason", r.s.reason)
	}
	return false, false
}

// handOver makes way for the daemon if it can be started. Until then the answers go on.
func (r *refusal) handOver(ctx context.Context) bool {
	s := r.s
	err := s.prepare(ctx)
	if err == nil {
		err = s.markKilled() // or the daemon might say that the last server stopped cleanly
	}
	if err == nil {
		r.warnStart(ctx) // asks the host API
		err = r.endAPI() // the daemon opens the same records
	}
	if err != nil {
		s.logger.Error("the daemon cannot be started; the supervisor keeps refusing", "error", err)
		return false
	}
	r.quit()
	s.asked = true
	s.logger.Info("starting the daemon on an operator's request", "refused_because", strings.TrimSpace(s.reason))
	return true
}
