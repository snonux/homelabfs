package daemoncli

// Whether the supervisor would start a daemon again that was killed from outside (task mc5,
// slice 1, docs/design/Restart-after-kill.md). It only says so in the log, once for each daemon
// that ended, and only with nfs_restart_after_kill. Nothing is started: the export goes on
// answering IO, and it does so before the verdict begins.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/vfs"
)

const (
	wouldRestart = "would restart the daemon by itself: it was killed from outside, and nothing speaks against it. This version only says so: the export answers IO until SIGHUP. Find out who killed it (out of memory: dmesg or journalctl -k on Linux, /var/log/messages on FreeBSD)"
	wouldNot     = "would not restart the daemon by itself"
)

const (
	// superviseRestart is the time from the kill until a new daemon has to serve.
	superviseRestart = 2 * time.Minute
	// supervisePipe bounds the reading of what the daemon wrote. It has ended, so only
	// another process that has its standard output can keep the pipe open.
	supervisePipe = time.Second
)

// supervisePool gives the ZFS pool that a directory is on, and its failmode. Tests replace it.
var supervisePool = poolFailmode

// ended is what the supervisor knows by itself of a daemon that was reaped.
type ended struct {
	status        syscall.WaitStatus
	ready, ending bool // it was ready; this supervisor was ending it
	failed        bool // SIGUSR1 was passed on to it
	hung          string
	tells         bool // it says what speaks against a restart
	output        *firstLine
}

// conclude logs the verdict on the daemon that ended last, unless that was done. against is
// what speaks against a restart, or nothing.
func (s *supervisor) conclude(against string) {
	if s.last == nil {
		return
	}
	s.last = nil
	if against != "" {
		s.logger.Warn(wouldNot, "because", against)
		return
	}
	s.logger.Warn(wouldRestart)
}

// judge gives the verdict. Nothing is changed. It takes milliseconds, and at most supervisePipe
// and three times superviseCheck if a disk or the claim store hangs; so much later the host API
// starts to answer. Without a stage, when a stop is accepted, it is at most supervisePipe and
// one superviseCheck. The caller holds the records' lock, so no stage can begin meanwhile, and
// its refuse-all server listens.
func (s *supervisor) judge(ctx context.Context) {
	if s.last == nil {
		return
	}
	against := s.last.against()
	if against == "" {
		if err := s.restartable(ctx); err != nil {
			against = err.Error()
		}
	}
	s.conclude(against)
}

// against is what the end itself and the daemon's own words say.
func (e *ended) against() string {
	switch {
	case !e.ready:
		return "it was never ready"
	case e.ending:
		return "this supervisor was ending it"
	case !e.status.Signaled() || e.status.Signal() != syscall.SIGKILL:
		return "it was not killed from outside: " + statusText(e.status)
	case e.failed:
		return "SIGUSR1 had failed the volume for good"
	case e.hung != "":
		return "it may have hung before: " + e.hung
	case !e.tells:
		return "it runs without nfs_restart_after_kill or is of an older version, so it could not say what speaks against it"
	}
	return e.said()
}

func statusText(w syscall.WaitStatus) string {
	if w.Signaled() {
		return "signal " + w.Signal().String()
	}
	return fmt.Sprintf("exit status %d", w.ExitStatus())
}

// said is the reason in the pipe. Anything there that is not understood is one too.
func (e *ended) said() string {
	timer := time.NewTimer(supervisePipe)
	defer timer.Stop()
	select {
	case <-e.output.ended:
	case <-timer.C:
		return "its output stays open, so it is not known what it said last"
	}
	if len(e.output.after) == 0 {
		return ""
	}
	line, _, _ := bytes.Cut(e.output.after, []byte("\n"))
	var said noRestart
	if err := json.Unmarshal(line, &said); err != nil || said.Reason == "" {
		return "its last output is not understood"
	}
	return "it said: " + said.Reason
}

// restartable looks at everything else that has to hold for a restart.
func (s *supervisor) restartable(ctx context.Context) error {
	stages, err := s.stages(ctx)
	if err != nil {
		return fmt.Errorf("the CSI records: %w", err)
	}
	if err := oneStage(stages); err != nil {
		return err
	}
	if s.claimIO != 0 {
		return fmt.Errorf("stage %d got IO because of its claim", s.claimIO)
	}
	c, err := within(&s.volume, "the check of the configuration and the volume", func() (Config, error) {
		c, err := s.check(ctx)
		if err == nil && volumeHeld(c.Config) {
			err = errVolumeHeld
		}
		return c.Config, err
	}, nil)
	if err != nil {
		return err
	}
	if limit := time.Duration(c.NFSReadyTimeoutMS) * time.Millisecond; limit > superviseRestart {
		return fmt.Errorf("nfs_ready_timeout_ms allows a start %s, but the guest is to wait at most %s", limit, superviseRestart)
	}
	// A slot of its own: the end of a claim store can hang, and must not keep SIGHUP from its
	// look at the volume.
	_, err = within(&s.verdict, "the look at the claim and the ZFS pool", func() (struct{}, error) {
		ctx, cancel := context.WithTimeout(ctx, superviseCheck)
		defer cancel()
		if err := poolWaits(ctx, c); err != nil {
			return struct{}{}, err
		}
		if err := claimNames(ctx, c, stages[0].Volume); err != nil {
			return struct{}{}, fmt.Errorf("the claim: %w", err)
		}
		return struct{}{}, nil
	}, nil)
	return err
}

// oneStage requires exactly one stage that a guest can have mounted and that was not refused.
func oneStage(stages []csirecord.Stage) error {
	switch {
	case len(stages) == 0:
		return errors.New("no stage is recorded, so no guest waits")
	case len(stages) > 1:
		return fmt.Errorf("%d stages are recorded", len(stages))
	case stages[0].Refused:
		return fmt.Errorf("stage %d is marked as refused", stages[0].Generation)
	case stages[0].State != csirecord.Staged:
		return fmt.Errorf("stage %d is %s, not %s", stages[0].Generation, stages[0].State, csirecord.Staged)
	}
	return nil
}

// claimNames asks the claim store whether the claim still names the recorded stage. The daemon
// asks again before it serves; this look saves the guest a wait that cannot end well.
func claimNames(ctx context.Context, c Config, volume csirecord.ID) (err error) {
	f, cluster, err := loadCSI(c)
	if err != nil {
		return err
	}
	fs, err := vfs.NewOS(ctx, filepath.Join(f.Dir, "records"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, fs.Close()) }()
	claims, end, err := openCSIClaims(ctx, f, cluster)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, end()) }()
	return csirecord.CheckClaim(ctx, fs, claims, volume)
}

// poolWaits requires failmode=wait under every part of the volume (docs/spec/Local-io.md,
// "Assumed storage contract"). A sync that fails while the kill lands tells nobody, and a file
// system that then takes the lost pages for clean lets the next daemon confirm data that is
// not on the disk. A pool with failmode=wait does not return from such a sync, so the
// daemon does not end either.
func poolWaits(ctx context.Context, c Config) error {
	for _, dir := range append([]string{c.VolumeDir}, volumePaths(c)...) {
		pool, mode, err := supervisePool(ctx, dir)
		if err != nil {
			return fmt.Errorf("a failed sync could go unseen: %w", err)
		}
		if mode != "wait" {
			return fmt.Errorf("a failed sync could go unseen: pool %s has failmode=%s, not wait", pool, mode)
		}
	}
	return nil
}
